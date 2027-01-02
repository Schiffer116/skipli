// Package boardmemory keeps boards on a server, so that opening one doesn't read
// the table again. The table stays the truth: a copy only ever shows what the
// table has confirmed, and every doubt is settled by dropping the copy.
//
// This package decides when a board is loaded, changed and dropped, and who may
// see it. Where the copies are is behind copystore.Store; see there for what a
// store outside the process would still need. The order of changes comes from a
// lock per board, which holds for this process only. So it has to be the only one
// that writes the table. If several servers ever do, Memory.lock is the one place
// to add what orders them; the versions of the store already keep an older copy
// from replacing a newer one.
package boardmemory

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/requestlog"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

const (
	// defaultWaitLimit is no shorter than what board.Saving gives one save.
	defaultWaitLimit = 5 * time.Second
	// maximumID is DynamoDB's limit for the key of a board, in bytes. The table
	// refuses a longer one, which someone made up, and so nothing is kept for it.
	maximumID = 2048
	// uncertainty is how long a board isn't kept after a write whose result is
	// unknown, as it may still reach the table. It is well above the time that
	// board.Saving gives a write.
	uncertainty = 10 * time.Second
)

// Memory opens and changes boards. It is safe for use by many requests at once.
type Memory struct {
	db      *dynamodb.Client
	table   string
	reader  *board.Reader
	changes *boardchange.Store
	store   copystore.Store[*Copy]
	locks   locks
	doubts  doubts
	// waitLimit is how long a request waits for others of the same board.
	waitLimit time.Duration
	// check is set by NewCheck.
	check bool
}

func New(db *dynamodb.Client, table string, reader *board.Reader, store copystore.Store[*Copy]) *Memory {
	return &Memory{
		db: db, table: table, reader: reader, store: store, waitLimit: defaultWaitLimit,
		// A change is placed by what is read just before. Out of date, it would
		// place two new cards side by side where a copy shows one after the other.
		changes: boardchange.NewStore(db, table).WithConsistentReads(),
	}
}

// Open answers as board.Boards describes, from a copy if there is one.
func (m *Memory) Open(ctx context.Context, boardID, userID string, names board.Names) (board.Answer, int, error) {
	if m.check {
		whole, status, err := m.openChecked(ctx, boardID, userID)
		if err != nil || status != http.StatusOK {
			return board.Answer{}, status, err
		}
		return m.answerChecked(ctx, whole, names)
	}
	c, status, err := m.open(ctx, boardID, userID)
	if err != nil || status != http.StatusOK {
		return board.Answer{}, status, err
	}
	of, err := names(ctx, c.Board.Members)
	if err != nil {
		return board.Answer{}, 0, err
	}
	return c.answer(of), http.StatusOK, nil
}

// open gives back the board with the status of board.Reader.Read. It waits for a
// write of Exclusive, but never for an edit being saved.
func (m *Memory) open(ctx context.Context, boardID, userID string) (*Copy, int, error) {
	c, usable := m.look(ctx, boardID)
	if c.Present {
		return shown(c.Value, userID)
	}
	if usable {
		if c, status, err, done := m.load(ctx, boardID, userID, m.waitLimit); done {
			return c, status, err
		}
	}
	// Nothing can be kept now, so nobody has to wait for anybody.
	whole, status, err := m.reader.Read(ctx, boardID, userID, true)
	if err != nil || status != http.StatusOK {
		return nil, status, err
	}
	return newCopy(whole), status, nil
}

func shown(c *Copy, userID string) (*Copy, int, error) {
	if !c.isMember(userID) {
		return nil, http.StatusForbidden, nil
	}
	return c, http.StatusOK, nil
}

// look gives back the copy held of a board. Without one, usable says whether it
// is worth loading one to keep.
func (m *Memory) look(ctx context.Context, boardID string) (held copystore.Held[*Copy], usable bool) {
	if len(boardID) > maximumID {
		return copystore.Held[*Copy]{}, false
	}
	if m.doubts.has(boardID) {
		m.settle(ctx, boardID)
		return copystore.Held[*Copy]{}, false
	}
	held, err := m.store.Get(ctx, boardID)
	if err != nil {
		return copystore.Held[*Copy]{}, false
	}
	return held, !held.Withheld
}

