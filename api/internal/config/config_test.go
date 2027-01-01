package config

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// Two bursts of requests, each with more at once than the SDK's default of 10
// idle connections: the second must reuse the connections of the first.
func TestHTTPClientReusesConnectionsUnderLoad(t *testing.T) {
	const burst = 100
	var opened atomic.Int64
	arrived := make(chan struct{}, burst)
	release := make(chan struct{})

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	client := newHTTPClient()
	send := func() {
		var requests sync.WaitGroup
		for range burst {
			requests.Go(func() {
				request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
				response, err := client.Do(request)
				if err != nil {
					t.Error(err)
					return
				}
				response.Body.Close()
			})
		}
		for range burst {
			<-arrived
		}
		for range burst {
			release <- struct{}{}
		}
		requests.Wait()
	}

	send()
	send()
	if got := opened.Load(); got > burst+10 {
		t.Errorf("opened %d connections for two bursts of %d requests, want about %d", got, burst, burst)
	}
}

func TestHTTPClientPingsOnlyOnAServer(t *testing.T) {
	for _, c := range []struct {
		name, runtimeAPI string
		pings            bool
	}{
		{"server", "", true},
		{"Lambda", "127.0.0.1:9001", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("AWS_LAMBDA_RUNTIME_API", c.runtimeAPI)
			http2 := newHTTPClient().GetTransport().HTTP2
			if got := http2 != nil && http2.SendPingTimeout > 0; got != c.pings {
				t.Errorf("pings: %v, want %v", got, c.pings)
			}
		})
	}
}
