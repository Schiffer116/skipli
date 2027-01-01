package requestlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"syscall"

	"github.com/aws/smithy-go"
)

// Reason is an error whose text is fixed and holds nothing of a person's, so the
// log may show it.
type Reason string

func (r Reason) Error() string { return string(r) }

// Error logs that a person was failed by us.
func Error(ctx context.Context, message string, err error, attrs ...slog.Attr) {
	logFailure(ctx, slog.LevelError, message, err, attrs)
}

// Info logs that we refused something because it was wrong.
func Info(ctx context.Context, message string, err error, attrs ...slog.Attr) {
	logFailure(ctx, slog.LevelInfo, message, err, attrs)
}

// Warn logs that something failed without failing the person.
func Warn(ctx context.Context, message string, err error, attrs ...slog.Attr) {
	logFailure(ctx, slog.LevelWarn, message, err, attrs)
}

func logFailure(ctx context.Context, level slog.Level, message string, err error, attrs []slog.Attr) {
	// Whoever asked has left, such as by closing the tab: nothing is wrong.
	if errors.Is(err, context.Canceled) {
		level = slog.LevelInfo
	}
	slog.LogAttrs(ctx, level, message, append(attrs, describe(err)...)...)
}

// describe is what the log may say of an error: its kind, and for a call to AWS
// the operation and the id by which AWS knows it.
func describe(err error) []slog.Attr {
	attrs := []slog.Attr{slog.String("error", errorKind(err))}
	var operation *smithy.OperationError
	if errors.As(err, &operation) {
		attrs = append(attrs, slog.String("aws_operation", operation.Service()+" "+operation.Operation()))
	}
	var answered interface{ ServiceRequestID() string }
	if errors.As(err, &answered) && answered.ServiceRequestID() != "" {
		attrs = append(attrs, slog.String("aws_request_id", answered.ServiceRequestID()))
	}
	return attrs
}

func errorKind(err error) string {
	var service smithy.APIError
	var reason Reason
	var system syscall.Errno
	var network net.Error
	switch {
	case err == nil:
		return "none"
	case errors.As(err, &reason):
		return string(reason)
	case errors.As(err, &service):
		return service.ErrorCode()
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.As(err, &system):
		return system.Error()
	}
	for {
		inner := errors.Unwrap(err)
		if inner == nil {
			return fmt.Sprintf("%T", err)
		}
		err = inner
	}
}
