// Package awsfake serves the AWS JSON protocol from an httptest server so
// handlers can be tested against real SDK clients without AWS access.
package awsfake

import (
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	cip "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
)

// Call is one request the fake received, keyed by operation name such as
// "PutItem" or "AdminCreateUser".
type Call struct {
	Op   string
	Body map[string]any
}

// Respond returns the status and JSON body for an operation. A non-2xx status
// with a body like {"__type":"ConditionalCheckFailedException"} becomes a
// typed SDK error.
type Respond func(op string, body map[string]any) (int, any)

type Server struct {
	srv *httptest.Server

	mu    sync.Mutex
	calls []Call
}

func New(t *testing.T, respond Respond) *Server {
	s := &Server{}
	s.srv = httptest.NewServer(Handler(func(op string, body map[string]any) (int, any) {
		s.mu.Lock()
		s.calls = append(s.calls, Call{Op: op, Body: body})
		s.mu.Unlock()
		return respond(op, body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// Handler serves the AWS JSON protocol from respond, with the length and
// checksum DynamoDB sends.
func Handler(respond Respond) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		target := req.Header.Get("X-Amz-Target")
		_, op, _ := strings.Cut(target, ".")
		// SES names its operations by path instead.
		if req.URL.Path == "/v2/email/outbound-emails" {
			op = "SendEmail"
		}

		var body map[string]any
		raw, _ := io.ReadAll(req.Body)
		json.Unmarshal(raw, &body)

		status, out := respond(op, body)
		answer, _ := json.Marshal(out)
		if strings.HasPrefix(target, "DynamoDB") {
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			w.Header().Set("X-Amz-Crc32", strconv.FormatUint(uint64(crc32.ChecksumIEEE(answer)), 10))
		} else {
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
		w.WriteHeader(status)
		w.Write(answer)
	})
}

// Calls returns every request received so far whose operation is in ops, or
// every request when ops is empty.
func (s *Server) Calls(ops ...string) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var calls []Call
	for _, c := range s.calls {
		if len(ops) == 0 || slices.Contains(ops, c.Op) {
			calls = append(calls, c)
		}
	}
	return calls
}

func (s *Server) DynamoDB() *dynamodb.Client {
	return dynamodb.New(dynamodb.Options{
		Region:           "us-east-1",
		BaseEndpoint:     aws.String(s.srv.URL),
		Credentials:      aws.AnonymousCredentials{},
		RetryMaxAttempts: 1,
	})
}

func (s *Server) SES() *sesv2.Client {
	return sesv2.New(sesv2.Options{
		Region:           "us-east-1",
		BaseEndpoint:     aws.String(s.srv.URL),
		Credentials:      aws.AnonymousCredentials{},
		RetryMaxAttempts: 1,
	})
}

func (s *Server) Cognito() *cip.Client {
	return cip.New(cip.Options{
		Region:           "us-east-1",
		BaseEndpoint:     aws.String(s.srv.URL),
		Credentials:      aws.AnonymousCredentials{},
		RetryMaxAttempts: 1,
	})
}
