package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/workload"
)

// recordedTable answers DynamoDB calls without a network. It works each
// distinct call out once and repeats the answer afterwards, so a benchmark
// measures the API and hardly the table.
type recordedTable struct {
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

type noBroadcast struct{ broadcast.Discard }

func (noBroadcast) Present(context.Context, string) []broadcast.Person { return nil }

// processorTime is unlike elapsed time in that other programs on the same core
// hardly change it.
func processorTime() time.Duration {
	var usage syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &usage)
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// workloadAPI is the real router on a table holding one user's boards.
type workloadAPI struct {
	router http.Handler
	table  *recordedTable
	tokens []string
}

func newWorkloadAPI(tb testing.TB) workloadAPI {
	signer, err := workload.NewSigner()
	if err != nil {
		tb.Fatal(err)
	}
	tokens, err := signer.Tokens()
	if err != nil {
		tb.Fatal(err)
	}
	verifier := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return signer.PublicKey(), nil }, workload.Issuer, workload.ClientID)
	table := &recordedTable{table: awsfake.NewTable(), answers: map[string]recordedAnswer{}}
	workload.Seed(table.table, 1)
	db := dynamodb.New(dynamodb.Options{
		Region:     "us-east-1",
		HTTPClient: &http.Client{Transport: table},
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			// A role's credentials carry a long session token.
			return aws.Credentials{AccessKeyID: "key", SecretAccessKey: "secret", SessionToken: strings.Repeat("t", 800)}, nil
		}),
	})
	router := newRouter(db, nil, verifier, workload.PoolID, workload.ClientID, "Skipli", nil, noBroadcast{}, noBroadcast{})
	return workloadAPI{router, table, tokens}
}

func (a workloadAPI) send(tb testing.TB, request workload.Request) {
	req := httptest.NewRequest(request.Method, request.Path, strings.NewReader(request.Body))
	req.Header.Set("Cookie", "id_token="+a.tokens[request.User])
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	if rec.Code != request.Status {
		tb.Fatalf("answered %d: %s", rec.Code, rec.Body)
	}
}

// TestRequestUnits holds the DynamoDB capacity units each request of the
// Benchmark's workload uses, which are most of what it costs.
func TestRequestUnits(t *testing.T) {
	want := map[string][2]float64{ // read, write
		"Profile":   {0.5, 0},
		"BoardList": {7.5, 0},
		"EditTask":  {1, 1},
		"OpenBoard": {3.5, 0},
	}
	for _, kind := range workload.Kinds {
		api := newWorkloadAPI(t)
		api.send(t, kind.New(0, 0))
		if got := [2]float64{api.table.read, api.table.write}; got != want[kind.Name] {
			t.Errorf("%s uses %v read and write units, want %v", kind.Name, got, want[kind.Name])
		}
	}
}

// BenchmarkRequest measures each request of the Benchmark's workload, from
// the router to the encoded answer.
func BenchmarkRequest(b *testing.B) {
	for _, kind := range workload.Kinds {
		b.Run(kind.Name, func(b *testing.B) {
			api := newWorkloadAPI(b)
			request := kind.New(0, 0)
			b.ReportAllocs()
			begun := processorTime()
			for b.Loop() {
				api.send(b, request)
			}
			b.ReportMetric(float64(processorTime()-begun)/float64(b.N), "cpu-ns/op")
			b.ReportMetric(api.table.read/float64(b.N), "read-units/op")
			b.ReportMetric(api.table.write/float64(b.N), "write-units/op")
		})
	}
}
