package server

import (
	"compress/gzip"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/awslabs/aws-lambda-go-api-proxy/httpadapter"
)

func TestCompression(t *testing.T) {
	long := strings.Repeat("a board with many tasks ", 100)
	tests := []struct {
		name, accept, body string
		status             int
		compressed         bool
	}{
		{"long body", "gzip, deflate, br, zstd", long, http.StatusOK, true},
		{"long body with another status", "gzip", long, http.StatusCreated, true},
		{"gzip with a weight", "br;q=1.0, gzip;q=0.5", long, http.StatusOK, true},
		{"short body", "gzip", "short", http.StatusOK, false},
		{"no body", "gzip", "", http.StatusNoContent, false},
		{"client without gzip", "br", long, http.StatusOK, false},
		{"client refusing gzip", "gzip;q=0", long, http.StatusOK, false},
		{"client naming no encoding", "", long, http.StatusOK, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := withCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				if test.body != "" {
					io.WriteString(w, test.body)
				}
			}))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.Header.Set("Accept-Encoding", test.accept)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)

			response := recorder.Result()
			if response.StatusCode != test.status {
				t.Errorf("status %d, want %d", response.StatusCode, test.status)
			}
			if got := response.Header.Get("Vary"); got != "Accept-Encoding" {
				t.Errorf("Vary is %q", got)
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type is %q", got)
			}
			if got := response.Header.Get("Content-Encoding") == "gzip"; got != test.compressed {
				t.Fatalf("compressed is %t, want %t", got, test.compressed)
			}
			var body io.Reader = response.Body
			if test.compressed {
				if recorder.Body.Len() >= len(test.body) {
					t.Errorf("sent %d bytes for a body of %d", recorder.Body.Len(), len(test.body))
				}
				var err error
				if body, err = gzip.NewReader(response.Body); err != nil {
					t.Fatal(err)
				}
			}
			got, err := io.ReadAll(body)
			if err != nil || string(got) != test.body {
				t.Errorf("read %d bytes (%v), want %d", len(got), err, len(test.body))
			}
		})
	}
}

// Lambda returns a body as text, so a compressed one must be marked as base64
// for API Gateway to decode.
func TestCompressionThroughLambda(t *testing.T) {
	long := strings.Repeat("a board with many tasks ", 100)
	api := httpadapter.NewV2(withCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, long)
	})))
	request := events.APIGatewayV2HTTPRequest{RawPath: "/", Headers: map[string]string{"accept-encoding": "gzip"}}
	request.RequestContext.HTTP.Method = http.MethodGet

	response, err := api.ProxyWithContext(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !response.IsBase64Encoded || response.Headers["Content-Encoding"] != "gzip" || response.StatusCode != http.StatusOK {
		t.Fatalf("answered %d, base64 %t, headers %v", response.StatusCode, response.IsBase64Encoded, response.Headers)
	}
	body, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(response.Body)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(body); err != nil || string(got) != long {
		t.Errorf("read %d bytes (%v), want %d", len(got), err, len(long))
	}
}
