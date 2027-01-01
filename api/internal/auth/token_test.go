package auth

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
	"github.com/Schiffer116/skipli/api/internal/workload"
)

// Without keys nobody can use the app, however often fetching them has failed.
func TestAFailedRefreshOfTheKeysIsAnErrorOnlyWithoutAny(t *testing.T) {
	signer, err := workload.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		first   func(http.ResponseWriter)
		level   string
		message string
		lines   int
	}{
		{"never any", func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }, "ERROR", "no signing keys", 2},
		{"an empty set", func(w http.ResponseWriter) { w.Write([]byte(`{"keys":[]}`)) }, "ERROR", "no signing keys", 1},
		{"keys from before", func(w http.ResponseWriter) { w.Write(signer.KeySet()) }, "WARN", "failed to refresh the signing keys", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logged bytes.Buffer
			before := slog.Default()
			slog.SetDefault(requestlog.New(&logged, false, slog.LevelInfo))
			defer slog.SetDefault(before)

			var requests atomic.Int32
			pool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					c.first(w)
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer pool.Close()
			keys, err := fetchKeys(t.Context(), pool.URL)
			if err != nil {
				t.Fatal(err)
			}
			// A key it doesn't know makes it ask again.
			keys.Keyfunc(&jwt.Token{Header: map[string]any{"kid": "unknown", "alg": "RS256"}})

			lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
			if requests.Load() != 2 || len(lines) != c.lines {
				t.Fatalf("asked %d times and logged %q", requests.Load(), lines)
			}
			for _, line := range lines {
				if !strings.Contains(line, `"level":"`+c.level+`","msg":"`+c.message) {
					t.Errorf("logged %s, want %s %s", line, c.level, c.message)
				}
			}
		})
	}
}
