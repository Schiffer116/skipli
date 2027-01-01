package board

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

func boardsToCount(n int) []Board {
	boards := make([]Board, n)
	for i := range boards {
		boards[i].ID = fmt.Sprintf("b%d", i)
	}
	return boards
}

// Counts every board with one Query, several at a time but never more than
// the limit.
func TestCountTasksOfManyBoardsAtOnce(t *testing.T) {
	var running, most atomic.Int32
	fake := awsfake.New(t, func(_ string, body map[string]any) (int, any) {
		now := running.Add(1)
		defer running.Add(-1)
		for seen := most.Load(); now > seen && !most.CompareAndSwap(seen, now); seen = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)

		// Board b<n> has n tasks, the first of them done.
		var n int
		for _, value := range body["ExpressionAttributeValues"].(map[string]any) {
			if id := value.(map[string]any)["S"].(string); strings.HasPrefix(id, "b") {
				fmt.Sscanf(id, "b%d", &n)
			}
		}
		items := []any{}
		for i := range n {
			status := "pending"
			if i == 0 {
				status = "done"
			}
			items = append(items, map[string]any{"Status": map[string]any{"S": status}})
		}
		return 200, map[string]any{"Items": items}
	})
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, nil, testDecoder, nil)

	boards := boardsToCount(3 * maxCountsAtOnce)
	if err := h.countTasks(context.Background(), boards); err != nil {
		t.Fatal(err)
	}
	for i, b := range boards {
		if b.TaskCount != i || b.DoneCount != min(i, 1) {
			t.Errorf("%s has %d tasks, %d done; want %d, %d", b.ID, b.TaskCount, b.DoneCount, i, min(i, 1))
		}
	}
	if got := len(fake.Calls("Query")); got != len(boards) {
		t.Errorf("%d queries for %d boards", got, len(boards))
	}
	if got := most.Load(); got < 2 || got > maxCountsAtOnce {
		t.Errorf("%d queries at once, want 2 to %d", got, maxCountsAtOnce)
	}
}

func TestCountTasksStopsAtAFailure(t *testing.T) {
	fake := awsfake.New(t, func(string, map[string]any) (int, any) {
		return 400, map[string]any{"__type": "ValidationException", "message": "broken"}
	})
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, nil, testDecoder, nil)

	boards := boardsToCount(5 * maxCountsAtOnce)
	if err := h.countTasks(context.Background(), boards); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("got error %v, want the one of the table", err)
	}
	if got := len(fake.Calls("Query")); got >= len(boards) {
		t.Errorf("%d queries for %d boards after a failure", got, len(boards))
	}
}
