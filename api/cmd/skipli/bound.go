package main

import (
	"bufio"
	"net"
	"net/http"
	"sync"
)

// maximumRequests is how many requests a server works on at once. One core does
// no more with a longer queue, in which everyone waits for seconds.
const maximumRequests = 128

// boundRequests answers 503 at once to what comes while maximum requests are in
// progress. A connection that becomes a WebSocket counts only until then.
func boundRequests(maximum int, next http.Handler) http.Handler {
	places := make(chan struct{}, maximum)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case places <- struct{}{}:
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "the server is busy, try again", http.StatusServiceUnavailable)
			return
		}
		leave := sync.OnceFunc(func() { <-places })
		defer leave()
		next.ServeHTTP(&leavingWriter{w, leave}, req)
	})
}

// leavingWriter calls leave once the connection is taken over for a WebSocket.
type leavingWriter struct {
	http.ResponseWriter
	leave func()
}

func (w *leavingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffer, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.leave()
	}
	return conn, buffer, err
}

func (w *leavingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
