package requestlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
)

// record makes slog write to the buffer that it returns.
func record(t *testing.T) *bytes.Buffer {
	var lines bytes.Buffer
	before := slog.Default()
	slog.SetDefault(New(&lines, false, slog.LevelInfo))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &lines
}

func only(t *testing.T, lines *bytes.Buffer) map[string]any {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(lines.Bytes(), &fields); err != nil {
		t.Fatalf("want one line: %v\n%s", err, lines)
	}
	lines.Reset()
	return fields
}

// serve sends a request for a route of its own to the handler.
func serve(handler http.HandlerFunc) *httptest.ResponseRecorder {
	router := http.NewServeMux()
	router.HandleFunc("GET /me", handler)
	rec := httptest.NewRecorder()
	Requests(router).ServeHTTP(rec, httptest.NewRequest("GET", "/me", nil))
	return rec
}

// table answers each call as next says, without a network.
type table struct{ next func() (int, string) }

func (t table) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := t.next()
	return &http.Response{StatusCode: status, Header: http.Header{"X-Amzn-Requestid": {"AWS-ID"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func client(next func() (int, string)) *dynamodb.Client {
	return dynamodb.New(dynamodb.Options{
		Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, HTTPClient: &http.Client{Transport: table{next}},
		APIOptions: []func(*middleware.Stack) error{MeasureCalls},
	})
}

func get(ctx context.Context, db *dynamodb.Client) error {
	_, err := db.Query(ctx, &dynamodb.QueryInput{TableName: aws.String("Skipli")})
	return err
}

func TestCallsToAWSAreCountedWithTheirRetries(t *testing.T) {
	lines := record(t)
	var calls atomic.Int32
	db := client(func() (int, string) {
		if calls.Add(1) <= 2 {
			return 400, `{"__type":"ProvisionedThroughputExceededException","message":"secret"}`
		}
		return 200, `{}`
	})
	serve(func(w http.ResponseWriter, req *http.Request) {
		if err := get(req.Context(), db); err != nil {
			t.Error(err)
		}
		get(req.Context(), db)
	})
	line := only(t, lines)
	if line["level"] != "WARN" || line["status"] != 200.0 || line["aws_calls"] != 2.0 || line["aws_retries"] != 2.0 || line["aws_retry_error"] != "ProvisionedThroughputExceededException" {
		t.Errorf("logged %v, want a warning with 2 calls and 2 retries", line)
	}
}

func TestCallsAtOnceCountTheirTimeOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lines := record(t)
		db := client(func() (int, string) { time.Sleep(100 * time.Millisecond); return 200, `{}` })
		serve(func(w http.ResponseWriter, req *http.Request) {
			var calls sync.WaitGroup
			for range 5 {
				calls.Go(func() { get(req.Context(), db) })
			}
			calls.Wait()
			time.Sleep(50 * time.Millisecond)
			get(req.Context(), db)
		})
		if line := only(t, lines); line["aws_calls"] != 6.0 || line["aws_ms"] != 200.0 || line["ms"] != 250.0 {
			t.Errorf("logged %v, want 6 calls in 200 of 250 ms", line)
		}
	})
}

func TestAFailureIsLoggedByItsKind(t *testing.T) {
	lines := record(t)
	db := client(func() (int, string) { return 400, `{"__type":"ValidationException","message":"secret"}` })
	wrapped := &smithy.OperationError{ServiceID: "DynamoDB", OperationName: "Query", Err: context.DeadlineExceeded}
	for _, c := range []struct {
		err   error
		level string
		want  map[string]any
	}{
		{get(context.Background(), db), "ERROR", map[string]any{"error": "ValidationException", "aws_operation": "DynamoDB Query", "aws_request_id": "AWS-ID"}},
		{wrapped, "ERROR", map[string]any{"error": "timeout", "aws_operation": "DynamoDB Query"}},
		{fmt.Errorf("secret: %w", context.Canceled), "INFO", map[string]any{"error": "canceled"}},
		{json.Unmarshal([]byte(`secret`), new(int)), "ERROR", map[string]any{"error": "*json.SyntaxError"}},
		{fmt.Errorf("secret: %w", Reason("no session returned")), "ERROR", map[string]any{"error": "no session returned"}},
		{errors.New("secret"), "ERROR", map[string]any{"error": "*errors.errorString"}},
	} {
		Error(context.Background(), "failed", c.err)
		if strings.Contains(lines.String(), "secret") {
			t.Errorf("logged the text: %s", lines)
		}
		line := only(t, lines)
		if line["level"] != c.level {
			t.Errorf("%v at %v, want %s", c.want, line["level"], c.level)
		}
		for name, want := range c.want {
			if line[name] != want {
				t.Errorf("%s is %v, want %v", name, line[name], want)
			}
		}
	}
}

func TestAPanicIsLoggedAndEndsTheRequest(t *testing.T) {
	for value, want := range map[any]string{"secret": "string", 5: "int"} {
		lines := record(t)
		var ended any
		func() {
			defer func() { ended = recover() }()
			serve(func(http.ResponseWriter, *http.Request) { panic(value) })
		}()
		if ended != http.ErrAbortHandler {
			t.Errorf("the request ended with %v", ended)
		}
		both := strings.SplitAfter(lines.String(), "\n")
		if len(both) != 3 || strings.Contains(lines.String(), "secret") {
			t.Fatalf("logged %s", lines)
		}
		if !strings.Contains(both[0], `"level":"ERROR","msg":"panic","error":"`+want+`"`) || !strings.Contains(both[0], "requestlog_test.go") || !strings.Contains(both[1], `"status":500`) {
			t.Errorf("logged %s", lines)
		}
	}
}

