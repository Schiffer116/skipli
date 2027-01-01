package requestlog

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/smithy-go/middleware"
)

// MeasureCalls is an option of an AWS client, or of the configuration for all of
// them. It adds each call to the record of the request it is made for: the SDK
// repeats refused calls silently, which otherwise only shows as a slow request.
func MeasureCalls(stack *middleware.Stack) error {
	return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("MeasureCalls", func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
		r := fromContext(ctx)
		if r == nil {
			return next.HandleInitialize(ctx, in)
		}
		r.beginCall()
		out, metadata, err := next.HandleInitialize(ctx, in)
		attempts, _ := retry.GetAttemptResults(metadata)
		r.endCall(attempts)
		return out, metadata, err
	}), middleware.Before)
}

func (r *Record) beginCall() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.running++; r.running == 1 {
		r.waitingSince = time.Now()
	}
}

func (r *Record) endCall(attempts retry.AttemptResults) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running--; r.running == 0 {
		r.waiting += time.Since(r.waitingSince)
	}
	for _, attempt := range attempts.Results {
		if attempt.Retried {
			r.retries++
			r.retryError = errorKind(attempt.Err)
		}
	}
}
