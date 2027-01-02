package realtime

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// Limits are API Gateway's WebSocket limits, which the local relay enforces
// too so the app's reconnecting is exercised the same way.
type Limits struct {
	// Idle closes a connection the app hasn't sent anything on for this long.
	Idle time.Duration
	// Lifetime closes every connection this long after it opened.
	Lifetime time.Duration
	// Frame is the largest message the app may send, in bytes.
	Frame int64
}

var GatewayLimits = Limits{Idle: 10 * time.Minute, Lifetime: connectionLifetime, Frame: 128 << 10}

// ServeLocal stands in for API Gateway on a developer's machine: the same
// board socket, with its connections kept in memory instead of the table,
// and closed at API Gateway's limits.
func (h *Handler) ServeLocal(limits Limits) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) { h.serveLocal(w, req, limits) }
}

func (h *Handler) serveLocal(w http.ResponseWriter, req *http.Request, limits Limits) {
	ctx, record := requestlog.Begin(req.Context(), req.Header.Get(requestlog.Header))
	connection := slog.String("connection_id", uuid.NewString())
	opening := true
	defer func() {
		if failure := recover(); failure != nil {
			requestlog.Panic(ctx, failure, connection)
			if opening {
				record.Finish(ctx, "socket_refused", http.StatusInternalServerError, connection)
			}
			panic(http.ErrAbortHandler)
		}
	}()
	refuse := func(text string, status int) {
		record.Finish(ctx, "socket_refused", status, connection)
		http.Error(w, text, status)
	}

	user, err := h.tokens.VerifyCookies(req.Header.Get("Cookie"))
	if err != nil {
		refuse("invalid token", http.StatusUnauthorized)
		return
	}
	requestlog.SetUser(ctx, user.ID)

	if !user.Is(req.URL.Query().Get(ownerParameter)) {
		refuse("someone else is signed in", http.StatusPreconditionFailed)
		return
	}

	boardID := req.URL.Query().Get("boardId")
	requestlog.SetBoard(ctx, boardID)
	person, allowed, err := h.admit(ctx, boardID, user)
	if err != nil {
		requestlog.Error(ctx, "failed to check membership", err)
		refuse(err.Error(), http.StatusInternalServerError)
		return
	}
	if allowed != http.StatusOK {
		refuse(http.StatusText(allowed), allowed)
		return
	}

	peer, err := accept(w, req)
	if err != nil {
		// accept has answered already, with a status that it doesn't tell.
		record.Finish(ctx, "socket_refused", http.StatusBadRequest, connection)
		return
	}
	conn := peer.socket
	defer conn.CloseNow()
	conn.SetReadLimit(limits.Frame)

	h.join(boardID, peer, person)
	defer func() {
		h.leave(boardID, peer)
		h.sendPresence(context.WithoutCancel(ctx), boardID, "")
	}()
	// As in connect: someone removed meanwhile is found by disconnectLocal or here.
	if member, err := h.isMember(ctx, boardID, user.ID); err != nil || !member {
		status := http.StatusForbidden
		if err != nil {
			requestlog.Error(ctx, "failed to check membership again", err)
			status = http.StatusInternalServerError
		}
		record.Finish(ctx, "socket_refused", status, connection)
		conn.Close(websocket.StatusPolicyViolation, "Not a member")
		return
	}
	h.sendPresence(ctx, boardID, "")
	record.Finish(ctx, "socket_connected", http.StatusOK, connection)
	opening = false
	opened := time.Now()
	var closedFor atomic.Value // the limit for which this side closed it, if it did
	code := websocket.StatusCode(-1)
	defer func() {
		limit, _ := closedFor.Load().(string)
		if peer.unread() {
			limit = errSlow.Error()
		}
		slog.LogAttrs(ctx, slog.LevelInfo, "socket_closed", connection,
			slog.Float64("open_s", time.Since(opened).Round(time.Second).Seconds()),
			slog.Int("close_code", int(code)), slog.String("limit", cmp.Or(limit, "none")))
	}()

	// API Gateway closes a connection that's idle or at the end of its
	// lifetime with 1001 Going Away. A read that times out would drop the
	// line without a close frame instead (1006), so timers close it.
	goAway := func(limit string) func() {
		return func() {
			closedFor.Store(limit)
			// Nothing may follow the close frame.
			h.leave(boardID, peer)
			conn.Close(websocket.StatusGoingAway, "Going away")
		}
	}
	lifetime := time.AfterFunc(limits.Lifetime, goAway("lifetime"))
	defer lifetime.Stop()
	idle := time.AfterFunc(limits.Idle, goAway("idle"))
	defer idle.Stop()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			code = websocket.CloseStatus(err)
			return
		}
		idle.Reset(limits.Idle)
		if isPing(data) {
			peer.send(pongFrame)
		}
	}
}

var pongFrame = textFrame(pong)

