package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

func get(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestServerRefusesRequestsAboveTheMaximumButNoHealthCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer := make(chan struct{})
		server := serverHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-answer }), http.NotFound)
		for range maximumRequests {
			go get(t, server, "/api/boards")
		}
		synctest.Wait()

		refused := get(t, server, "/api/boards")
		if refused.Code != http.StatusServiceUnavailable || refused.Header().Get("Retry-After") != "1" {
			t.Errorf("one too many gets %d, Retry-After %q; want 503 and 1", refused.Code, refused.Header().Get("Retry-After"))
		}
		if health := get(t, server, "/api/health"); health.Code != http.StatusOK {
			t.Errorf("the health check gets %d, want 200", health.Code)
		}

		close(answer)
		synctest.Wait()
		if after := get(t, server, "/api/boards"); after.Code != http.StatusOK {
			t.Errorf("once the others are answered: %d, want 200", after.Code)
		}
	})
}

func TestAPanicLeavesItsPlace(t *testing.T) {
	panics := true
	handler := boundRequests(1, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if panics {
			panic(http.ErrAbortHandler)
		}
	}))
	func() {
		defer func() { recover() }()
		get(t, handler, "/")
	}()
	panics = false
	if after := get(t, handler, "/"); after.Code != http.StatusOK {
		t.Errorf("after a panic: %d, want 200", after.Code)
	}
}

func TestAWebSocketCountsOnlyWhileItConnects(t *testing.T) {
	connecting, accept := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(boundRequests(1, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/ws" {
			return
		}
		connecting <- struct{}{}
		<-accept
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		conn.Read(context.Background())
	})))
	defer srv.Close()
	status := func() int {
		res, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	// Two after each other: the first must have left its place for the second.
	for range 2 {
		opened := make(chan *websocket.Conn)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
			if err != nil {
				t.Error(err)
			}
			opened <- conn
		}()
		<-connecting
		if got := status(); got != http.StatusServiceUnavailable {
			t.Errorf("while a WebSocket connects: %d, want 503", got)
		}
		accept <- struct{}{}
		if conn := <-opened; conn != nil {
			defer conn.CloseNow()
		}
		if got := status(); got != http.StatusOK {
			t.Errorf("with a WebSocket open: %d, want 200", got)
		}
	}
}

func TestRefusalsAreCountedInOneLineForEachInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lines bytes.Buffer
		before := slog.Default()
		slog.SetDefault(requestlog.New(&lines, false, slog.LevelInfo))
		defer slog.SetDefault(before)
		answer := make(chan struct{})
		server := boundRequests(1, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-answer }))
		go get(t, server, "/")
		synctest.Wait()

		for _, refused := range []int{3, 2} {
			for range refused {
				get(t, server, "/")
			}
			time.Sleep(10 * refusalInterval)
		}
		close(answer)
		synctest.Wait()
		for _, want := range []string{`"level":"ERROR","msg":"requests refused, as too many were in progress","count":3,"seconds":10`, `"count":2`} {
			if strings.Count(lines.String(), want) != 1 {
				t.Errorf("logged %q, want %q once", lines.String(), want)
			}
		}
		if got := strings.Count(lines.String(), "\n"); got != 2 {
			t.Errorf("logged %d lines, want 2: %s", got, lines.String())
		}
	})
}
