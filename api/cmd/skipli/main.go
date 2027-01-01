// Command skipli is the whole API: one Lambda behind both the HTTP API and the
// board WebSocket API, or, on a developer's machine, one server for both.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"github.com/Schiffer116/skipli/api/internal/config"
	"github.com/Schiffer116/skipli/api/internal/profiling"
	"github.com/Schiffer116/skipli/api/internal/realtime"
	"github.com/Schiffer116/skipli/api/internal/server"
)

func main() {
	c := config.Load()
	// REALTIME_ENDPOINT is the WebSocket stage's https management URL; when
	// it's not set (locally) the server holds the connections itself.
	rt := realtime.NewHandler(c.AWS, c.DB, c.Table, os.Getenv("REALTIME_ENDPOINT"), c.Tokens)
	router := server.NewRouter(c, rt)

	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		lambda.Start(requireOrigin(os.Getenv("ORIGIN_SECRET"), dispatch(router, rt.Handle)))
		return
	}

	reduceCollections()
	if address := profiling.Address(os.Getenv); address != "" {
		go func() { log.Fatal(profiling.Serve(address, os.Getenv("PROFILE_DIRECTORY"))) }()
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	fmt.Println("Server is running on port", port)
	log.Fatal(newServer(":"+port, serverHandler(router, rt.ServeLocal(socketLimits()))).ListenAndServe())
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
				log.Fatalf("%s: %v", name, err)
			}
			*limit = d
		}
	}
	return limits
}
