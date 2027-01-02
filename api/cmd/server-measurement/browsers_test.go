package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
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
