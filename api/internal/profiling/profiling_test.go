package profiling

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAddressIsOnlyForAServerThatAsks(t *testing.T) {
	for _, tc := range []struct {
		name        string
		environment map[string]string
		want        string
	}{
		{"not enabled", nil, ""},
		{"enabled", map[string]string{"PROFILE_ADDRESS": ":6060"}, ":6060"},
		{"Lambda", map[string]string{"PROFILE_ADDRESS": ":6060", "AWS_LAMBDA_RUNTIME_API": "127.0.0.1:9001"}, ""},
	} {
		if got := Address(func(name string) string { return tc.environment[name] }); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func post(handler http.Handler, path string) int {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
	return w.Code
}

func TestCaptureWritesProfilesThatPprofOpens(t *testing.T) {
	directory := t.TempDir()
	handler := NewHandler(directory)
	if got := post(handler, "/captures/step-1/server-2?seconds=1"); got != http.StatusAccepted {
		t.Fatalf("answered %d", got)
	}
	if got := post(handler, "/captures/step-1/server-2?seconds=1"); got != http.StatusConflict {
		t.Errorf("a second capture answered %d", got)
	}

	heap := filepath.Join(directory, "step-1", "server-2-heap.pprof")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		// The heap profile is the last file, and may be half written.
		if exec.Command("go", "tool", "pprof", "-top", heap).Run() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no heap profile")
		}
	}
	for _, kind := range []string{"processor", "heap", "mutex", "blocking"} {
		file := filepath.Join(directory, "step-1", "server-2-"+kind+".pprof")
		if out, err := exec.Command("go", "tool", "pprof", "-top", file).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", kind, err, out)
		}
	}
	if counts, err := os.ReadFile(filepath.Join(directory, "step-1", "server-2-goroutines.csv")); err != nil || len(counts) < len("time,goroutines\n1,1\n") {
		t.Errorf("goroutine counts %q, %v", counts, err)
	}
}

func TestCaptureRefusesInvalidRequests(t *testing.T) {
	handler := NewHandler(t.TempDir())
	for _, path := range []string{
		"/captures/step-1/server-1",
		"/captures/step-1/server-1?seconds=0",
		"/captures/step-1/server-1?seconds=601",
		"/captures/..%2Fstep/server-1?seconds=1",
		"/captures/step-1/..%2Fserver?seconds=1",
	} {
		if got := post(handler, path); got != http.StatusBadRequest {
			t.Errorf("%s answered %d", path, got)
		}
	}
}
