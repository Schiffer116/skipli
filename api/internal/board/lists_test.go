package board

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

type sameSummary struct{}

func (sameSummary) Summary(_ context.Context, boardID, _ string) (Board, int, error) {
	return Board{ID: boardID}, http.StatusOK, nil
}

// Should the index have taken longer than expected, a list that lacks a board does
// not stay for good.
func TestAnOldListIsReadAgain(t *testing.T) {
	table := awsfake.NewTable()
	table.Put(map[string]any{"PK": map[string]any{"S": "b1"}, "SK": map[string]any{"S": "MEMBER#u1"}, "Member": map[string]any{"S": "u1"}})
	h := (&Handler{db: awsfake.New(t, table.Respond).DynamoDB(), table: "Skipli"}).RememberLists(sameSummary{})
	for age, want := range map[time.Duration]int{listAge - time.Minute: 0, listAge + time.Second: 1} {
		version, _ := h.lists.held.Drop(t.Context(), "u1", 0)
		h.lists.held.Replace(t.Context(), "u1", version, placements{read: time.Now().Add(-age)})
		if boards, _, err := h.listFromMemory(t.Context(), "u1"); err != nil || len(boards) != want {
			t.Errorf("a list %v old shows %d boards, %v; want %d", age, len(boards), err, want)
		}
	}
}
