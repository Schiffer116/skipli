package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/smithy-go/middleware"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
	"github.com/Schiffer116/skipli/api/internal/workload"
)

// recordedTable answers DynamoDB calls without a network. It works each
// distinct call out once and repeats the answer afterwards, so a benchmark
// measures the API and hardly the table.
type recordedTable struct {
	mu      sync.Mutex // the board list makes several calls at once
	table   *awsfake.Table
	answers map[string]recordedAnswer
	read    float64
	write   float64
}

type recordedAnswer struct {
	status      int
	body        []byte
	read, write float64
}

func (t *recordedTable) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	_, op, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	call := op + string(raw)
	t.mu.Lock()
	defer t.mu.Unlock()
	answer, ok := t.answers[call]
	if !ok {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		read, write := t.table.Units()
		status, out := t.table.Respond(op, body)
		answer.status = status
		answer.body, _ = json.Marshal(out)
		answer.read, answer.write = t.table.Units()
		answer.read -= read
		answer.write -= write
		t.answers[call] = answer
	}
	t.read += answer.read
	t.write += answer.write
	return &http.Response{
		StatusCode:    answer.status,
		Header:        http.Header{"Content-Type": {"application/x-amz-json-1.0"}},
		Body:          io.NopCloser(bytes.NewReader(answer.body)),
		ContentLength: int64(len(answer.body)),
		Request:       r,
	}, nil
}

type noBroadcast struct{}

func (noBroadcast) Broadcast(context.Context, string, broadcast.Message) {}

func (noBroadcast) Disconnect(context.Context, string, string) error { return nil }

func (noBroadcast) Present(context.Context, string) []broadcast.Person { return nil }

// processorTime is unlike elapsed time in that other programs on the same core
// hardly change it.
func processorTime() time.Duration {
	var usage syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &usage)
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// workloadAPI is the real router on a table holding the small workload, which
// earlier revisions were measured with too.
type workloadAPI struct {
	router   http.Handler
	table    *recordedTable
	token    string
	requests []workload.Request // one of each kind, by workload.Kinds
}

func newWorkloadAPI(tb testing.TB) workloadAPI {
	signer, err := workload.NewSigner()
	if err != nil {
		tb.Fatal(err)
	}
	settings, err := workload.Load("small")
	if err != nil {
		tb.Fatal(err)
	}
	w := workload.New(settings)
	requests := w.On(0)
	token, err := signer.Token(requests[0].User)
	if err != nil {
		tb.Fatal(err)
	}
	verifier := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return signer.PublicKey(), nil }, workload.Issuer, workload.ClientID)
	table := &recordedTable{table: awsfake.NewTable(), answers: map[string]recordedAnswer{}}
	w.Seed(table.table)
	db := dynamodb.New(dynamodb.Options{
		Region:     "us-east-1",
		HTTPClient: &http.Client{Transport: table},
		APIOptions: []func(*middleware.Stack) error{requestlog.MeasureCalls},
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			// A role's credentials carry a long session token.
			return aws.Credentials{AccessKeyID: "key", SecretAccessKey: "secret", SessionToken: strings.Repeat("t", 800)}, nil
		}),
	})
	router := newRouter(db, nil, verifier, workload.PoolID, workload.ClientID, "Skipli", nil, noBroadcast{}, noBroadcast{}, testDecoder, testCopies(), nil)
	return workloadAPI{router, table, token, requests}
}

// send returns the length of the answer.
func (a workloadAPI) send(tb testing.TB, request workload.Request) int {
	req := httptest.NewRequest(request.Method, request.Path, strings.NewReader(request.Body))
	req.Header.Set("Cookie", "id_token="+a.token)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	if rec.Code != request.Status {
		tb.Fatalf("answered %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.Len()
}

// TestRequestUnits holds the DynamoDB capacity units each request of the
// Benchmark's workload uses, which are most of what it costs.
func TestRequestUnits(t *testing.T) {
	if testCopies().store != nil {
		t.Skip("with boards in memory the units depend on what is held: see TestUnitsWithBoardsInMemory")
	}
	want := map[string][2]float64{ // read, write
		"Profile":   {0.5, 0},
		"BoardList": {7.5, 0},
		"EditTask":  {1, 1},
		"OpenBoard": {3, 0},
	}
	for i, kind := range workload.Kinds {
		api := newWorkloadAPI(t)
		api.send(t, api.requests[i])
		if got := [2]float64{api.table.read, api.table.write}; got != want[kind] {
			t.Errorf("%s uses %v read and write units, want %v", kind, got, want[kind])
		}
	}
}

// BenchmarkRequest measures each request of the Benchmark's workload, from
// the router to the encoded answer and the line in the log.
func BenchmarkRequest(b *testing.B) {
	before := slog.Default()
	defer slog.SetDefault(before)
	slog.SetDefault(requestlog.New(io.Discard, false, slog.LevelInfo))
	for i, kind := range workload.Kinds {
		b.Run(kind, func(b *testing.B) {
			api := newWorkloadAPI(b)
			request := api.requests[i]
			b.ReportAllocs()
			begun := processorTime()
			length := 0
			for b.Loop() {
				length = api.send(b, request)
			}
			b.ReportMetric(float64(length), "response-bytes/op")
			b.ReportMetric(float64(processorTime()-begun)/float64(b.N), "cpu-ns/op")
			b.ReportMetric(api.table.read/float64(b.N), "read-units/op")
			b.ReportMetric(api.table.write/float64(b.N), "write-units/op")
		})
	}
}