// load reads a board and keeps it. Of many who open a board at once, one reads
// it, and the others wait and share what it found. done is false if the table has
// to be read without keeping the board.
func (m *Memory) load(ctx context.Context, boardID, userID string, waitLimit time.Duration) (c *Copy, status int, err error, done bool) {
	turn := m.locks.wait(ctx, boardID, waitLimit)
	if turn == nil {
		return nil, 0, nil, false
	}
	defer turn.unlock()

	if turn.loaded == nil {
		held, usable := m.look(ctx, boardID)
		if !held.Present {
			if !usable {
				return nil, 0, nil, false
			}
			from, err := m.store.Drop(ctx, boardID, 0)
			if err != nil {
				return nil, 0, nil, false
			}
			// Also for someone who is refused: the next one finds it, and needn't
			// read it while others wait.
			whole, status, err := m.reader.ReadForAll(ctx, boardID, true)
			if err != nil || status != http.StatusOK {
				return nil, status, err, true
			}
			held.Value = newCopy(whole)
			// Kept or not, what was read is right.
			m.store.Replace(ctx, boardID, from, held.Value)
		}
		turn.loaded = held.Value
	}
	c, status, err = shown(turn.loaded, userID)
	return c, status, err, true
}

// accessWaitLimit is how long Access waits for others of the same board. Longer
// than that, and asking the table costs less than waiting.
const accessWaitLimit = 250 * time.Millisecond

// Access answers whether someone may open a board, as access.Check does. It loads
// the board if it can be kept, as who asks this mostly opens it too. Otherwise, or
// while a write of Exclusive takes long, it reads the membership alone.
func (m *Memory) Access(ctx context.Context, boardID, userID string) (int, error) {
	if m.check {
		return access.Check(ctx, m.db, m.table, boardID, userID)
	}
	c, usable := m.look(ctx, boardID)
	if c.Present {
		_, status, err := shown(c.Value, userID)
		return status, err
	}
	if usable {
		if _, status, err, done := m.load(ctx, boardID, userID, min(m.waitLimit, accessWaitLimit)); done {
			return status, err
		}
	}
	return access.CheckNow(ctx, m.db, m.table, boardID, userID)
}

// Summary is what a list shows of a board, as board.Summaries describes. It loads
// the board: counting its tasks reads most of it anyway, and who sees a list mostly
// opens a board next.
func (m *Memory) Summary(ctx context.Context, boardID, userID string) (board.Board, int, error) {
	c, status, err := m.open(ctx, boardID, userID)
	if err != nil || status != http.StatusOK {
		return board.Board{}, status, err
	}
	tasks := c.Stray
	for _, card := range c.Cards {
		tasks.All += card.Tasks.All
		tasks.Done += card.Tasks.Done
	}
	return board.Board{
		ID: c.Board.ID, Owner: c.Board.Owner, Name: c.Board.Name, Description: c.Board.Description,
		TaskCount: tasks.All, DoneCount: tasks.Done,
	}, status, nil
}

// errUnavailable asks the app to send a change again: it does so after any 5xx,
// and every change may be applied twice.
var errUnavailable = &boardchange.Refusal{Status: http.StatusServiceUnavailable, Message: "failed to apply change, try again"}

var errNotMember = &boardchange.Refusal{Status: http.StatusForbidden, Message: "not a member of this board"}

// Change saves a change of a member's to the table, then to the copy, if there is
// one. Until it is saved others are shown the board without it. Membership is
// checked in the same turn, so that no removal can come between. Once the change is
// saved it runs saved: for the changes of one board in the order of saving, one at
// a time. Others may use the board meanwhile.
func (m *Memory) Change(ctx context.Context, userID string, c boardchange.Change, saved func()) error {
	turn := m.lock(ctx, c.BoardID)
	if turn == nil {
		return errUnavailable
	}
	unlocked := false
	defer func() {
		if !unlocked {
			turn.unlock()
		}
	}()
	if err := m.change(ctx, turn, userID, c); err != nil {
		return err
	}
	unlocked = true
	turn.unlockAndRun(saved)
	return nil
}

