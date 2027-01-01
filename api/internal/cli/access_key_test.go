package cli

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestAccessKeyGoesToDevelopmentOnly(t *testing.T) {
	for _, test := range []struct {
		args []string
		want bool
	}{
		{[]string{"--env", "dev"}, true},
		{nil, false},
		{[]string{"--url", "http://localhost:3417"}, false},
	} {
		sent := false
		Run(context.Background(), Options{
			Args:      append(test.args, "login", "a@example.com"),
			Stdout:    io.Discard,
			Stderr:    io.Discard,
			ConfigDir: t.TempDir(),
			Getenv:    func(name string) string { return map[string]string{"SKIPLI_ACCESS_KEY": "key"}[name] },
			HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				cookie, err := r.Cookie(accessCookie)
				sent = err == nil && cookie.Value == "key"
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			})},
		})
		if sent != test.want {
			t.Errorf("%v: key sent = %v, want %v", test.args, sent, test.want)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	requests := 0
	status := Run(context.Background(), Options{
		Args:      []string{"--env", "dev", "login", "a@example.com"},
		Stdout:    io.Discard,
		Stderr:    io.Discard,
		ConfigDir: t.TempDir(),
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			requests++
			header := http.Header{"Location": {"http://" + r.URL.Host + "/"}}
			return &http.Response{StatusCode: 302, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})},
	})
	if requests != 1 || status == 0 {
		t.Errorf("%d requests, exit status %d; want 1 request and a failure", requests, status)
	}
}
