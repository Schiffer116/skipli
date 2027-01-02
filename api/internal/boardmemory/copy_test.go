package boardmemory

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/google/uuid"

	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/compression"
	"github.com/Schiffer116/skipli/api/internal/copystore"
)

// A store outside the process would have to keep a copy as bytes.
func TestACopySurvivesBeingWrittenAsBytes(t *testing.T) {
	before := newCopy(example(3, 5))
	bytes, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	after := new(Copy)
	if err := json.Unmarshal(bytes, after); err != nil || !reflect.DeepEqual(before, after) {
		t.Errorf("read back as %+v, %v", after, err)
	}
	names := []string{"A", "B"}
	if got, want := before.answer(names), after.answer(names); got.Tag != want.Tag || !reflect.DeepEqual(got.Compressed(), want.Compressed()) {
		t.Error("answers otherwise once read back")
	}
}

// example is a board with texts that JSON and HTML treat in special ways.
func example(cards, tasks int) board.Whole {
	whole := board.Whole{ID: "b1", Owner: "u", Name: `"x" <é>`, Description: "a\nb", Members: []board.Member{{ID: "u", Email: "e"}, {ID: "v", Email: "f"}}, Cards: []board.Card{}}
	for c := range cards {
		card := board.Card{ID: fmt.Sprint("c", c), Name: "]}", Description: `{"id":"t0-0"`, Tasks: []board.Task{}}
		for n := range tasks {
			card.Tasks = append(card.Tasks, board.Task{ID: fmt.Sprintf("t%d-%d", c, n), CardID: card.ID, Name: "tiếng Việt", Description: "\u2028 & \\", Status: "pending"})
		}
		whole.Cards = append(whole.Cards, card)
	}
	return whole
}

// same fails unless a copy answers as the board itself would be encoded.
func same(t *testing.T, c *Copy, whole board.Whole, names []string) {
	t.Helper()
	want, _, err := whole.Answer(context.Background(), func(context.Context, []board.Member) ([]string, error) { return names, nil })
	if err != nil {
		t.Fatal(err)
	}
	got := c.answer(names)
	if got.Tag != want.Tag || !bytes.Equal(got.Text(), want.Text()) {
		t.Fatalf("answers\n%s %s\nwant\n%s %s", got.Tag, got.Text(), want.Tag, want.Text())
	}
	if short := len(want.Text()) < 1024; short != (got.Compressed == nil) {
		t.Fatalf("compressed: %t, for %d bytes", got.Compressed != nil, len(want.Text()))
	}
	if got.Compressed == nil {
		return
	}
	reader, err := gzip.NewReader(bytes.NewReader(got.Compressed()))
	if err != nil {
		t.Fatal(err)
	}
	if text, err := io.ReadAll(reader); err != nil || !bytes.Equal(text, want.Text()) {
		t.Fatalf("compressed it is %s, %v", text, err)
	}
}

func TestACopyAnswersAsTheBoardItself(t *testing.T) {
	names := []string{"Ann", "Bea <b>"}
	for _, size := range [][2]int{{0, 0}, {1, 0}, {1, 3}, {7, 9}, {2, 2_000}} {
		whole := example(size[0], size[1])
		same(t, newCopy(whole), whole, names)
	}
}

// Every copy comes from the one before it, as on a server.
func TestAChangedCopyAnswersAsTheChangedBoard(t *testing.T) {
	var whole board.Whole
	var c *Copy
	pick := func(from ...string) string { return from[rand.IntN(len(from))] }
	kinds := []string{boardchange.CreateCard, boardchange.UpdateCard, boardchange.DeleteCard, boardchange.MoveCard,
		boardchange.CreateTask, boardchange.UpdateTask, boardchange.UpdateTask, boardchange.DeleteTask, boardchange.MoveTask, boardchange.CleanUp}
	accepted := map[string]int{}
	for step := range 2_000 {
		if step%100 == 0 { // or hardly a card would be left
			whole = example(5, 4)
			c = newCopy(whole)
		}
		card, task := fmt.Sprint("c", rand.IntN(6)), func() string { return fmt.Sprintf("t%d-%d", rand.IntN(5), rand.IntN(5)) }
		name, before := pick("one", `"two" </b>`, "", "ba"), task()
		change := boardchange.Change{Type: kinds[rand.IntN(len(kinds))], BoardID: "b1", CardID: card, TaskID: task(), NewCardID: fmt.Sprint("c", rand.IntN(6)),
			Name: &name, BeforeID: &before, TaskIDs: []string{task(), task()}}
		if created := fmt.Sprintf("0b6f8f5e-2c3a-4f7e-9a51-%012d", rand.IntN(3)); change.Type == boardchange.CreateCard || rand.IntN(4) == 0 {
			change.CardID = created
		} else if change.Type == boardchange.CreateTask || rand.IntN(4) == 0 {
			change.TaskID = created
		}
		if rand.IntN(50) == 0 {
			change.TaskID = card // no task has it
		}
		names := []string{pick("Ann", "Al"), "Bea"}

		refused := boardchange.Reduce(&whole, change)
		cards, changed, err := c.reduce(change)
		if fmt.Sprint(err) != fmt.Sprint(refused) {
			t.Fatalf("step %d, %+v: gives %v, want %v", step, change, err, refused)
		}
		if err == nil {
			accepted[change.Type]++
			old := c
			c = c.with(cards, changed)
			if change.Type == boardchange.UpdateTask {
				shared := 0
				for i := range c.Cards {
					if &c.Cards[i].Text[0] == &old.Cards[i].Text[0] {
						shared++
					}
				}
				if shared < len(c.Cards)-1 {
					t.Fatalf("changing a task made %d of %d cards again", len(c.Cards)-shared, len(c.Cards))
				}
			}
		}
		same(t, c, whole, names)
	}
	for _, kind := range kinds {
		if accepted[kind] == 0 {
			t.Errorf("no %s was accepted", kind)
		}
	}
}

