package boardmemory

import (
	"context"
	"sync"
	"time"
)

// locks has a lock for each board that someone uses just now.
type locks struct {
	mu      sync.Mutex
	byBoard map[string]*turn
}

// turn is the lock of one board. Whoever has it may use loaded.
type turn struct {
	locks   *locks
	boardID string
	taken   chan struct{} // holds one element while someone has the lock
	users   int           // who have the lock or wait for it

	// loaded is the board as the last one to have the lock read it, for those who
	// waited meanwhile. It is right until someone writes the board, and is needed
	// where the store keeps nothing.
	loaded *Copy
	// last is closed once what the one before gave unlockAndRun has ended.
	last chan struct{}
}

func (l *locks) join(boardID string) *turn {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.byBoard[boardID]
	if t == nil {
		if l.byBoard == nil {
			l.byBoard = map[string]*turn{}
		}
		t = &turn{locks: l, boardID: boardID, taken: make(chan struct{}, 1)}
		l.byBoard[boardID] = t
	}
	t.users++
	return t
}

func (t *turn) leave() {
	t.locks.mu.Lock()
	defer t.locks.mu.Unlock()
	if t.users--; t.users == 0 {
		delete(t.locks.byBoard, t.boardID)
	}
}

// wait takes the lock, in the order of asking, or gives back nil after the limit
// or when ctx is done.
func (l *locks) wait(ctx context.Context, boardID string, limit time.Duration) *turn {
	t := l.join(boardID)
	select {
	case t.taken <- struct{}{}:
		return t
	default:
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case t.taken <- struct{}{}:
		return t
	case <-timer.C:
	case <-ctx.Done():
	}
	t.leave()
	return nil
}

// try takes the lock, or gives back nil if someone has it.
func (l *locks) try(boardID string) *turn {
	t := l.join(boardID)
	select {
	case t.taken <- struct{}{}:
		return t
	default:
		t.leave()
		return nil
	}
}

// unlockAndRun gives the lock back, then runs do after all that was given to it
// before.
func (t *turn) unlockAndRun(do func()) {
	before, done := t.last, make(chan struct{})
	t.last = done
	<-t.taken
	defer t.leave()
	defer close(done)
	if before != nil {
		<-before
	}
	do()
}

func (t *turn) unlock() {
	<-t.taken
	t.leave()
}
