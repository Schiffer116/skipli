package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

// TestBrowsersActAsTheApp opens boards on a server that answers with an entity
// tag, and counts what comes with each open.
func TestBrowsersActAsTheApp(t *testing.T) {
	settings, err := workload.Load("small", "users=2", `requestShares={"OpenBoard":1}`, "unchangedShare=1", "liveShare=1")
	if err != nil {
		t.Fatal(err)
	}
	w := workload.New(settings)

	var full, presence, connected, connections atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/ws":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			connections.Add(1)
			connected.Add(1)
			defer connected.Add(-1)
			conn.Read(r.Context())
		case strings.HasSuffix(r.URL.Path, "/presence"):
			presence.Add(1)
		case r.Header.Get("If-None-Match") == `W/"`+r.URL.Path+`"`:
			w.WriteHeader(http.StatusNotModified)
		default:
			full.Add(1)
			w.Header().Set("ETag", `W/"`+r.URL.Path+`"`)
		}
	}))
	defer server.Close()
	address, tokens := strings.TrimPrefix(server.URL, "http://"), []string{"first", "second"}

	const count = 40
	o := options{connections: 1}
	tags, err := entityTags(o, newBrowsers(address, tokens, nil), w, count)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 4 || full.Load() != 4 || presence.Load() != 0 {
		t.Fatalf("read %d tags with %d opens and %d requests for presence, want 4, 4 and 0", len(tags), full.Load(), presence.Load())
	}

	b := newBrowsers(address, tokens, tags)
	defer b.close()
	if _, err := b.send(o, count, w.Nth); err != nil {
		t.Fatal(err)
	}
	if full.Load() != 4 || b.opens.Load() != count || b.notModified.Load() != count {
		t.Errorf("%d of %d opens were answered with 304, want all", b.notModified.Load(), b.opens.Load())
	}
	// The server counts a WebSocket after the browser has it, and each of the two
	// people ends with one board open.
	for deadline := time.Now().Add(5 * time.Second); (connections.Load() != count || connected.Load() != 2) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if presence.Load() != count || connections.Load() != count {
		t.Errorf("%d requests for presence and %d WebSockets, want %d of each", presence.Load(), connections.Load(), count)
	}
	if connected.Load() != 2 {
		t.Errorf("%d WebSockets are left open, want 2", connected.Load())
	}
}

// TestBrowsersShareAWebSocket opens boards on a server that names them in its
// messages, as one that lets a WebSocket have several does.
func TestBrowsersShareAWebSocket(t *testing.T) {
	settings, err := workload.Load("small", "users=2", `requestShares={"OpenBoard":1}`, "liveShare=1")
	if err != nil {
		t.Fatal(err)
	}
	w := workload.New(settings)

	var presence, connections atomic.Int64
	var mu sync.Mutex
	most := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/presence") {
			presence.Add(1)
		}
		if r.URL.Path != "/api/ws" {
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		connections.Add(1)
		boards := map[string]bool{r.URL.Query().Get("boardId"): true}
		conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"presence","boardId":"b"}`))
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var message struct{ Action, BoardID string }
			json.Unmarshal(data, &message)
			if message.Action == "leave" {
				delete(boards, message.BoardID)
				continue
			}
			boards[message.BoardID] = true
			mu.Lock()
			most = max(most, len(boards))
			mu.Unlock()
			conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"joined","boardId":"b"}`))
		}
	}))
	defer server.Close()

	b := newBrowsers(strings.TrimPrefix(server.URL, "http://"), []string{"first", "second"}, nil)
	defer b.close()
	// One at a time, so that each person hears that the server shares.
	const count = 40
	for n := range count {
		if _, err := b.send(options{connections: 1}, 1, func(int) workload.Request { return w.Nth(n) }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if connections.Load() != 2 || presence.Load() != 2 {
		t.Errorf("%d WebSockets and %d requests for presence for %d opens of 2 people, want 2 of each", connections.Load(), presence.Load(), count)
	}
	mu.Lock()
	defer mu.Unlock()
	if most != 2 {
		t.Errorf("up to %d boards at once on a WebSocket, want the one before and the next", most)
	}
}