// An edit compresses only the cards around it again, and a card that is added or
// taken away only those up to where the groups are as before.
func TestAnEditKeepsTheOtherGroups(t *testing.T) {
	names := []string{"Ann", "Bea"}
	for _, kind := range []string{boardchange.UpdateCard, boardchange.DeleteCard, boardchange.CreateCard} {
		before := newCopy(example(60, 6))
		before.answer(names).Compressed()
		name := "New"
		cards, changed, err := before.reduce(boardchange.Change{Type: kind, BoardID: "b1", CardID: map[bool]string{true: uuid.NewString(), false: "c30"}[kind == boardchange.CreateCard], Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		after, kept := before.with(cards, changed), 0
		for _, g := range after.grouped(nil) {
			if g.compressed.made.Load() != nil {
				kept++
			}
		}
		groups := len(after.grouped(nil))
		t.Logf("%s keeps %d of %d groups", kind, kept, groups)
		if groups < 5 || kind != boardchange.DeleteCard && kept < groups-1 || kept < groups/3 {
			t.Errorf("%s keeps %d of %d groups", kind, kept, groups)
		}
	}
}

// Ids are random, so a board of short cards has little else to compress.
func TestShortCardsAreCompressedTogether(t *testing.T) {
	whole := board.Whole{ID: "b1", Owner: "u", Name: "Board", Members: []board.Member{{ID: "u", Email: "e"}}}
	for n := range 200 {
		whole.Cards = append(whole.Cards, board.Card{ID: uuid.NewString(), Name: fmt.Sprint("Card ", n), Tasks: []board.Task{}})
	}
	answer := newCopy(whole).answer([]string{"Ann"})
	text := answer.Text()
	apart, together := len(answer.Compressed()), len(compression.Piece(text))
	if t.Logf("%d bytes, compressed %d, as one piece %d", len(text), apart, together); apart > together*5/4 {
		t.Errorf("compressed to %d bytes, as one piece it has %d", apart, together)
	}
}

// The table changes the task in the card that the change names, and only it.
func TestATaskHeldTwiceIsNotChangedInMemory(t *testing.T) {
	whole := example(3, 3)
	whole.Cards[2].Tasks[1].ID = "t0-0"
	status := "done"
	for _, change := range []boardchange.Change{{Type: boardchange.UpdateTask, Status: &status}, {Type: boardchange.DeleteTask}, {Type: boardchange.MoveTask, NewCardID: "c1"}} {
		change.BoardID, change.CardID, change.TaskID = "b1", "c2", "t0-0"
		if _, _, err := newCopy(whole).reduce(change); err != errAmbiguous {
			t.Errorf("%s gives %v", change.Type, err)
		}
	}
}

// Two people may see different names for a moment, as each open reads them.
func TestManyAnswersAtOnceFromOneCopy(t *testing.T) {
	whole := example(3, 5)
	c := newCopy(whole)
	var all sync.WaitGroup
	for reader := range 8 {
		all.Go(func() {
			for n := range 50 {
				same(t, c, whole, []string{fmt.Sprint("Ann ", (reader+n)%3), "Bea"})
			}
		})
	}
	all.Wait()
}

func TestAnAnswerIsMadeOnce(t *testing.T) {
	c := newCopy(example(3, 5))
	answer := c.answer([]string{"Ann", "Bea"})
	latest := c.latest.Load()
	first := c.grouped(nil)[0]
	if first.compressed.made.Load() != nil {
		t.Error("compressed what nobody asked for")
	}
	answer.Compressed()
	piece := first.compressed.made.Load()
	if answer.Compressed(); piece == nil || c.grouped(nil)[0] != first || first.compressed.made.Load() != piece {
		t.Error("compressed cards again")
	}
	if c.answer([]string{"Ann", "Bea"}); c.latest.Load() != latest {
		t.Error("made the same answer again")
	}
	if c.answer([]string{"Ann", "Bo"}); c.latest.Load() == latest {
		t.Error("kept an answer with another name")
	}
}

func TestSizeIsNearTheMemoryTaken(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		runtime.GC() // empties the pool of compressors
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	const id = "00000000-0000-4000-8000-00000000000"
	for _, c := range []struct {
		boards                int64
		members, cards, tasks int
		description           string
	}{{2_000, 1, 1, 1, ""}, {1_000, 30, 1, 1, ""}, {500, 6, 6, 12, "words of a description"}, {200, 6, 30, 1, ""}, {50, 6, 6, 200, strings.Repeat("words ", 50)}} {
		whole := board.Whole{ID: id, Owner: id, Name: "Board"}
		var names []string
		for range c.members {
			whole.Members = append(whole.Members, board.Member{ID: id, Email: "somebody@example.com"})
			names = append(names, strings.Repeat("ế", 50)) // as long as a name may be
		}
		for range c.cards {
			card := board.Card{ID: id, Name: "Card"}
			for n := range c.tasks {
				card.Tasks = append(card.Tasks, board.Task{ID: fmt.Sprint(id, n), CardID: id, Name: fmt.Sprint("Task ", n), Description: c.description, Status: "pending"})
			}
			whole.Cards = append(whole.Cards, card)
		}
		var copies []*Copy
		read := func() {
			one := newCopy(whole)
			if answer := one.answer(names); answer.Compressed != nil {
				answer.Compressed()
			}
			copies = append(copies, one)
		}
		read()
		before := heap()
		for range c.boards {
			read()
		}
		taken, size := (heap()-before)/c.boards, copies[0].Size()
		t.Logf("%d members, %d cards of %d tasks: takes %d bytes, estimated as %d", c.members, c.cards, c.tasks, taken, size)
		if size < taken*9/10 || size > taken*3/2+500 {
			t.Errorf("%d members, %d cards of %d tasks: takes %d bytes, estimated as %d", c.members, c.cards, c.tasks, taken, size)
		}
		runtime.KeepAlive(copies)
	}
}

func TestTheLimitCountsWhatACopyHasBecome(t *testing.T) {
	store := copystore.NewMap(64<<20, (*Copy).Size)
	from, _ := store.Drop(t.Context(), "b1", 0)
	c := newCopy(example(6, 30))
	store.Replace(t.Context(), "b1", from, c)
	reserved := store.Bytes()
	c.answer([]string{"Ann", "Bea"}).Compressed()
	store.Get(t.Context(), "b1")
	compressed := 0
	for _, g := range c.grouped(nil) {
		compressed += g.length - len(*g.compressed.made.Load())
	}
	if got := reserved - store.Bytes(); got != int64(compressed) || got <= 0 {
		t.Errorf("counts %d bytes less than reserved, want %d", got, compressed)
	}
	if store.Drop(t.Context(), "b1", 0); store.Bytes() > 1_000 {
		t.Errorf("still counts %d bytes of a board that is gone", store.Bytes())
	}
}

// BenchmarkCopy is the processor time of a board of 6 cards with 12 tasks each:
// loaded, changed in one task, and answered whole or only by its tag.
func BenchmarkCopy(b *testing.B) {
	whole := example(6, 12)
	for c := range whole.Cards {
		for n := range whole.Cards[c].Tasks {
			whole.Cards[c].Tasks[n].Description = fmt.Sprint("A description of the work that task ", c*12+n, " stands for.")
		}
	}
	names, c := []string{"Ann", "Bea"}, newCopy(whole)
	done := "done"
	change := boardchange.Change{Type: boardchange.UpdateTask, BoardID: "b1", CardID: "c3", TaskID: "t3-5", Status: &done}
	b.Logf("%d bytes, compressed %d", len(c.answer(names).Text()), len(c.answer(names).Compressed()))
	b.Run("load", func(b *testing.B) {
		for b.Loop() {
			newCopy(whole)
		}
	})
	b.Run("change", func(b *testing.B) {
		for b.Loop() {
			cards, changed, _ := c.reduce(change)
			c.with(cards, changed)
		}
	})
	b.Run("first answer", func(b *testing.B) {
		for b.Loop() {
			newCopy(whole).answer(names).Compressed()
		}
	})
	b.Run("loaded and unchanged", func(b *testing.B) {
		for b.Loop() {
			newCopy(whole).answer(names)
		}
	})
	b.Run("answer", func(b *testing.B) {
		for b.Loop() {
			c.answer(names).Compressed()
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		for b.Loop() {
			c.answer(names)
		}
	})
}

// The texts of a board that was read are parts of DynamoDB's whole answer.
func TestACopyKeepsNoTextOfWhatWasRead(t *testing.T) {
	whole := example(1, 1)
	c := newCopy(whole)
	for name, texts := range map[string][2]string{
		"id": {whole.ID, c.Board.ID}, "owner": {whole.Owner, c.Board.Owner}, "name": {whole.Name, c.Board.Name}, "description": {whole.Description, c.Board.Description},
		"member": {whole.Members[0].ID, c.Board.Members[0].ID}, "address": {whole.Members[0].Email, c.Board.Members[0].Email}, "card": {whole.Cards[0].ID, c.Cards[0].ID},
	} {
		if texts[0] != texts[1] || unsafe.StringData(texts[0]) == unsafe.StringData(texts[1]) {
			t.Errorf("%s: %q is held as %q in the same memory", name, texts[0], texts[1])
		}
	}
}
