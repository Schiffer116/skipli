package board

import (
	"fmt"
	"net/http/httptest"
	"testing"
)

// BenchmarkEntityTag is the processor time of answering for a board of 50
// tasks once it is read: sent whole, or found unchanged.
func BenchmarkEntityTag(b *testing.B) {
	whole := Whole{ID: "b1", Owner: "u1", Name: "Board", Members: []Member{{ID: "u1", Email: "u1@example.com", Name: "u1"}}}
	for c := range 5 {
		card := Card{ID: fmt.Sprintf("0b6f8f5e-2c3a-4f7e-9a51-%012d", c), Name: "Card"}
		for t := range 10 {
			card.Tasks = append(card.Tasks, Task{
				ID: fmt.Sprintf("1c7a9a6f-2c3a-4f7e-9a51-%012d", c*10+t), CardID: card.ID, Name: fmt.Sprintf("Task %d", t),
				Description: "A description of the work this task stands for, long enough to be realistic.", Status: "pending",
			})
		}
		whole.Cards = append(whole.Cards, card)
	}
	first := httptest.NewRecorder()
	writeIfChanged(first, httptest.NewRequest("GET", "/", nil), whole)
	b.Logf("%d bytes", first.Body.Len())

	for name, held := range map[string]string{"whole": "", "unchanged": first.Header().Get("ETag")} {
		b.Run(name, func(b *testing.B) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("If-None-Match", held)
			for b.Loop() {
				writeIfChanged(httptest.NewRecorder(), req, whole)
			}
		})
	}
}
