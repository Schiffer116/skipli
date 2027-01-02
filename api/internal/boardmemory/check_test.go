package boardmemory

import (
	"context"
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
