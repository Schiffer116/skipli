package invitation

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
)

func TestConnectOpensTheConnectionThatSendUses(t *testing.T) {
	var opened atomic.Int32
	requests := make(chan string, 2)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests <- req.Method
		w.Write([]byte("{}"))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	ses := sesv2.New(sesv2.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), Credentials: aws.AnonymousCredentials{}})

	m := NewMailer(ses, nil, "Skipli", "no-reply@skipli.test", "https://skipli.test")
	<-m.Connect(t.Context())
	if got := <-requests; got != http.MethodHead {
		t.Fatalf("connecting sent a %s, want a HEAD", got)
	}
	if _, err := ses.SendEmail(t.Context(), &sesv2.SendEmailInput{Content: &types.EmailContent{}}); err != nil {
		t.Fatal(err)
	}
	if got := opened.Load(); got != 1 {
		t.Errorf("opened %d connections, want 1", got)
	}
}