func (m *Memory) change(ctx context.Context, turn *turn, userID string, c boardchange.Change) error {
	turn.loaded = nil
	saving, cancel := board.Saving(ctx)
	defer cancel()

	held, _ := m.look(saving, c.BoardID)
	if held.Present && !m.check {
		if !held.Value.isMember(userID) {
			return errNotMember
		}
	} else {
		member, err := access.IsMember(saving, m.db, m.table, c.BoardID, userID)
		if err != nil {
			requestlog.Error(ctx, "failed to check membership", err)
			return errUnavailable
		}
		if !member {
			return errNotMember
		}
	}

	// Whatever goes wrong from here on, the copy doesn't outlive it.
	followed := false
	defer func() {
		if !followed {
			m.drop(ctx, c.BoardID, uncertainty)
		}
	}()
	taskCard := ""
	if held.Present && !m.check {
		taskCard = held.Value.cardOf(c.TaskID)
	}
	err := m.changes.ApplyIn(saving, c, taskCard)
	var refusal *boardchange.Refusal
	if err != nil && !errors.As(err, &refusal) {
		// Even a clear refusal by DynamoDB says nothing of the attempts that the
		// SDK made before.
		requestlog.Error(ctx, "failed to apply change", err, slog.String("type", c.Type))
		return errUnavailable
	}
	m.follow(ctx, held, c, err)
	followed = true
	return err
}

// follow brings the copy to what the table has after a change that was saved or
// refused.
func (m *Memory) follow(ctx context.Context, held copystore.Held[*Copy], c boardchange.Change, saved error) {
	if !held.Present {
		m.drop(ctx, c.BoardID, 0)
		return
	}
	cards, changed, expected := held.Value.reduce(c)
	if expected == errAmbiguous {
		m.drop(ctx, c.BoardID, 0)
		return
	}
	if outcome(saved) != outcome(expected) {
		slog.WarnContext(ctx, "dropped a board from memory, as the table answered a change otherwise",
			"type", c.Type, "table_status", outcome(saved), "memory_status", outcome(expected))
		m.drop(ctx, c.BoardID, 0)
		return
	}
	if saved != nil {
		return
	}
	// The table may place something moved elsewhere than Reduce does.
	if c.Type == boardchange.MoveCard || c.Type == boardchange.MoveTask {
		m.drop(ctx, c.BoardID, 0)
		return
	}
	kept, err := m.store.Replace(context.WithoutCancel(ctx), c.BoardID, held.Version, held.Value.with(cards, changed))
	if err != nil || !kept {
		m.drop(ctx, c.BoardID, 0)
	}
}

// outcome is the status that a change is answered with.
func outcome(err error) int {
	if err == nil {
		return http.StatusNoContent
	}
	return boardchange.Status(err)
}

// Exclusive runs a write to a board other than a Change, with no edit or load of
// it meanwhile. No copy from before it is shown from its start on. An error
// of write means that it may or may not have taken effect; anything it knows, such
// as that a condition was not met, it has to keep for itself. It should only write
// the table, as others wait for it.
func (m *Memory) Exclusive(ctx context.Context, boardID string, write func(context.Context) error) error {
	turn := m.lock(ctx, boardID)
	if turn == nil {
		return board.ErrBusy
	}
	defer turn.unlock()
	turn.loaded = nil

	m.drop(ctx, boardID, 0)
	keepOut := uncertainty
	defer func() { m.drop(ctx, boardID, keepOut) }()
	err := write(ctx)
	if err == nil {
		keepOut = 0
	}
	return err
}

// drop makes sure that no copy from before is shown, even if the caller is gone
// or the store fails.
func (m *Memory) drop(ctx context.Context, boardID string, keepOut time.Duration) {
	keepOut = max(keepOut, m.doubts.remaining(boardID))
	if _, err := m.store.Drop(context.WithoutCancel(ctx), boardID, keepOut); err != nil {
		requestlog.Warn(ctx, "failed to drop a board from memory, reading the table for it", err)
		m.doubts.add(boardID, keepOut)
		return
	}
	m.doubts.remove(boardID)
}

// settle tries again to drop a board that could not be dropped. It leaves that to
// another request that is at it, and to a write, which drops the board anyway.
func (m *Memory) settle(ctx context.Context, boardID string) {
	if turn := m.locks.try(boardID); turn != nil {
		defer turn.unlock()
		if m.doubts.has(boardID) {
			m.drop(ctx, boardID, 0)
		}
	}
}

// lock waits for the turn to load or write a board. It gives back nil when that
// takes too long or the caller is gone.
func (m *Memory) lock(ctx context.Context, boardID string) *turn {
	return m.locks.wait(ctx, boardID, m.waitLimit)
}
