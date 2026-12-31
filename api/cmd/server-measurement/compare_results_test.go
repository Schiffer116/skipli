package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// result is what compare_revisions.sh saves.
type result struct {
	count         int
	power         string
	program       string
	processorTime float64 // varies by about 1%
	others        int     // percent of the core
	messages      float64
	noRequests    bool
	allocations   int
	writeUnits    int
	length        int
}

func (r result) save(t *testing.T) string {
	t.Helper()
	var text strings.Builder
	fmt.Fprintf(&text, "commit: 0123abc\nmachine: test, core 3\npower: %s\nprogram: %s\nworkload: small\nsettings: {}\nload: 1\nUnit requests/s better=higher\n", r.power, r.program)
	for i := range r.count {
		took := r.processorTime * (1 + float64(i)/500)
		fmt.Fprintf(&text, "BenchmarkServer 1500 %.1f requests/s %.1f cpu-us/request %d others-%% %.3f live-messages/request\n", 1e6/took, took, r.others, r.messages)
	}
	for range r.count {
		if !r.noRequests {
			fmt.Fprintf(&text, "BenchmarkRequest/OpenBoard 100 5000 ns/op %d allocs/op %d write-units/op %d response-bytes/op\n", r.allocations, r.writeUnits, r.length)
		}
	}
	file := filepath.Join(t.TempDir(), "result.txt")
	if err := os.WriteFile(file, []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestCompareResults(t *testing.T) {
	before := result{count: 6, power: "mains", program: "a", processorTime: 1000, others: 3, messages: 5, allocations: 5000, length: 1300}
	const nothing = "Nothing became clearly worse."
	for _, tc := range []struct {
		name   string
		change func(after *result)
		status int
		want   string
	}{
		{"within the noise", func(r *result) { r.processorTime = 1030 }, 0, nothing},
		{"better", func(r *result) { r.processorTime, r.allocations, r.length = 800, 4000, 1000 }, 0, nothing},
		{"slower", func(r *result) { r.processorTime = 1100 }, 1, "WORSE: Server cpu-us/request +10.00%"},
		{"more allocations", func(r *result) { r.allocations = 5100 }, 1, "WORSE: Request/OpenBoard allocs/op +2.00%"},
		{"a count that was 0", func(r *result) { r.writeUnits = 5 }, 1, "WORSE: Request/OpenBoard write-units/op 0 -> 5"},
		{"no compression", func(r *result) { r.length = 14000 }, 1, "WORSE: Request/OpenBoard response-bytes/op +976.92%"},
		{"fewer live messages", func(r *result) { r.messages = 0.35 }, 1, "WORSE: Server live-messages/request -93.00%"},
		{"no request benchmarks", func(r *result) { r.noRequests = true }, 2, "MISSING after: Request/OpenBoard allocs/op"},
		{"a busy core", func(r *result) { r.processorTime, r.others = 1600, 40 }, 2, "Other programs took 40% of the core"},
		{"a count on a busy core", func(r *result) { r.others, r.allocations = 40, 5100 }, 1, "WORSE: Request/OpenBoard allocs/op"},
		{"another power supply", func(r *result) { r.processorTime, r.power = 2000, "battery" }, 2, "times are not judged"},
		{"another version of the program", func(r *result) { r.program = "b" }, 0, "The version of the program differs"},
		{"too few to judge", func(r *result) { r.count, r.processorTime = 3, 2000 }, 2, "Not judged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			after := before
			tc.change(&after)
			status, out := compareResults(t, os.Getenv("PATH"), before, after)
			if status != tc.status || !strings.Contains(out, tc.want) {
				t.Errorf("ended with status %d and\n%s\nwant %d and %q", status, out, tc.status, tc.want)
			}
		})
	}

	t.Run("without benchstat", func(t *testing.T) {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		status, out := compareResults(t, directory+":"+os.Getenv("PATH"), before, before)
		if status != 2 || !strings.Contains(out, "benchstat could not be run") {
			t.Errorf("ended with status %d and\n%s", status, out)
		}
	})
}

func compareResults(t *testing.T, path string, before, after result) (status int, out string) {
	t.Helper()
	command := exec.Command("../../../benchmark/compare_results.sh", before.save(t), after.save(t))
	command.Env = append(os.Environ(), "PATH="+path)
	raw, _ := command.CombinedOutput()
	return command.ProcessState.ExitCode(), string(raw)
}
