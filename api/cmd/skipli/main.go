// Command skipli is the whole API: one Lambda behind both the HTTP API and the
// board WebSocket API, or, on a developer's machine, one server for both.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"github.com/Schiffer116/skipli/api/internal/config"
	"github.com/Schiffer116/skipli/api/internal/profiling"
	"github.com/Schiffer116/skipli/api/internal/realtime"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
	"github.com/Schiffer116/skipli/api/internal/server"
)

func main() {
	begun := time.Now()
	if err := requestlog.SetUp(os.Getenv); err != nil {
		stop(err)
	}
	c := config.Load()
	// REALTIME_ENDPOINT is the WebSocket stage's https management URL; when
	// it's not set (locally) the server holds the connections itself.
	rt := realtime.NewHandler(c.AWS, c.DB, c.Table, os.Getenv("REALTIME_ENDPOINT"), c.Tokens)
	router := server.NewRouter(c, rt)

	started := append(c.Started, slog.String("commit", commit()), slog.Float64("ms", requestlog.Milliseconds(time.Since(begun))))

	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		slog.LogAttrs(context.Background(), slog.LevelInfo, "started", started...)
		lambda.Start(requireOrigin(os.Getenv("ORIGIN_SECRET"), dispatch(router, rt.Handle)))
		return
	}

	reduceCollections()
	if address := profiling.Address(os.Getenv); address != "" {
		go func() { stop(profiling.Serve(address, os.Getenv("PROFILE_DIRECTORY"))) }()
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		stop(err)
	}
	slog.LogAttrs(context.Background(), slog.LevelInfo, "started", append(started, slog.String("port", port))...)
	stop(newServer(serverHandler(router, rt.ServeLocal(socketLimits()))).Serve(listener))
}

// stop ends the program because of an error, which comes from a setting or the
// system and holds nothing of a person's.
func stop(err error) {
	slog.Error("stopped", "error", err.Error())
	os.Exit(1)
}

// commit is the one this program was built from, or "unknown", as with go run.
func commit() string {
	build, _ := debug.ReadBuildInfo()
	revision, modified := "unknown", ""
	if build != nil {
		for _, setting := range build.Settings {
			switch {
			case setting.Key == "vcs.revision":
				revision = setting.Value[:min(7, len(setting.Value))]
			case setting.Key == "vcs.modified" && setting.Value == "true":
				modified = "-dirty"
			}
		}
	}
	return revision + modified
}

// serverHandler is all that a server's API port serves. Health checks are never
// refused: a busy server must not be taken for a broken one.
func serverHandler(router http.Handler, socket http.HandlerFunc) http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/ws", socket)
	api.Handle("/", router)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("/", boundRequests(maximumRequests, api))
	return mux
}

// A server holds only a few megabytes between requests but allocates hundreds
// of kilobytes for each one, so by default it collects garbage many times a
// second. It has 2 GB of memory: let the heap grow to nine times what is in
// use, but collect sooner as it nears memoryLimit. Go counts only its own memory:
// the operating system takes about 300 MB, network buffers and the like come on top,
// and with 1,500 MB an overloaded server ran out.
const (
	heapGrowth  = 800 // percent
	memoryLimit = 1200 << 20
)

// reduceCollections trades memory for processor time on a server. A Lambda has
// far less memory and keeps Go's defaults. GOGC and GOMEMLIMIT take precedence.
func reduceCollections() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(heapGrowth)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(memoryLimit)
	}
}

// socketLimits are API Gateway's, unless WS_IDLE or WS_LIFETIME (such as
// "30s") shorten them to try reconnecting without waiting.
func socketLimits() realtime.Limits {
	limits := realtime.GatewayLimits
	for name, limit := range map[string]*time.Duration{"WS_IDLE": &limits.Idle, "WS_LIFETIME": &limits.Lifetime} {
		if value := os.Getenv(name); value != "" {
			d, err := time.ParseDuration(value)
			if err != nil {
				stop(fmt.Errorf("%s: %w", name, err))
			}
			*limit = d
		}
	}
	return limits
}