func TestOnlyNormalRequestsAreSampled(t *testing.T) {
	requestShare = 0
	defer func() { requestShare = 1 }()
	synctest.Test(t, func(t *testing.T) {
		lines := record(t)
		throttled := 0
		db := client(func() (int, string) {
			if throttled++; throttled == 1 {
				return 400, `{"__type":"ThrottlingException"}`
			}
			return 200, `{}`
		})
		for name, c := range map[string]struct {
			handler http.HandlerFunc
			want    string // levels
		}{
			"normal":      {func(w http.ResponseWriter, req *http.Request) { slog.InfoContext(req.Context(), "broadcast") }, ""},
			"refused":     {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, "INFO"},
			"failed":      {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, "ERROR"},
			"slow":        {func(http.ResponseWriter, *http.Request) { time.Sleep(slowRequest) }, "INFO"},
			"a warning":   {func(_ http.ResponseWriter, req *http.Request) { slog.WarnContext(req.Context(), "x") }, "WARN"},
			"a throttled": {func(_ http.ResponseWriter, req *http.Request) { get(req.Context(), db) }, "WARN"},
		} {
			serve(c.handler)
			if c.want == "" && lines.Len() > 0 || c.want != "" && (strings.Count(lines.String(), "\n") != 1 || !strings.Contains(lines.String(), c.want)) {
				t.Errorf("%s: logged %q, want %q", name, lines, c.want)
			}
			lines.Reset()
		}
	})

	requestShare = 0.5
	lines := record(t)
	const sent = 4000
	for range sent {
		serve(func(http.ResponseWriter, *http.Request) {})
	}
	if got := strings.Count(lines.String(), `"sample_share":0.5`); math.Abs(float64(got)-sent/2) > sent/10 || got != strings.Count(lines.String(), "\n") {
		t.Errorf("logged %d of %d requests, want half, each with the share", got, sent)
	}
}

func TestOnlyAUUIDIsTakenAsARequestID(t *testing.T) {
	const id = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	for sent, taken := range map[string]bool{
		id: true, strings.ToUpper(id): true, "": false, "secret": false, "{" + id + "}": false,
		"urn:uuid:" + id: false, strings.ReplaceAll(id, "-", ""): false, id[:35] + "x": false, id + "\n": false,
	} {
		_, r := Begin(context.Background(), sent)
		if (r.requestID == id) != taken || len(r.requestID) != 36 {
			t.Errorf("%q became %q", sent, r.requestID)
		}
	}
}

func TestSomeoneWhoLeftIsNoError(t *testing.T) {
	lines := record(t)
	router := http.NewServeMux()
	router.HandleFunc("GET /me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	ctx, leave := context.WithCancel(context.Background())
	leave()
	Requests(router).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/me", nil).WithContext(ctx))
	if line := only(t, lines); line["level"] != "INFO" || line["client_left"] != true {
		t.Errorf("logged %v", line)
	}
}

func TestServerErrorsHaveNoIPAddress(t *testing.T) {
	for _, address := range []string{"203.0.113.7:4711", "[2001:db8::7]:4711", "203.0.113.7"} {
		lines := record(t)
		fmt.Fprintf(ServerErrors{}, "http: TLS handshake error from %s: EOF\n", address)
		if got := only(t, lines)["error"]; got != "http: TLS handshake error from {address}: EOF" {
			t.Errorf("logged %v", got)
		}
	}
}

func TestPathShape(t *testing.T) {
	const id = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	for path, want := range map[string]string{
		"/boards/" + id + "/invite/accept": "/boards/{id}/invite/{other}",
		"/boards/Khanh@example.com/":       "/boards/{other}/",
		"/":                                "/",
		"/a/b/c/d/e/f/g/h":                 "/{other}/{other}/{other}/{other}/{other}/{other}/...",
	} {
		if got := pathShape(path); got != want {
			t.Errorf("%s has the shape %s, want %s", path, got, want)
		}
	}
}

func TestSetUpRefusesWrongSettings(t *testing.T) {
	before := slog.Default()
	defer func() { slog.SetDefault(before); requestShare = 1 }()
	for _, c := range []struct {
		name, value string
		ok          bool
	}{
		{"LOG_LEVEL", "warn", true}, {"LOG_LEVEL", "loud", false},
		{"REQUEST_LOG_SHARE", "0.001", true}, {"REQUEST_LOG_SHARE", "0", true},
		{"REQUEST_LOG_SHARE", "2", false}, {"REQUEST_LOG_SHARE", "-1", false}, {"REQUEST_LOG_SHARE", "NaN", false}, {"REQUEST_LOG_SHARE", "all", false},
	} {
		err := SetUp(func(name string) string {
			if name == c.name {
				return c.value
			}
			return ""
		})
		if (err == nil) != c.ok {
			t.Errorf("%s=%s: %v", c.name, c.value, err)
		}
	}
}

func TestNullDeviceIsNoTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) {
		t.Error("the null device counts as a terminal")
	}
}
