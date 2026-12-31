package config

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cip "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

// A network path can stop delivering without closing the connection. All calls
// to Cognito share one HTTP/2 connection, so each would wait on it for many
// minutes unless the client finds out and opens another.
func TestHTTPClientReplacesADeadConnection(t *testing.T) {
	server := httptest.NewUnstartedServer(awsfake.Handler(func(string, map[string]any) (int, any) {
		return 200, map[string]any{}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	path := newNetworkPath(t, server.Listener.Addr().String())
	client := cip.New(cip.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String("https://" + path.address),
		Credentials:  aws.AnonymousCredentials{},
		HTTPClient: newHTTPClient().WithTransportOptions(func(transport *http.Transport) {
			transport.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
			transport.TLSClientConfig.ServerName = "example.com"
		}),
	})
	call := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		_, err := client.RevokeToken(ctx, &cip.RevokeTokenInput{ClientId: aws.String("client"), Token: aws.String("r1")})
		return err
	}

	for range 2 {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	if got := path.opened.Load(); got != 1 {
		t.Fatalf("two calls opened %d connections, want them to share one", got)
	}

	path.dead.Store(1)
	if err := call(); err != nil {
		t.Errorf("a call on a dead connection was not sent again on a new one: %v", err)
	}
	if got := path.opened.Load(); got != 2 {
		t.Errorf("opened %d connections, want a second one", got)
	}
}

// networkPath forwards connections to a server. The first dead of them stay
// open but deliver nothing.
type networkPath struct {
	address      string
	opened, dead atomic.Int64
}

func newNetworkPath(t *testing.T, server string) *networkPath {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	path := &networkPath{address: listener.Addr().String()}
	go func() {
		for {
			from, err := listener.Accept()
			if err != nil {
				return
			}
			to, err := net.Dial("tcp", server)
			if err != nil {
				from.Close()
				return
			}
			number := path.opened.Add(1)
			go path.forward(number, to, from)
			go path.forward(number, from, to)
		}
	}()
	return path
}

func (p *networkPath) forward(number int64, to, from net.Conn) {
	defer to.Close()
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		if err != nil {
			return
		}
		if number <= p.dead.Load() {
			io.Copy(io.Discard, from)
			return
		}
		if _, err := to.Write(buffer[:n]); err != nil {
			return
		}
	}
}
