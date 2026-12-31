package main

import (
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"testing"

	"github.com/Schiffer116/skipli/api/internal/config"
	"github.com/Schiffer116/skipli/api/internal/realtime"
	"github.com/Schiffer116/skipli/api/internal/server"
)

// Profiles reveal the program's internals and cost processor time, so they are
// only on the port that internal/profiling opens.
func TestAPIPortServesNoProfiles(t *testing.T) {
	c := config.Config{Table: "Skipli", PoolRegion: "us-east-1"}
	rt := realtime.NewHandler(c.AWS, c.DB, c.Table, "", c.Tokens)
	router := server.NewRouter(c, rt)
	for name, handler := range map[string]http.Handler{
		"router": router,
		"server": serverHandler(router, rt.ServeLocal(realtime.GatewayLimits)),
	} {
		for _, path := range []string{
			"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/profile?seconds=1", "/debug/pprof/cmdline",
			"/api/debug/pprof/", "/captures/step-1/server-1?seconds=1",
		} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
				if w.Code != http.StatusNotFound {
					t.Errorf("%s: %s %s answered %d, want 404", name, method, path, w.Code)
				}
			}
		}
	}
}

func TestCollectorSettingsYieldToTheEnvironment(t *testing.T) {
	percent, limit := debug.SetGCPercent(100), debug.SetMemoryLimit(1<<40)
	t.Cleanup(func() {
		debug.SetGCPercent(percent)
		debug.SetMemoryLimit(limit)
	})
	settings := func() (int, int64) {
		percent := debug.SetGCPercent(100)
		debug.SetGCPercent(percent)
		return percent, debug.SetMemoryLimit(-1)
	}

	t.Setenv("GOGC", "100")
	t.Setenv("GOMEMLIMIT", "1TiB")
	reduceCollections()
	if percent, limit := settings(); percent != 100 || limit != 1<<40 {
		t.Errorf("with GOGC and GOMEMLIMIT set: %d%%, %d bytes; want them unchanged", percent, limit)
	}

	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "")
	reduceCollections()
	if percent, limit := settings(); percent != heapGrowth || limit != memoryLimit {
		t.Errorf("without them: %d%%, %d bytes; want %d%%, %d", percent, limit, heapGrowth, int64(memoryLimit))
	}
}
