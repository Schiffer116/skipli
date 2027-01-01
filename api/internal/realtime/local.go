package realtime

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Schiffer116/skipli/api/internal/access"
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

	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{OriginPatterns: []string{"localhost:*"}})
	if err != nil {
		// Accept has answered already, with a status that it doesn't tell.
		record.Finish(ctx, "socket_refused", http.StatusBadRequest, connection)
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(limits.Frame)

	h.mu.Lock()
	if h.rooms[boardID] == nil {
		h.rooms[boardID] = map[*websocket.Conn]broadcast.Person{}
	}
	h.rooms[boardID][conn] = person
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.rooms[boardID], conn)
		if len(h.rooms[boardID]) == 0 {
			delete(h.rooms, boardID)
		}
		h.mu.Unlock()
		h.sendPresence(context.WithoutCancel(ctx), boardID, "")
	}()
	// As in connect: someone removed meanwhile is found by disconnectLocal or here.
	if member, err := access.IsMember(ctx, h.db, h.table, boardID, user.ID); err != nil || !member {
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
			answering, cancel := context.WithTimeout(ctx, broadcastTimeout)
			conn.Write(answering, websocket.MessageText, pong)
			cancel()
		}
	}
}

func (h *Handler) broadcastLocal(ctx context.Context, boardID string, data []byte, reached *deliveries) {
	h.mu.Lock()
	peers := make([]*websocket.Conn, 0, len(h.rooms[boardID]))
	for peer := range h.rooms[boardID] {
		peers = append(peers, peer)
	}
	h.mu.Unlock()

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Go(func() {
			err := peer.Write(ctx, websocket.MessageText, data)
			switch {
			case err == nil:
				reached.delivered.Add(1)
			case ctx.Err() != nil:
				reached.failed.Add(1)
			default:
				reached.gone.Add(1)
			}
		})
	}
	wg.Wait()
}

// disconnectLocal takes someone's connections out of the board's, then sends
// them a last message and closes them.
func (h *Handler) disconnectLocal(ctx context.Context, boardID, userID string, data []byte) {
	h.mu.Lock()
	var theirs []*websocket.Conn
	for conn, person := range h.rooms[boardID] {
		if person.ID == userID {
			theirs = append(theirs, conn)
			delete(h.rooms[boardID], conn)
		}
	}
	h.mu.Unlock()

	var wg sync.WaitGroup
	for _, conn := range theirs {
		wg.Go(func() {
			conn.Write(ctx, websocket.MessageText, data)
			// It waits for the app to close its end, which may take seconds.
			go conn.Close(websocket.StatusPolicyViolation, "Not a member")
		})
	}
	wg.Wait()
}
