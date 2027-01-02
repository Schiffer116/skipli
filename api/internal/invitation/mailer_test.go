package invitation

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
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

// SES may have taken the mail whose answer was lost.
func TestLostAnswerSendsNoSecondMail(t *testing.T) {
	var mails atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			io.Copy(io.Discard, req.Body)
			mails.Add(1)
			panic(http.ErrAbortHandler)
		}
	}))
	defer srv.Close()
	table := awsfake.NewTable()
	table.Put(map[string]any{"PK": map[string]any{"S": "b1"}, "SK": map[string]any{"S": "META"}, "Name": map[string]any{"S": "Plans"}})
	// As made for the API, with the SDK's own number of attempts.
	ses := sesv2.New(sesv2.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), Credentials: aws.AnonymousCredentials{}})
	m := NewMailer(ses, awsfake.New(t, table.Respond).DynamoDB(), "Skipli", "no-reply@skipli.test", "https://skipli.test")

	if m.Send(t.Context(), auth.User{ID: "u1", Email: "me@example.com"}, "b1", "you@example.com") {
		t.Error("said that the mail was sent")
	}
	if got := mails.Load(); got != 1 {
		t.Errorf("sent %d mails, want 1", got)
	}
}
