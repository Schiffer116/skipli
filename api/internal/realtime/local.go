package realtime

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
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
	ctx := req.Context()

	user, err := h.tokens.VerifyCookies(req.Header.Get("Cookie"))
	if err != nil {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}

	if !user.Is(req.URL.Query().Get(ownerParameter)) {
		http.Error(w, "someone else is signed in", http.StatusPreconditionFailed)
		return
	}

	boardID := req.URL.Query().Get("boardId")
	person, allowed, err := h.admit(ctx, boardID, user)
	if err != nil {
		log.Printf("failed to check membership: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if allowed != http.StatusOK {
		http.Error(w, http.StatusText(allowed), allowed)
		return
	}

	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{OriginPatterns: []string{"localhost:*"}})
	if err != nil {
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
		log.Printf("closed a board socket: still a member: %t, %v", member, err)
		conn.Close(websocket.StatusPolicyViolation, "Not a member")
		return
	}
	h.sendPresence(ctx, boardID, "")

	// API Gateway closes a connection that's idle or at the end of its
	// lifetime with 1001 Going Away. A read that times out would drop the
	// line without a close frame instead (1006), so timers close it.
	goAway := func(why string) func() {
		return func() {
			log.Print(why)
			conn.Close(websocket.StatusGoingAway, "Going away")
		}
	}
	lifetime := time.AfterFunc(limits.Lifetime, goAway(fmt.Sprintf("closed a board socket at the end of its %v lifetime", limits.Lifetime)))
	defer lifetime.Stop()
	idle := time.AfterFunc(limits.Idle, goAway(fmt.Sprintf("closed a board socket idle for %v", limits.Idle)))
	defer idle.Stop()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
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

func (h *Handler) broadcastLocal(ctx context.Context, boardID string, data []byte) {
	h.mu.Lock()
	peers := make([]*websocket.Conn, 0, len(h.rooms[boardID]))
	for peer := range h.rooms[boardID] {
		peers = append(peers, peer)
	}
	h.mu.Unlock()

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Go(func() { peer.Write(ctx, websocket.MessageText, data) })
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
