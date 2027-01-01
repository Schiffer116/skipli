// Package profiling serves the Go runtime's profiles for a Benchmark (see
// GLOSSARY.md), on a port of its own and only when PROFILE_ADDRESS is set.
package profiling

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	runtimepprof "runtime/pprof"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// One in this many contended mutex events is recorded.
	mutexFraction = 100
	// Waits shorter than this are recorded in proportion to their length, so
	// the many short ones of a busy server cost little.
	blockingThreshold = 10 * time.Millisecond

	maximumCapture = 10 * time.Minute
)

// Address is where to serve profiles, or "" for nowhere: they are only for a
// server that asks for them, and never for Lambda.
func Address(getenv func(string) string) string {
	if getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		return ""
	}
	return getenv("PROFILE_ADDRESS")
}

// Serve records mutex contention and blocking from now on, and serves
// NewHandler at address until it fails.
func Serve(address, directory string) error {
	runtime.SetMutexProfileFraction(mutexFraction)
	runtime.SetBlockProfileRate(int(blockingThreshold.Nanoseconds()))
	return http.ListenAndServe(address, NewHandler(directory))
}

// NewHandler serves net/http/pprof's profiles and
//
//	POST /captures/{step}/{server}?seconds=20
//
// which answers at once and then writes the profiles of the next seconds to
// <directory>/<step>/<server>-*. Files stay on the server, as sending them
// during a load would take processor time from the API.
func NewHandler(directory string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)

	var capturing atomic.Bool
	name := regexp.MustCompile(`^[a-z0-9-]+$`)
	mux.HandleFunc("POST /captures/{step}/{server}", func(w http.ResponseWriter, req *http.Request) {
		step, server := req.PathValue("step"), req.PathValue("server")
		seconds, err := strconv.Atoi(req.FormValue("seconds"))
		duration := time.Duration(seconds) * time.Second
		if err != nil || duration <= 0 || duration > maximumCapture || !name.MatchString(step) || !name.MatchString(server) {
			http.Error(w, "invalid step, server or seconds", http.StatusBadRequest)
			return
		}
		if !capturing.CompareAndSwap(false, true) {
			http.Error(w, "a capture is in progress", http.StatusConflict)
			return
		}
		go func() {
			defer capturing.Store(false)
			if err := capture(filepath.Join(directory, step), server, duration); err != nil {
				slog.Error("profiles not written", "step", step, "error", err.Error())
			}
		}()
		w.WriteHeader(http.StatusAccepted)
	})
	return mux
}

// capture writes the profiles of the coming duration. The processor, mutex and
// blocking profiles cover only that time; the heap profile is taken at its end.
func capture(directory, server string, duration time.Duration) error {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	create := func(kind string) (*os.File, error) {
		return os.Create(filepath.Join(directory, server+"-"+kind))
	}

	processor, err := create("processor.pprof")
	if err != nil {
		return err
	}
	defer processor.Close()
	if err := runtimepprof.StartCPUProfile(processor); err != nil {
		return err
	}

	var group sync.WaitGroup
	errs := make([]error, 3)
	for i, kind := range []string{"mutex", "blocking"} {
		group.Go(func() {
			file, err := create(kind + ".pprof")
			if err != nil {
				errs[i] = err
				return
			}
			defer file.Close()
			errs[i] = writeDifference(file, map[string]string{"mutex": "mutex", "blocking": "block"}[kind], duration)
		})
	}
	group.Go(func() {
		file, err := create("goroutines.csv")
		if err != nil {
			errs[2] = err
			return
		}
		defer file.Close()
		errs[2] = countGoroutines(file, duration)
	})
	time.Sleep(duration)
	runtimepprof.StopCPUProfile()
	group.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	heap, err := create("heap.pprof")
	if err != nil {
		return err
	}
	defer heap.Close()
	return runtimepprof.Lookup("heap").WriteTo(heap, 0)
}

// writeDifference writes what a cumulative profile gained over duration.
// Only net/http/pprof offers that, as an HTTP handler.
func writeDifference(out io.Writer, profile string, duration time.Duration) error {
	query := url.Values{"seconds": {strconv.Itoa(int(duration.Seconds()))}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	w := &fileResponse{Writer: out, header: http.Header{}, status: http.StatusOK}
	pprof.Handler(profile).ServeHTTP(w, req)
	if w.status != http.StatusOK {
		return fmt.Errorf("the %s profile answered %d", profile, w.status)
	}
	return nil
}

type fileResponse struct {
	io.Writer
	header http.Header
	status int
}

func (r *fileResponse) Header() http.Header    { return r.header }
func (r *fileResponse) WriteHeader(status int) { r.status = status }

func countGoroutines(out io.Writer, duration time.Duration) error {
	rows := [][]string{{"time", "goroutines"}}
	for end := time.Now().Add(duration); time.Now().Before(end); time.Sleep(time.Second) {
		rows = append(rows, []string{strconv.FormatInt(time.Now().Unix(), 10), strconv.Itoa(runtime.NumGoroutine())})
	}
	return csv.NewWriter(out).WriteAll(rows)
}
