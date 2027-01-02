package boardmemory

import (
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// maximumDoubts is how many boards are remembered of which the store may hold an
// old copy. A store in this process never fails, so it needs none.
const maximumDoubts = 10_000

// doubts are the boards that the store failed to drop. What it holds of them must
// not be shown. Beyond the maximum it can't be told which those are, so then no
// board counts as held until the server starts again.
type doubts struct {
	count atomic.Int64 // of byBoard, or more than the maximum once that is passed
	mu    sync.Mutex
	// byBoard is until when each board has to be kept out of the store.
	byBoard map[string]time.Time
}

func (d *doubts) has(boardID string) bool {
	count := d.count.Load()
	if count == 0 || count > maximumDoubts {
		return count > 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, doubted := d.byBoard[boardID]
	return doubted || d.count.Load() > maximumDoubts
}

// remaining is for how long a board still has to be kept out.
func (d *doubts) remaining(boardID string) time.Duration {
	if d.count.Load() == 0 {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return max(0, time.Until(d.byBoard[boardID]))
}

func (d *doubts) add(boardID string, keepOut time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.count.Load() > maximumDoubts {
		return
	}
	if _, known := d.byBoard[boardID]; !known && len(d.byBoard) == maximumDoubts {
		slog.Error("too many boards could not be dropped from memory: every board is read from the table from now on", "maximum", maximumDoubts)
		d.byBoard = nil
		d.count.Store(maximumDoubts + 1)
		return
	}
	if d.byBoard == nil {
		d.byBoard = map[string]time.Time{}
	}
	d.byBoard[strings.Clone(boardID)] = time.Now().Add(keepOut)
	d.count.Store(int64(len(d.byBoard)))
}

func (d *doubts) remove(boardID string) {
	if d.count.Load() == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.count.Load() <= maximumDoubts {
		delete(d.byBoard, boardID)
		d.count.Store(int64(len(d.byBoard)))
	}
}
