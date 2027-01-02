package realtime

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Schiffer116/skipli/api/internal/auth"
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

	cookies := req.Header.Get("Cookie")
	user, err := h.tokens.VerifyCookies(cookies)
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

	defer h.leaveAll(context.WithoutCancel(ctx), peer)
	h.join(boardID, peer, person)
	if status := h.confirm(ctx, boardID, peer, user); status != http.StatusOK {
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
			h.leaveAll(context.WithoutCancel(ctx), peer)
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
		message := parse(data)
		switch message.Action {
		case "ping":
			peer.send(pongFrame)
		case "join":
			h.answerJoin(ctx, peer, cookies, message, connection)
		case "leave":
			h.leave(ctx, message.BoardID, peer)
		}
	}
}

// maximumBoards is for one WebSocket. The app has one open, and two for a moment.
const maximumBoards = 20

// answerJoin lets a person's WebSocket have another board too, if a new WebSocket
// with the same cookies would have been let in now. So an expired session opens
// nothing. Only a server does this: API Gateway's connections have one board each,
// and there the message has no answer.
func (h *Handler) answerJoin(ctx context.Context, p *peer, cookies string, message request, connection slog.Attr) {
	ctx, record := requestlog.Begin(ctx, "")
	requestlog.SetBoard(ctx, message.BoardID)
	status := h.joinLater(ctx, p, cookies, message.BoardID)
	kind := broadcast.Joined
	if status != http.StatusOK {
		kind = broadcast.Refused
	}
	data, err := json.Marshal(broadcast.Message{Type: kind, ID: message.ID, BoardID: message.BoardID})
	if err != nil {
		requestlog.Warn(ctx, "failed to encode message", err)
		return
	}
	p.send(textFrame(data))
	if status != http.StatusOK {
		record.Finish(ctx, "board_refused", status, connection)
		return
	}
	h.sendPresence(ctx, message.BoardID, "")
	record.Finish(ctx, "board_joined", status, connection)
}

func (h *Handler) joinLater(ctx context.Context, p *peer, cookies, boardID string) (status int) {
	user, err := h.tokens.VerifyCookies(cookies)
	if err != nil {
		return http.StatusUnauthorized
	}
	requestlog.SetUser(ctx, user.ID)
	person, allowed, err := h.admit(ctx, boardID, user)
	if err != nil {
		requestlog.Error(ctx, "failed to check membership", err)
		return http.StatusInternalServerError
	}
	if allowed != http.StatusOK {
		return allowed
	}
	if !h.join(boardID, p, person) {
		return http.StatusConflict
	}
	return h.confirm(ctx, boardID, p, user)
}

// confirm lets someone who has just joined a board have its messages, unless they
// are no longer a member. As in connect: someone removed meanwhile is found by
// disconnectLocal or here.
func (h *Handler) confirm(ctx context.Context, boardID string, p *peer, user auth.User) (status int) {
	member, err := h.isMember(ctx, boardID, user.ID)
	if err == nil && member && h.enter(boardID, p) {
		return http.StatusOK
	}
	h.leave(ctx, boardID, p)
	if err != nil {
		requestlog.Error(ctx, "failed to check membership again", err)
		return http.StatusInternalServerError
	}
	return http.StatusForbidden
}

var pongFrame = textFrame(pong)

// room is the WebSockets that a server holds open on one board.
type room struct {
	boardID string
	// mu is held while a message is passed to everyone, which waits for nobody. So
	// all get the board's messages in the same order, that of the calls, and who
	// has been taken out gets none that come later.
	mu    sync.Mutex
	peers map[*peer]broadcast.Person
	// newcomers have joined, but their membership is still looked up again. They
	// are not present yet, and what is sent meanwhile is held for them.
	newcomers map[*peer]*newcomer

	// collected is the frames that wait to go out together, in their order, and
	// presence whether the list of who is present is to follow them. flush is set
	// while anything waits.
	collected []byte
	presence  bool
	flush     *time.Timer
}

type newcomer struct {
	person broadcast.Person
	held   [][]byte
	length int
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

// join adds a board to those of a WebSocket, unless that has enough, or is being
// closed. Until enter it gets nothing of the board.
func (h *Handler) join(boardID string, p *peer, person broadcast.Person) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.leaving || len(p.boards) >= maximumBoards {
		return false
	}
	r := h.rooms[boardID]
	if r == nil {
		r = &room{boardID: boardID, peers: map[*peer]broadcast.Person{}, newcomers: map[*peer]*newcomer{}}
		h.rooms[boardID] = r
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// What was saved before is not for the newcomer, who loads the board after this.
	r.sendCollected()
	if _, already := r.peers[p]; !already {
		r.newcomers[p] = &newcomer{person: person}
	}
	if p.boards == nil {
		p.boards = map[string]struct{}{}
	}
	p.boards[boardID] = struct{}{}
	return true
}

// enter makes a newcomer one of those present and sends what was held. It is false
// if they have been taken out meanwhile.
func (h *Handler) enter(boardID string, p *peer) bool {
	r := h.room(boardID)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, present := r.peers[p]
	if n := r.newcomers[p]; n != nil {
		r.sendCollected()
		for _, frame := range n.held {
			p.send(frame)
		}
		delete(r.newcomers, p)
		r.peers[p] = n.person
		present = true
	}
	return present
}

// leave takes a WebSocket off a board, and tells the others.
func (h *Handler) leave(ctx context.Context, boardID string, p *peer) {
	present := false
	h.takeOut(boardID, func(r *room) { present = r.remove(p) })
	if present {
		h.sendPresence(ctx, boardID, "")
	}
}

// leaveAll takes a WebSocket that ends off its boards. It joins none any more.
func (h *Handler) leaveAll(ctx context.Context, p *peer) {
	h.mu.Lock()
	p.leaving = true
	boardIDs := slices.Collect(maps.Keys(p.boards))
	h.mu.Unlock()
	for _, boardID := range boardIDs {
		h.leave(ctx, boardID, p)
	}
}

// remove says whether the WebSocket was one of those present. It is called with the
// handler's mu and the room's held.
func (r *room) remove(p *peer) (present bool) {
	_, present = r.peers[p]
	delete(r.peers, p)
	delete(r.newcomers, p)
	delete(p.boards, r.boardID)
	return present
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
	if len(r.peers)+len(r.newcomers) == 0 {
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
	data, err := json.Marshal(broadcast.Message{Type: broadcast.PresenceChanged, BoardID: r.boardID, People: inOrder(r.people())})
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
	for p, n := range r.newcomers {
		if n.length += len(frame); n.length > maximumWaiting {
			n.held = nil
			p.end(errWaiting)
			continue
		}
		n.held = append(n.held, frame)
	}
}

// disconnectLocal takes someone's connections off the board, then sends them a
// last message, and the others who is still present. One that has no other board is
// closed.
func (h *Handler) disconnectLocal(ctx context.Context, boardID, userID string, data []byte) {
	frame := textFrame(data)
	wasPresent := false
	h.takeOut(boardID, func(r *room) {
		takeOut := func(p *peer) {
			wasPresent = r.remove(p) || wasPresent
			p.send(frame)
			if len(p.boards) == 0 {
				p.leaving = true
				// It waits for the app to close its end, which may take seconds.
				go p.socket.Close(websocket.StatusPolicyViolation, "Not a member")
			}
		}
		for p, person := range r.peers {
			if person.ID == userID {
				takeOut(p)
			}
		}
		for p, n := range r.newcomers {
			if n.person.ID == userID {
				takeOut(p)
			}
		}
	})
	if wasPresent {
		h.sendPresenceLocal(ctx, boardID)
	}
}
