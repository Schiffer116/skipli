package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// savedResult writes a result as compare_revisions.sh saves it, with
// measurements that vary by about 1%.
func savedResult(t *testing.T, count int, power string, processorTime, allocations float64) string {
	t.Helper()
	var text strings.Builder
	fmt.Fprintf(&text, "commit: 0123abc\nmachine: test, core 3\npower: %s\nworkload: small\nsettings: {}\nload: 1\nUnit requests/s better=higher\n", power)
	for i := range count {
		fmt.Fprintf(&text, "BenchmarkServer 1500 %d requests/s %.1f cpu-us/request\n", 500+i, processorTime*(1+float64(i)/500))
	}
	for range count {
		fmt.Fprintf(&text, "BenchmarkRequest/OpenBoard 100 5000 ns/op %.0f allocs/op\n", allocations)
	}
	file := filepath.Join(t.TempDir(), "result.txt")
	if err := os.WriteFile(file, []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestCompareResults(t *testing.T) {
	before := savedResult(t, 6, "mains", 1000, 5000)
	for _, tc := range []struct {
		name, after string
		status      int
		want        string
	}{
		{"within the noise", savedResult(t, 6, "mains", 1030, 5000), 0, "Nothing became clearly worse."},
		{"faster", savedResult(t, 6, "mains", 800, 4000), 0, "Nothing became clearly worse."},
		{"slower", savedResult(t, 6, "mains", 1100, 5000), 1, "WORSE: Server cpu-us/request +10.00%"},
		{"more allocations", savedResult(t, 6, "mains", 1000, 5100), 1, "WORSE: Request/OpenBoard allocs/op +2.00%"},
		{"times on another power supply", savedResult(t, 6, "battery", 2000, 5000), 0, "only counts are judged"},
		{"too few to judge", savedResult(t, 3, "mains", 2000, 9000), 2, "Not judged"},
		{"counts on another power supply", savedResult(t, 6, "battery", 2000, 5100), 1, "WORSE: Request/OpenBoard allocs/op"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			command := exec.Command("../../../benchmark/compare_results.sh", before, tc.after)
			out, _ := command.CombinedOutput()
			if status := command.ProcessState.ExitCode(); status != tc.status || !strings.Contains(string(out), tc.want) {
				t.Errorf("ended with status %d and\n%s\nwant %d and %q", status, out, tc.status, tc.want)
			}
		})
	}
}
