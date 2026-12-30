package main

import (
	"runtime/debug"
	"testing"
)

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
