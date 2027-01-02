package boardmemory

import (
	"context"
	"net/http"
	"testing"

	"github.com/Schiffer116/skipli/api/internal/board"
)

// A fault in making answers is found although the boards are equal.
func TestCheckingLooksAtTheFinishedAnswer(t *testing.T) {
	names := []string{"Ann", "Bea"}
	whole := example(3, 9)
	want, _, err := whole.Answer(context.Background(), func(context.Context, []board.Member) ([]string, error) { return names, nil })
	if err != nil {
		t.Fatal(err)
	}
	if what := answerDifference(newCopy(whole).answer(names), want); what != "" {
		t.Errorf("finds %q in the right answer", what)
	}
	for part, spoil := range map[string]func(a *board.Answer){
		"the entity tag": func(a *board.Answer) { a.Tag = "other" },
		"the answer":     func(a *board.Answer) { a.Text = func() []byte { return []byte("{}") } },
		"the compressed answer": func(a *board.Answer) {
			damaged := a.Compressed()
			damaged[len(damaged)-6]++
			a.Compressed = func() []byte { return damaged }
		},
	} {
		spoiled := newCopy(whole).answer(names)
		spoil(&spoiled)
		if what := answerDifference(spoiled, want); what != part {
			t.Errorf("finds %q, want %q", what, part)
		}
	}
}

func TestCheckingDropsABoardThatWouldBeAnsweredOtherwise(t *testing.T) {
	m, table, _ := newMemory(t, newMap(), nil)
	NewCheck(m)
	put(table, "b1", 1, "text")
	names := func(_ context.Context, members []board.Member) ([]string, error) {
		return make([]string, len(members)), nil
	}
	open := func() *Copy {
		if _, status, err := m.Open(t.Context(), "b1", "u-member", names); err != nil || status != http.StatusOK {
			t.Fatal(status, err)
		}
		held, _ := m.look(t.Context(), "b1")
		return held.Value
	}
	open()
	held := open()
	if held == nil || open() != held {
		t.Fatal("does not keep the board")
	}
	spoiled := *held.latest.Load()
	spoiled.tag = "other"
	held.latest.Store(&spoiled)
	if open() != nil {
		t.Error("keeps the board although its answer is wrong")
	}
}
