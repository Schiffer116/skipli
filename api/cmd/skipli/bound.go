package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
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
	// longestSending is for a whole answer, which keeps its place until then.
	longestSending = 2 * time.Minute
	// maximumBody is more than any item of the table can hold.
	maximumBody = 1 << 20
	// refusalInterval is how often refusals are logged while there are any.
	refusalInterval = 10 * time.Second
)

// newServer has no limit for an idle connection or an open WebSocket, nor for
// how long the API works on an answer.
func newServer(address string, handler http.Handler) *http.Server {
	return &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: longestPause}
}

// boundRequests answers 503 at once to what comes while maximum requests are in
// progress. A request counts only once all of it has arrived, as anyone could
// otherwise keep the others out with a few that never end. A connection that
// becomes a WebSocket counts only until then.
func boundRequests(maximum int, next http.Handler) http.Handler {
	places := make(chan struct{}, maximum)
	var refusals atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !receiveBody(w, req) {
			return
		}
		select {
		case places <- struct{}{}:
		default:
			if refusals.Add(1) == 1 {
				time.AfterFunc(refusalInterval, func() {
					log.Printf("refused %d requests in %v, as %d were in progress", refusals.Swap(0), refusalInterval, maximum)
				})
			}
			w.Header().Set("Retry-After", "1")
			http.Error(w, "the server is busy, try again", http.StatusServiceUnavailable)
			return
		}
		leave := sync.OnceFunc(func() { <-places })
		defer leave()
		next.ServeHTTP(&boundedWriter{ResponseWriter: w, leave: leave}, req)
	})
}

// receiveBody reads the whole body into memory, for the handler to read from
// there. If it can't, it answers the request and returns false.
func receiveBody(w http.ResponseWriter, req *http.Request) bool {
	if req.ContentLength == 0 {
		return true
	}
	connection := http.NewResponseController(w)
	body, err := io.ReadAll(&pausingReader{http.MaxBytesReader(w, req.Body, maximumBody), connection})
	if err == nil {
		// Otherwise the limit would end a request that takes longer to answer.
		connection.SetReadDeadline(time.Time{})
		req.Body = io.NopCloser(bytes.NewReader(body))
		return true
	}

	status := http.StatusBadRequest
	var tooLarge *http.MaxBytesError
	var timeout net.Error
	if errors.As(err, &tooLarge) {
		status = http.StatusRequestEntityTooLarge
	} else if errors.As(err, &timeout) && timeout.Timeout() {
		status = http.StatusRequestTimeout
	}
	w.Header().Set("Connection", "close")
	http.Error(w, http.StatusText(status), status)
	return false
}

// pausingReader gives each part of a body longestPause to arrive.
type pausingReader struct {
	io.Reader
	connection *http.ResponseController
}

func (r *pausingReader) Read(p []byte) (int, error) {
	r.connection.SetReadDeadline(time.Now().Add(longestPause))
	return r.Reader.Read(p)
}

// boundedWriter limits how long the answer of a request may take to send.
type boundedWriter struct {
	http.ResponseWriter
	leave func()
	end   time.Time // of sending, from the first part on
}

func (w *boundedWriter) Write(body []byte) (int, error) {
	if w.end.IsZero() {
		w.end = time.Now().Add(longestSending)
	}
	connection := http.NewResponseController(w.ResponseWriter)
	written := 0
	for {
		deadline := time.Now().Add(longestPause)
		if deadline.After(w.end) {
			deadline = w.end
		}
		connection.SetWriteDeadline(deadline)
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
