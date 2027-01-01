// Package requestlog is the API's log: one line for each request, and every
// other line with the ids of the request it belongs to.
//
// The log never holds email addresses, names, texts, tokens or codes, nor an
// address with its query. So callers pass an error to Error, Warn or Info, which
// write what kind it is, and never its text, as it may repeat the value that it
// complains about. Ids are logged only if they have the form of one.
package requestlog

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"
)

// SetUp makes this the log of the whole program, also of what is written with
// the log package. Two variables change it:
//
//   - LOG_LEVEL: debug, info (the default, but debug on a terminal), warn or error.
//   - REQUEST_LOG_SHARE: which share of the successful requests is logged, such as
//     0.001 on a server under full load. The default is 1. Slow requests, refusals,
//     warnings and errors are always logged.
func SetUp(getenv func(string) string) error {
	terminal := isTerminal(os.Stderr)
	level := slog.LevelInfo
	if terminal {
		level = slog.LevelDebug
	}
	if setting := getenv("LOG_LEVEL"); setting != "" {
		if err := level.UnmarshalText([]byte(setting)); err != nil {
			return fmt.Errorf("LOG_LEVEL: %w", err)
		}
	}
	share := 1.0
	if setting := getenv("REQUEST_LOG_SHARE"); setting != "" {
		var err error
		if share, err = strconv.ParseFloat(setting, 64); err != nil || !(share >= 0 && share <= 1) {
			return fmt.Errorf("REQUEST_LOG_SHARE: %q is not a number from 0 to 1", setting)
		}
	}
	slog.SetDefault(New(os.Stderr, terminal, level))
	requestShare = share
	return nil
}

// isTerminal is also false for /dev/null, which is a character device as well.
func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}

// New writes JSON, or text for people to read.
func New(w io.Writer, text bool, level slog.Level) *slog.Logger {
	options := &slog.HandlerOptions{Level: level}
	if !text {
		return slog.New(handler{slog.NewJSONHandler(w, options)})
	}
	options.ReplaceAttr = func(groups []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey && len(groups) == 0 {
			a.Value = slog.StringValue(a.Value.Time().Format("15:04:05.000"))
		}
		return a
	}
	return slog.New(handler{slog.NewTextHandler(w, options)})
}

// handler adds the ids of the request in the context, and leaves out the normal
// lines of a request that is not part of the sample.
type handler struct{ slog.Handler }

func (h handler) Enabled(ctx context.Context, level slog.Level) bool {
	if r := fromContext(ctx); r != nil && level < slog.LevelWarn && !r.logged.Load() {
		return false
	}
	return h.Handler.Enabled(ctx, level)
}

func (h handler) Handle(ctx context.Context, line slog.Record) error {
	if r := fromContext(ctx); r != nil {
		line = line.Clone()
		line.AddAttrs(r.ids()...)
	}
	return h.Handler.Handle(ctx, line)
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return handler{h.Handler.WithAttrs(attrs)}
}

func (h handler) WithGroup(name string) slog.Handler { return handler{h.Handler.WithGroup(name)} }

// Milliseconds is a duration as the log shows it, with one decimal.
func Milliseconds(d time.Duration) float64 {
	return float64(d.Round(100*time.Microsecond).Microseconds()) / 1000
}
