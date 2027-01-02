package board

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// Boards is where the handlers open boards, and what keeps their writes apart:
// the table alone, or boardmemory.Memory in front of it.
type Boards interface {
	// Open answers a member with the whole board, or gives back the status that
	// Reader.Read has for anyone else.
	Open(ctx context.Context, boardID, userID string, names Names) (Answer, int, error)
	// Exclusive runs a write of anything that Open shows. It fails with ErrBusy
	// without running it, or with the error of write, which then may have taken
	// effect or not. A condition that was not met is no error in this sense.
	Exclusive(ctx context.Context, boardID string, write func(context.Context) error) error
}

// Names gives back the names of members, in their order. It must not change them.
type Names func(ctx context.Context, members []Member) ([]string, error)

// tableOnly is Boards where nothing is kept in memory, such as on a Lambda.
type tableOnly struct{ *Reader }

func (t tableOnly) Open(ctx context.Context, boardID, userID string, names Names) (Answer, int, error) {
	whole, status, err := t.Read(ctx, boardID, userID, false)
	if err != nil || status != http.StatusOK {
		return Answer{}, status, err
	}
	return whole.Answer(ctx, names)
}

func (tableOnly) Exclusive(ctx context.Context, _ string, write func(context.Context) error) error {
	return write(ctx)
}

// ErrBusy says that others kept a board for too long to write to it.
var ErrBusy error = requestlog.Reason("the board is busy, try again")

// failureStatus is the HTTP status for a write that failed.
func failureStatus(err error) int {
	if errors.Is(err, ErrBusy) {
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// savingLimit is how long one save may take. Others of the same board may be
// waiting for it.
const savingLimit = 5 * time.Second

// Saving is the context for a save: it goes on after the browser has gone, as
// otherwise nobody would know whether the table has it.
func Saving(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), savingLimit)
}
