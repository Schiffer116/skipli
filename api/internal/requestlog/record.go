package requestlog

import (
	"context"
	"encoding/base64"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/google/uuid"
)

// slowRequest is how long a request may take before it is always logged.
const slowRequest = time.Second

// requestShare is the share of the successful requests that is logged.
var requestShare = 1.0

// onLambda says that a process serves its first request after a start that the
// person waited for. On a server nobody does.
var (
	onLambda = os.Getenv("AWS_LAMBDA_RUNTIME_API") != ""
	served   atomic.Bool
)

// Record collects what the log says about one request, or one WebSocket.
type Record struct {
	started time.Time
	cold    bool
	// logged is false for a request outside the sample, until something about it
	// has to be logged after all.
	logged atomic.Bool

	mu              sync.Mutex
	requestID       string
	lambdaRequestID string
	edgeID          string
	userID          string
	boardID         string
	changeID        string

	// Calls to AWS. Several may run at once, so waiting is the time during which
	// at least one did.
	calls, retries int
	retryError     string
	running        int
	waitingSince   time.Time
	waiting        time.Duration
}

type contextKey struct{}

func fromContext(ctx context.Context) *Record {
	r, _ := ctx.Value(contextKey{}).(*Record)
	return r
}

// Begin starts the record of a request whose id is requestID, if that is a UUID,
// and a new one otherwise. Nobody can write a text of their own into the log.
func Begin(ctx context.Context, requestID string) (context.Context, *Record) {
	id, ok := validUUID(requestID)
	if !ok {
		id = uuid.NewString()
	}
	r := &Record{started: time.Now(), requestID: id, cold: onLambda && !served.Swap(true)}
	r.logged.Store(requestShare == 1 || rand.Float64() < requestShare)
	if lambda, ok := lambdacontext.FromContext(ctx); ok {
		r.lambdaRequestID = lambda.AwsRequestID
	}
	return context.WithValue(ctx, contextKey{}, r), r
}

func validUUID(id string) (string, bool) {
	if len(id) != 36 {
		return "", false
	}
	parsed, err := uuid.Parse(id)
	return parsed.String(), err == nil
}

// SetEdgeID takes the id that CloudFront gave the request, 32 bytes or more in
// base64, to ask AWS about it.
func (r *Record) SetEdgeID(id string) {
	if raw, err := base64.URLEncoding.DecodeString(id); err == nil && len(raw) >= 32 && len(raw) <= 64 {
		r.edgeID = id
	}
}

// SetUser says who the request is from, by the id in a verified token.
func SetUser(ctx context.Context, id string) {
	if r := fromContext(ctx); r != nil {
		r.mu.Lock()
		r.userID = id
		r.mu.Unlock()
	}
}

// SetBoard says which board the request is about. An id that is not a UUID may be
// any text, and no board has one, so it is left out.
func SetBoard(ctx context.Context, id string) {
	if r := fromContext(ctx); r != nil {
		r.setBoard(id)
	}
}

func (r *Record) setBoard(id string) {
	if id, ok := validUUID(id); ok {
		r.mu.Lock()
		r.boardID = id
		r.mu.Unlock()
	}
}

func (r *Record) ids() []slog.Attr {
	r.mu.Lock()
	defer r.mu.Unlock()
	attrs := make([]slog.Attr, 0, 6)
	for _, id := range []struct{ name, value string }{
		{"user_id", r.userID}, {"board_id", r.boardID}, {"change_id", r.changeID},
		{"request_id", r.requestID}, {"edge_id", r.edgeID}, {"lambda_request_id", r.lambdaRequestID},
	} {
		if id.value != "" {
			attrs = append(attrs, slog.String(id.name, id.value))
		}
	}
	return attrs
}

// Finish writes the line of a request or of a WebSocket's opening. An answer from
// 500 on is an error, unless the person has left and nobody waits for it, and one
// that AWS took several attempts for a warning.
func (r *Record) Finish(ctx context.Context, message string, status int, attrs ...slog.Attr) {
	took := time.Since(r.started)
	left := ctx.Err() == context.Canceled

	r.mu.Lock()
	calls, retries, retryError, waiting := r.calls, r.retries, r.retryError, r.waiting
	r.mu.Unlock()

	level := slog.LevelInfo
	switch {
	case status >= http.StatusInternalServerError && !left:
		level = slog.LevelError
	case retries > 0:
		level = slog.LevelWarn
	}
	sampled := r.logged.Load()
	if status >= http.StatusBadRequest || took >= slowRequest {
		r.logged.Store(true)
	}
	if !slog.Default().Enabled(ctx, level) {
		return
	}

	attrs = append(attrs, slog.Int("status", status), slog.Float64("ms", Milliseconds(took)),
		slog.Int("aws_calls", calls), slog.Float64("aws_ms", Milliseconds(waiting)), slog.Int("aws_retries", retries))
	if retryError != "" {
		attrs = append(attrs, slog.String("aws_retry_error", retryError))
	}
	if onLambda {
		attrs = append(attrs, slog.Bool("cold", r.cold))
	}
	if left {
		attrs = append(attrs, slog.Bool("client_left", true))
	}
	// So that the requests can be counted from the sample.
	if sampled && requestShare < 1 && level == slog.LevelInfo && status < http.StatusBadRequest && took < slowRequest {
		attrs = append(attrs, slog.Float64("sample_share", requestShare))
	}
	slog.LogAttrs(ctx, level, message, attrs...)
}