// room is the WebSockets that a server holds open on one board.
type room struct {
	// mu is held while a message is passed to everyone, which waits for nobody. So
	// all get the board's messages in the same order, that of the calls, and who
	// has been taken out gets none that come later.
	mu    sync.Mutex
	peers map[*peer]broadcast.Person

	// collected is the frames that wait to go out together, in their order, and
	// presence whether the list of who is present is to follow them. flush is set
	// while anything waits.
	collected []byte
	presence  bool
	flush     *time.Timer
}

const (
	// crowd is how many WebSockets a board has before its messages are collected
	// for collectionTime. One write for each of them then replaces many, and
	// people who come and go together cause one list. With fewer that saves
	// nothing that can be measured, so they get each message at once.
	crowd          = 8
	collectionTime = 20 * time.Millisecond
	// collectionLimit sends what is collected before its time, in bytes. As one
	// write, much more than that would exceed maximumWaiting for everyone.
	collectionLimit = 256 << 10
)

// room is nil when nobody has the board open.
func (h *Handler) room(boardID string) *room {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms[boardID]
}

func (h *Handler) join(boardID string, p *peer, person broadcast.Person) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[boardID]
	if r == nil {
		r = &room{peers: map[*peer]broadcast.Person{}}
		h.rooms[boardID] = r
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// What was saved before is not for the newcomer, who loads the board after this.
	r.sendCollected()
	r.peers[p] = person
}

func (h *Handler) leave(boardID string, p *peer) {
	h.takeOut(boardID, func(r *room) { delete(r.peers, p) })
}

// takeOut changes who is in a room, and forgets one that is empty afterwards.
func (h *Handler) takeOut(boardID string, change func(*room)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[boardID]
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
	if len(r.peers) == 0 {
		delete(h.rooms, boardID)
	}
}

func (h *Handler) broadcastLocal(boardID string, data []byte, reached *deliveries) {
	r := h.room(boardID)
	if r == nil {
		return
	}
	frame := textFrame(data)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.collects() {
		r.send(frame, reached)
		return
	}
	r.collected = append(r.collected, frame...)
	reached.delivered.Add(int64(len(r.peers)))
	if len(r.collected) >= collectionLimit {
		r.sendCollected()
	}
}

// sendPresenceLocal names those present while nobody can join or leave, so that
// the last list that anyone gets is the latest.
func (h *Handler) sendPresenceLocal(ctx context.Context, boardID string) {
	r := h.room(boardID)
	if r == nil {
		return
	}
	started := time.Now()
	var reached deliveries
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.collects() {
		r.presence = true
		reached.delivered.Add(int64(len(r.peers)))
	} else if frame, err := r.presenceFrame(); err != nil {
		requestlog.Warn(ctx, "failed to encode message", err)
		return
	} else {
		r.send(frame, &reached)
	}
	reached.log(ctx, boardID, broadcast.PresenceChanged, time.Since(started))
}

// presenceFrame names those present. It is called with mu held.
func (r *room) presenceFrame() ([]byte, error) {
	data, err := json.Marshal(broadcast.Message{Type: broadcast.PresenceChanged, People: inOrder(r.people())})
	return textFrame(data), err
}

// collects says whether a message has to wait for those that follow, and sees to
// it that it is sent. It is called with mu held.
func (r *room) collects() bool {
	if r.flush == nil {
		if len(r.peers) < crowd {
			return false
		}
		r.flush = time.AfterFunc(collectionTime, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.sendCollected()
		})
	}
	return true
}

// sendCollected is called with mu held.
func (r *room) sendCollected() {
	if r.flush == nil {
		return
	}
	r.flush.Stop()
	r.flush = nil
	frames := r.collected
	if r.presence {
		if frame, err := r.presenceFrame(); err != nil {
			requestlog.Warn(context.Background(), "failed to encode message", err)
		} else {
			frames = append(frames, frame...)
		}
	}
	r.collected, r.presence = nil, false
	r.send(frames, &deliveries{})
}

// people is one Person for each WebSocket. It is called with mu held.
func (r *room) people() []broadcast.Person {
	people := make([]broadcast.Person, 0, len(r.peers))
	for _, person := range r.peers {
		people = append(people, person)
	}
	return people
}

// send is called with mu held. A message that is collected, or that a slow peer
// has yet to take, counts as delivered.
func (r *room) send(frame []byte, reached *deliveries) {
	for p := range r.peers {
		if p.send(frame) == nil {
			reached.delivered.Add(1)
		} else {
			reached.gone.Add(1)
		}
	}
}

// disconnectLocal takes someone's connections out of the board's, then sends
// them a last message and closes them.
func (h *Handler) disconnectLocal(boardID, userID string, data []byte) {
	frame := textFrame(data)
	h.takeOut(boardID, func(r *room) {
		for p, person := range r.peers {
			if person.ID != userID {
				continue
			}
			delete(r.peers, p)
			p.send(frame)
			// It waits for the app to close its end, which may take seconds.
			go p.socket.Close(websocket.StatusPolicyViolation, "Not a member")
		}
	})
}
