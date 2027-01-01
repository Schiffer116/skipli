package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

const (
	// maximumRequests is how many requests a server works on at once. One core
	// does no more with a longer queue, in which everyone waits for seconds.
	maximumRequests = 128
	// longestPause is how long a server waits for a request's headers, for each
	// further part of its body, and until the connection takes each further
	// answerPart. A slow phone manages that.
	longestPause = 30 * time.Second
	answerPart   = 16 << 10
	// longestTransfer is for a whole body, which takes memory until then, and for
	// a whole answer, which keeps its place. Half a megabyte arrives in that time
	// over a connection of 4 KB a second.
	longestTransfer = 2 * time.Minute
	// maximumBody is more than any item of the table can hold, and maximumBodies
	// is for all at once, smallBody of each aside.
	maximumBody   = 1 << 20
	maximumBodies = 64 << 20
	smallBody     = 4 << 10
	// maximumHeaders is more than reaches a Lambda: API Gateway takes 10 KB.
	maximumHeaders = 16 << 10
	// refusalInterval is how often refusals are logged while there are any.
	refusalInterval = 10 * time.Second
)

// newServer has no limit for an idle connection or an open WebSocket, nor for
// how long the API works on an answer.
func newServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler: handler, ReadHeaderTimeout: longestPause, MaxHeaderBytes: maximumHeaders,
		ErrorLog: log.New(requestlog.ServerErrors{}, "", 0),
	}
}

// boundRequests answers 503 at once to what comes while maximum requests are in
// progress. A request counts only once all of it has arrived, as anyone could
// otherwise keep the others out with a few that never end. A connection that
// becomes a WebSocket counts only until then.
func boundRequests(maximum int, next http.Handler) http.Handler {
	places := make(chan struct{}, maximum)
	var bodies bodyMemory
	var refusals atomic.Int64
	refuse := func(w http.ResponseWriter) {
		if refusals.Add(1) == 1 {
			time.AfterFunc(refusalInterval, func() {
				slog.Error("requests refused, as too many were in progress",
					"count", refusals.Swap(0), "seconds", refusalInterval.Seconds(), "maximum", maximum)
			})
		}
		w.Header().Set("Retry-After", "1")
		http.Error(w, "the server is busy, try again", http.StatusServiceUnavailable)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.ContentLength != 0 {
			// An open WebSocket would hold its body's memory for hours. No app
			// sends one.
			if len(req.Header.Values("Upgrade")) > 0 {
				logUnreceived(http.StatusBadRequest)
				w.Header().Set("Connection", "close")
				http.Error(w, "a WebSocket request has no body", http.StatusBadRequest)
				return
			}
			body, status := bodies.receive(w, req)
			defer bodies.release(body)
			if status != http.StatusOK {
				// What is still to come of the body is not waited for.
				w.Header().Set("Connection", "close")
				if status == http.StatusServiceUnavailable {
					refuse(w)
				} else {
					logUnreceived(status)
					http.Error(w, http.StatusText(status), status)
				}
				return
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		select {
		case places <- struct{}{}:
		default:
			refuse(w)
			return
		}
		leave := sync.OnceFunc(func() { <-places })
		defer leave()
		next.ServeHTTP(&boundedWriter{ResponseWriter: w, leave: leave}, req)
	})
}

// logUnreceived stands in for the line of a request that never reached the router.
func logUnreceived(status int) { slog.Info("request not received whole", "status", status) }

// bodyMemory is how many bytes the bodies of requests take, without the first
// smallBody of each: a small one, such as a sign-in, always fits.
type bodyMemory struct{ used atomic.Int64 }

func (m *bodyMemory) reserve(bytes int) bool {
	if m.used.Add(int64(bytes)) > maximumBodies {
		m.used.Add(int64(-bytes))
		return false
	}
	return true
}

// release gives back what receive reserved for a body.
func (m *bodyMemory) release(body []byte) { m.used.Add(int64(smallBody - cap(body))) }

// receive reads a whole body into memory, which has to be released in any case.
// The status is 200, or that of the refusal.
func (m *bodyMemory) receive(w http.ResponseWriter, req *http.Request) (body []byte, status int) {
	connection := http.NewResponseController(w)
	end := time.Now().Add(longestTransfer)
	body = make([]byte, 0, smallBody)
	if req.ContentLength > maximumBody {
		return body, http.StatusRequestEntityTooLarge
	}
	for {
		if len(body) > maximumBody {
			return body, http.StatusRequestEntityTooLarge
		}
		// Memory is taken for what has arrived, not for what is announced.
		if len(body) == cap(body) {
			if !m.reserve(cap(body)) {
				return body, http.StatusServiceUnavailable
			}
			body = append(make([]byte, 0, 2*cap(body)), body...)
		}
		connection.SetReadDeadline(soonest(time.Now().Add(longestPause), end))
		n, err := req.Body.Read(body[len(body):cap(body)])
		body = body[:len(body)+n]
		var timeout net.Error
		switch {
		case err == io.EOF:
			// Otherwise the limit would end a request that takes longer to answer.
			connection.SetReadDeadline(time.Time{})
			return body, http.StatusOK
		case errors.As(err, &timeout) && timeout.Timeout():
			return body, http.StatusRequestTimeout
		case err != nil:
			return body, http.StatusBadRequest
		}
	}
}

func soonest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// boundedWriter limits how long the answer of a request may take to send.
type boundedWriter struct {
	http.ResponseWriter
	leave func()
	end   time.Time // of sending, from the first part on
}

func (w *boundedWriter) Write(body []byte) (int, error) {
	if w.end.IsZero() {
		w.end = time.Now().Add(longestTransfer)
	}
	connection := http.NewResponseController(w.ResponseWriter)
	written := 0
	for {
		connection.SetWriteDeadline(soonest(time.Now().Add(longestPause), w.end))
		n, err := w.ResponseWriter.Write(body[written:min(written+answerPart, len(body))])
		written += n
		if err != nil || written == len(body) {
			return written, err
		}
	}
}

// Hijack gives the place back when the connection is taken over for a WebSocket.
// That is before the browser is told, which may send its next request at once. It
// also ends the time limits.

func (w *boundedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.leave()
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *boundedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
