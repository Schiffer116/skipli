package requestlog

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// BenchmarkRequests measures what the log adds to a request that does nothing.
func BenchmarkRequests(b *testing.B) {
	before := slog.Default()
	defer slog.SetDefault(before)
	slog.SetDefault(New(io.Discard, false, slog.LevelInfo))
	router := http.NewServeMux()
	router.HandleFunc("GET /boards/{id}", func(http.ResponseWriter, *http.Request) {})
	request := httptest.NewRequest("GET", "/boards/0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69", nil)
	for name, handler := range map[string]http.Handler{"without": router, "with": Requests(router)} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				handler.ServeHTTP(httptest.NewRecorder(), request)
			}
		})
	}
	requestShare = 0
	defer func() { requestShare = 1 }()
	b.Run("outside the sample", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			Requests(router).ServeHTTP(httptest.NewRecorder(), request)
		}
	})
}
