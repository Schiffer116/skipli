package boardmemory

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"

	"github.com/Schiffer116/skipli/api/internal/board"
)

// NewCheck makes a Memory that decides nothing: each answer and each membership
// comes from the table. It keeps boards as ever and logs where they differ from
// the table, which is either a fault of this package or the work of another writer.
// So it may run on a table that others write to.
func NewCheck(m *Memory) *Memory {
	m.check = true
	return m
}

// openChecked reads a board from the table and compares it with the copy, if there
// is one. It does so in the board's turn, as an edit that is saved but not yet
// followed by the copy would look like a difference.
func (m *Memory) openChecked(ctx context.Context, boardID, userID string) (board.Whole, int, error) {
	turn := m.lock(ctx, boardID)
	if turn == nil {
		return m.reader.Read(ctx, boardID, userID, true)
	}
	defer turn.unlock()
	held, usable := m.look(ctx, boardID)
	from := held.Version
	if usable && !held.Present {
		var err error
		if from, err = m.store.Drop(ctx, boardID, 0); err != nil {
			usable = false
		}
	}
	whole, status, err := m.reader.Read(ctx, boardID, userID, true)
	if err != nil || !usable {
		return whole, status, err
	}
	what := ""
	if held.Present {
		expected, expectedStatus, _ := shown(held.Value, userID)
		if expectedStatus != status {
			what = "whether they may open it"
		} else if status == http.StatusOK {
			what = difference(expected.whole(), whole)
		}
		if what == "" {
			return whole, status, nil
		}
		// The line gets the ids of the board and the person from the request.
		slog.WarnContext(ctx, "the memory of a board differs from the table", "difference", what)
	}
	if status == http.StatusOK {
		m.store.Replace(ctx, boardID, from, newCopy(whole))
	} else if what != "" {
		m.drop(ctx, boardID, 0)
	}
	return whole, status, nil
}

// answerChecked answers with a board from the table, and logs if memory would have
// made another answer of the same board.
func (m *Memory) answerChecked(ctx context.Context, whole board.Whole, names board.Names) (board.Answer, int, error) {
	var of []string
	answer, status, err := whole.Answer(ctx, func(ctx context.Context, members []board.Member) (_ []string, err error) {
		of, err = names(ctx, members)
		return of, err
	})
	if err != nil {
		return answer, status, err
	}
	copied := newCopy(whole)
	if held, _ := m.look(ctx, whole.ID); held.Present && difference(held.Value.whole(), whole) == "" {
		copied = held.Value // made by the edits before
	}
	if what := answerDifference(copied.answer(of), answer); what != "" {
		slog.WarnContext(ctx, "the memory of a board differs from the table", "difference", what)
		m.drop(ctx, whole.ID, 0)
	}
	return answer, status, nil
}

// answerDifference is what a browser would be sent otherwise, or nothing.
func answerDifference(got, want board.Answer) string {
	if got.Tag != want.Tag {
		return "the entity tag"
	}
	if !bytes.Equal(got.Text(), want.Text()) {
		return "the answer"
	}
	if got.Compressed == nil {
		return ""
	}
	reader, err := gzip.NewReader(bytes.NewReader(got.Compressed()))
	if err == nil {
		var text []byte
		if text, err = io.ReadAll(reader); err == nil && bytes.Equal(text, want.Text()) {
			return ""
		}
	}
	return "the compressed answer"
}

// difference names the first thing in which two boards are shown differently, or
// nothing. It holds ids only, as it is for the log.
func difference(a, b board.Whole) string {
	if a.ID != b.ID || a.Owner != b.Owner || a.Name != b.Name || a.Description != b.Description {
		return "the board itself"
	}
	if !slices.Equal(a.Members, b.Members) {
		return "the members"
	}
	id := func(c board.Card) string { return c.ID }
	if what := order(a.Cards, b.Cards, id); what != "" {
		return "the cards, " + what
	}
	for i, card := range a.Cards {
		other := b.Cards[i]
		if card.Name != other.Name || card.Description != other.Description {
			return "card " + card.ID
		}
		if what := order(card.Tasks, other.Tasks, func(t board.Task) string { return t.ID }); what != "" {
			return "the tasks of card " + card.ID + ", " + what
		}
		for j, task := range card.Tasks {
			theirs := other.Tasks[j]
			task.Order, theirs.Order = 0, 0 // not shown, and not kept up to date
			if task != theirs {
				return "task " + task.ID
			}
		}
	}
	return ""
}

// order says how the ids of two lists differ, or nothing.
func order[T any](a, b []T, id func(T) string) string {
	same := func(x, y T) bool { return id(x) == id(y) }
	if slices.EqualFunc(a, b, same) {
		return ""
	}
	sorted := func(list []T) []T {
		return slices.SortedFunc(slices.Values(list), func(x, y T) int { return cmp.Compare(id(x), id(y)) })
	}
	if slices.EqualFunc(sorted(a), sorted(b), same) {
		return "by their order"
	}
	return "by which there are"
}
