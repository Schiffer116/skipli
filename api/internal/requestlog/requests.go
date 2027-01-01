package requestlog

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

// Header carries the id of a request, which the browser makes so that it knows
// it also when no answer comes back. The answer repeats the id that was used.
const Header = "X-Request-Id"

// EdgeIDHeader carries the id that CloudFront gives a request.
const EdgeIDHeader = "X-Amz-Cf-Id"

// Requests logs one line for each request to router. It has to be directly
// around the router: the matched route is known only to the request it is given.
func Requests(router *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx, record := Begin(req.Context(), req.Header.Get(Header))
		record.SetEdgeID(req.Header.Get(EdgeIDHeader))
		record.changeID, _ = validUUID(req.Header.Get(broadcast.ChangeIDHeader))
		w.Header().Set(Header, record.requestID)

		req = req.WithContext(ctx)
		answer := &answerWriter{ResponseWriter: w}
		// A board's id has one of two names in the routes. It is known only once the
		// router has matched, which is before the handler logs anything of its own.
		_, pattern := router.Handler(req)
		record.setBoard(boardIn(pattern, req.URL.Path))
		defer func() {
			failure := recover()
			if failure != nil {
				answer.status = http.StatusInternalServerError
				Panic(ctx, failure)
			}
			record.Finish(ctx, "request", answer.sent(), routeOf(pattern, req)...)
			if failure != nil {
				// Ends the request as the panic would have, without the log of
				// net/http, which has the person's IP address.
				panic(http.ErrAbortHandler)
			}
		}()
		router.ServeHTTP(answer, req)
	})
}

// Panic logs what recover returned, with the stack. It has to be called by the
// deferred function that recovered. That should then panic with
// http.ErrAbortHandler, as others log the value of any other panic.
func Panic(ctx context.Context, failure any, attrs ...slog.Attr) {
	slog.LogAttrs(ctx, slog.LevelError, "panic", append(attrs, slog.String("error", panicText(failure)), slog.String("stack", string(debug.Stack())))...)
}

// boardIn finds the board's id in a path by the pattern that matches it.
func boardIn(pattern, path string) string {
	_, pattern, _ = strings.Cut(pattern, " ")
	if !strings.HasPrefix(pattern, "/boards/{") {
		return ""
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(path, "/boards/"), "/")
	return id
}

func routeOf(pattern string, req *http.Request) []slog.Attr {
	if pattern != "" {
		return []slog.Attr{slog.String("route", pattern)}
	}
	return []slog.Attr{slog.String("route", "none"), slog.String("method", knownMethod(req.Method)), slog.String("path", pathShape(req.URL.Path))}
}

// panicText is the text of an error of the Go runtime, such as an index out of
// range. Any other value may hold a person's text, so only its type is told.
func panicText(failure any) string {
	if err, ok := failure.(runtime.Error); ok {
		return err.Error()
	}
	return fmt.Sprintf("%T", failure)
}

func knownMethod(method string) string {
	if slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, method) {
		return method
	}
	return "other"
}

// routeWords are the fixed parts of the API's routes. A word that is missing here
// shows as {other}.
var routeWords = []string{
	"api", "auth", "boards", "changes", "favorite", "favorites", "invite", "me", "members",
	"order", "presence", "refresh", "send", "signout", "verify", "ws",
}

// pathShape describes a path that no route matches, without what may be a text:
// /boards/{id}/invite/{other}.
func pathShape(path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	more := len(parts) > 6
	if more {
		parts = parts[:6]
	}
	var shape strings.Builder
	for _, part := range parts {
		switch _, id := validUUID(part); {
		case id:
			part = "{id}"
		case part != "" && !slices.Contains(routeWords, part):
			part = "{other}"
		}
		shape.WriteString("/" + part)
	}
	if more {
		shape.WriteString("/...")
	}
	return shape.String()
}

// answerWriter remembers the status of an answer.
type answerWriter struct {
	http.ResponseWriter
	status int
}

func (w *answerWriter) WriteHeader(status int) {
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *answerWriter) sent() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *answerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var networkAddress = regexp.MustCompile(`\[[0-9a-fA-F:.%a-z]+\](:\d+)?|\d+\.\d+\.\d+\.\d+(:\d+)?`)

// ServerErrors takes what net/http logs about connections, without the IP
// addresses it names.
type ServerErrors struct{}

func (ServerErrors) Write(line []byte) (int, error) {
	text, _, _ := strings.Cut(string(line), "\n")
	slog.Warn("http server", "error", networkAddress.ReplaceAllString(text, "{address}"))
	return len(line), nil
}
