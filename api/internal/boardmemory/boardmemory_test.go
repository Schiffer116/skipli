package boardmemory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/copystore/copystoretest"
)

func text(s string) map[string]any { return map[string]any{"S": s} }

// put adds a board of u-member's with one card and the given tasks.
func put(table *awsfake.Table, id string, tasks int, description string) {
	table.Put(map[string]any{"PK": text(id), "SK": text("META"), "ID": text(id), "Owner": text("u-member"), "Name": text("Board"), "Description": text("")})
	table.Put(map[string]any{"PK": text(id), "SK": text("MEMBER#u-member"), "Member": text("u-member"), "Email": text("u-member@example.com")})
	card := "b0000000-0000-4000-8000-000000000001"
	table.Put(map[string]any{"PK": text(id), "SK": text("CARD#" + card), "ID": text(card), "Name": text("Card"), "Description": text(""), "Order": map[string]any{"N": "1000"}})
	for n := range tasks {
		task := fmt.Sprintf("c0000000-0000-4000-8000-%012d", n)
		table.Put(map[string]any{"PK": text(id), "SK": text("TASK#" + card + "#" + task), "ID": text(task), "CardID": text(card),
			"Name": text("A task"), "Description": text(description), "Status": text("pending"), "Order": map[string]any{"N": fmt.Sprint(n * 1000)}})
	}
}

// newMemory has hold called ahead of each call to the table.
func newMemory(t *testing.T, store copystore.Store[*Copy], hold func(op string)) (*Memory, *awsfake.Table, *awsfake.Server) {
	table := awsfake.NewTable()
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if hold != nil {
			hold(op)
		}
		return table.Respond(op, body)
	})
	db := fake.DynamoDB()
	return New(db, "Skipli", board.NewReader(db, "Skipli", board.DirectDecoder), store), table, fake
}

// opened is the board that someone is shown.
func opened(ctx context.Context, m *Memory, boardID, userID string) (board.Whole, int, error) {
	c, status, err := m.open(ctx, boardID, userID)
	if c == nil {
		return board.Whole{}, status, err
	}
	return c.whole(), status, err
}

func newMap() copystore.Store[*Copy] { return copystore.NewMap(64<<20, (*Copy).Size) }

func TestManyWhoOpenABoardAtOnceReadItOnce(t *testing.T) {
	for name, store := range map[string]copystore.Store[*Copy]{"kept": newMap(), "too large to keep": copystore.NewMap(2_000, (*Copy).Size)} {
		t.Run(name, func(t *testing.T) {
			arrived := make(chan struct{})
			m, table, fake := newMemory(t, store, func(string) { <-arrived })
			put(table, "b1", 10, "text")
			var opening sync.WaitGroup
			for range 100 {
				opening.Go(func() {
					if whole, status, err := opened(t.Context(), m, "b1", "u-member"); err != nil || status != http.StatusOK || len(whole.Cards) != 1 {
						t.Errorf("opening gives %d, %v", status, err)
					}
				})
			}
			for waiting := 0; waiting < 100; time.Sleep(time.Millisecond) {
				m.locks.mu.Lock()
				if turn := m.locks.byBoard["b1"]; turn != nil {
					waiting = turn.users
				}
				m.locks.mu.Unlock()
			}
			close(arrived)
			opening.Wait()
			if queries := len(fake.Calls("Query")); queries != 1 {
				t.Errorf("read the board %d times, want once", queries)
			}
			if len(m.locks.byBoard) != 0 {
				t.Errorf("%d locks are left", len(m.locks.byBoard))
			}
		})
	}
}

func TestAnOpenDoesNotWaitForAnEdit(t *testing.T) {
	var saving atomic.Bool
	release := make(chan struct{})
	m, table, _ := newMemory(t, newMap(), func(op string) {
		if op == "UpdateItem" {
			saving.Store(true)
			<-release
		}
	})
	put(table, "b1", 1, "text")
	opened(t.Context(), m, "b1", "u-member")
	name, edited := "Edited", make(chan error)
	go func() {
		edited <- m.Change(context.Background(), "u-member", boardchange.Change{Type: boardchange.UpdateCard, BoardID: "b1", CardID: "b0000000-0000-4000-8000-000000000001", Name: &name}, func() {})
	}()
	for !saving.Load() {
		time.Sleep(time.Millisecond)
	}
	whole, status, err := opened(t.Context(), m, "b1", "u-member")
	if err != nil || status != http.StatusOK || whole.Cards[0].Name != "Card" {
		t.Errorf("during an edit opening gives %d %v, %v; want the board from before", status, whole.Cards, err)
	}
	close(release)
	if err := <-edited; err != nil {
		t.Fatal(err)
	}
	if whole, _, _ := opened(t.Context(), m, "b1", "u-member"); whole.Cards[0].Name != name {
		t.Errorf("after the edit the card is %q", whole.Cards[0].Name)
	}
}

func TestNobodyWaitsLongForAWrite(t *testing.T) {
	m, table, _ := newMemory(t, newMap(), nil)
	put(table, "b1", 1, "text")
	m.waitLimit = 20 * time.Millisecond
	err := m.Exclusive(t.Context(), "b1", func(context.Context) error {
		if _, status, err := opened(t.Context(), m, "b1", "u-member"); err != nil || status != http.StatusOK {
			t.Errorf("opening gives %d, %v; want the board from the table", status, err)
		}
		if err := m.Change(t.Context(), "u-member", boardchange.Change{Type: boardchange.CleanUp, BoardID: "b1", TaskIDs: []string{}}, func() {}); boardchange.Status(err) != http.StatusServiceUnavailable {
			t.Errorf("an edit gives %v, want 503", err)
		}
		if err := m.Exclusive(t.Context(), "b1", func(context.Context) error { t.Error("wrote at the same time"); return nil }); err != board.ErrBusy {
			t.Errorf("another write gives %v, want ErrBusy", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Whoever connects or asks who is present needs no more than the membership.
func TestAccessReadsNoBoardThatIsNotKept(t *testing.T) {
	m, table, fake := newMemory(t, newMap(), nil)
	put(table, "b1", 400, strings.Repeat("text ", 200))
	check := func(state string) {
		t.Helper()
		before := len(fake.Calls("Query"))
		for user, want := range map[string]int{"u-member": http.StatusOK, "u-outsider": http.StatusForbidden} {
			if status, err := m.Access(t.Context(), "b1", user); err != nil || status != want {
				t.Errorf("%s: %s gets %d, %v; want %d", state, user, status, err, want)
			}
		}
		if n := len(fake.Calls("Query")) - before; n > 0 {
			t.Errorf("%s: read the board %d times", state, n)
		}
	}
	m.Exclusive(t.Context(), "b1", func(ctx context.Context) error {
		begun := time.Now()
		check("during a write that hangs")
		if waited := time.Since(begun); waited > 2*time.Second {
			t.Errorf("waited %v", waited)
		}
		return errors.New("lost")
	})
	check("after a write in doubt")
	if status, err := m.Access(t.Context(), "b2", "u-member"); err != nil || status != http.StatusNotFound {
		t.Errorf("no board: %d, %v", status, err)
	}
	for _, call := range fake.Calls("GetItem") {
		if call.Body["ConsistentRead"] != true {
			t.Errorf("read %v without consistency", call.Body["Key"])
		}
	}
}

// Everyone is told of the edits of a board in the order in which the table has them,
// and a slow telling keeps nobody from the board.
func TestEditsAreHandedOverInTheOrderOfSaving(t *testing.T) {
	m, table, fake := newMemory(t, newMap(), nil)
	put(table, "b1", 1, "text")
	held, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var told []string
	var editing sync.WaitGroup
	edit := func(n int, first bool) {
		name := fmt.Sprint("name ", n)
		editing.Go(func() {
			err := m.Change(t.Context(), "u-member", boardchange.Change{Type: boardchange.UpdateCard, BoardID: "b1", CardID: "b0000000-0000-4000-8000-000000000001", Name: &name}, func() {
				if first {
					close(held)
					<-release
				} else {
					time.Sleep(time.Duration(n%3) * time.Millisecond)
				}
				mu.Lock()
				defer mu.Unlock()
				told = append(told, name)
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	proceed := sync.OnceFunc(func() { close(release) })
	defer proceed()
	edit(0, true)
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the first edit is never handed over")
	}
	for n := 1; n < 40; n++ {
		edit(n, false)
	}
	for begun := time.Now(); len(fake.Calls("UpdateItem")) < 40; time.Sleep(time.Millisecond) {
		if time.Since(begun) > 10*time.Second {
			t.Fatal("a slow telling holds up the saving of others")
		}
	}
	if _, status, err := opened(t.Context(), m, "b1", "u-member"); err != nil || status != http.StatusOK {
		t.Error(status, err)
	}
	mu.Lock()
	if len(told) > 0 {
		t.Errorf("told of %v ahead of the first edit", told)
	}
	mu.Unlock()
	proceed()
	editing.Wait()
	var saved []string
	for _, call := range fake.Calls("UpdateItem") {
		for _, value := range call.Body["ExpressionAttributeValues"].(map[string]any) {
			if text, _ := value.(map[string]any)["S"].(string); strings.HasPrefix(text, "name ") {
				saved = append(saved, text)
			}
		}
	}
	if !slices.Equal(told, saved) {
		t.Errorf("told in the order %v, saved in %v", told, saved)
	}
	if len(m.locks.byBoard) != 0 {
		t.Errorf("%d locks are left", len(m.locks.byBoard))
	}
}

func TestLocksAreTakenInOrderAndForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l locks
		first := l.wait(t.Context(), "b1", time.Second)
		if l.try("b1") != nil {
			t.Error("took a lock that is taken")
		}
		if other := l.wait(t.Context(), "b2", 0); other == nil {
			t.Error("waited for another board")
		} else {
			other.unlock()
		}
		var order []int
		for i := range 3 {
			go func() {
				turn := l.wait(t.Context(), "b1", time.Minute)
				order = append(order, i)
				turn.unlock()
			}()
			synctest.Wait()
		}
		begun := time.Now()
		if l.wait(t.Context(), "b1", 5*time.Second) != nil || time.Since(begun) != 5*time.Second {
			t.Errorf("gave up after %v, want 5s", time.Since(begun))
		}
		gone, leave := context.WithCancel(t.Context())
		leave()
		if l.wait(gone, "b1", time.Minute) != nil {
			t.Error("waited for someone who is gone")
		}
		first.unlock()
		synctest.Wait()
		if !reflect.DeepEqual(order, []int{0, 1, 2}) {
			t.Errorf("taken in the order %v", order)
		}
		if len(l.byBoard) != 0 {
			t.Errorf("%d locks are left", len(l.byBoard))
		}
	})
}

// A panic ends a request, not the server, and leaves no old board behind.
func TestAPanicDuringAWriteDropsTheCopy(t *testing.T) {
	m, table, _ := newMemory(t, newMap(), nil)
	put(table, "b1", 1, "text")
	opened(t.Context(), m, "b1", "u-member")
	func() {
		defer func() { recover() }()
		m.Exclusive(t.Context(), "b1", func(context.Context) error { panic("fault") })
	}()
	if held, _ := m.store.Get(t.Context(), "b1"); held.Present || !held.Withheld {
		t.Errorf("holds %+v, want nothing for a while", held)
	}
	if turn := m.locks.try("b1"); turn == nil {
		t.Error("the board stays locked")
	}
}

func TestDoubtsAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := copystoretest.NewSerialized[*Copy]()
		m := New(nil, "Skipli", nil, store)
		store.SetFault(func(string) copystoretest.Fault { return copystoretest.Fault{Before: errors.New("no connection")} })
		for i := range maximumDoubts {
			m.doubts.add(fmt.Sprint(i), 0)
		}
		m.drop(t.Context(), "0", 10*time.Second)
		if !m.doubts.has("0") || m.doubts.has("another") {
			t.Error("want only the boards doubted that could not be dropped")
		}
		time.Sleep(4 * time.Second)
		store.SetFault(nil)
		m.settle(t.Context(), "0")
		if m.doubts.has("0") {
			t.Error("still doubted once dropped")
		}
		if held, _ := store.Get(t.Context(), "0"); !held.Withheld {
			t.Error("forgot that the board was to be kept out")
		}
		time.Sleep(6 * time.Second)
		if held, _ := store.Get(t.Context(), "0"); held.Withheld {
			t.Error("kept out for longer than asked")
		}

		m.doubts.add("one more", 0)
		m.doubts.add("one too many", 0)
		if m.doubts.byBoard != nil {
			t.Errorf("remembers %d boards", len(m.doubts.byBoard))
		}
		m.settle(t.Context(), "another")
		if !m.doubts.has("another") || !m.doubts.has("1") {
			t.Error("trusts the store although it can't be told what it holds")
		}
	})
}

func TestSettings(t *testing.T) {
	for _, c := range []struct {
		memory, limit string
		onLambda      bool
		want          Setting
		refused       bool
	}{
		{"", "", false, Setting{}, false},
		{"off", "", true, Setting{}, false},
		{"on", "", false, Setting{Limit: 350 << 20}, false},
		{"on", "20", false, Setting{Limit: 20 << 20}, false},
		{"check", "20", false, Setting{Limit: 20 << 20, Check: true}, false},
		{"on", "", true, Setting{}, true},
		{"check", "", true, Setting{}, true},
		{"yes", "", false, Setting{}, true},
		{"on", "0", false, Setting{}, true},
		{"on", "1 GB", false, Setting{}, true},
		{"off", "1 GB", false, Setting{}, true},
	} {
		got, err := ParseSetting(c.memory, c.limit, c.onLambda)
		if got != c.want || (err != nil) != c.refused {
			t.Errorf("%+v gives %+v, %v", c, got, err)
		}
	}
}

func TestDifferenceFindsWhateverIsShown(t *testing.T) {
	whole := func() board.Whole {
		return board.Whole{ID: "b", Owner: "o", Name: "secret", Description: "secret", Members: []board.Member{{ID: "u", Email: "secret"}},
			Cards: []board.Card{{ID: "c1", Tasks: []board.Task{{ID: "t1", CardID: "c1"}, {ID: "t2", CardID: "c1"}}}, {ID: "c2", Tasks: []board.Task{}}}}
	}
	for want, change := range map[string]func(*board.Whole){
		"":                                     func(b *board.Whole) { b.Cards[0].Order, b.Cards[0].Tasks[0].Order = 5, 5 }, // never shown
		"the board itself":                     func(b *board.Whole) { b.Description = "other" },
		"the members":                          func(b *board.Whole) { b.Members = nil },
		"the cards, by their order":            func(b *board.Whole) { b.Cards[0], b.Cards[1] = b.Cards[1], b.Cards[0] },
		"the cards, by which there are":        func(b *board.Whole) { b.Cards = b.Cards[:1] },
		"card c2":                              func(b *board.Whole) { b.Cards[1].Name = "other" },
		"the tasks of card c1, by their order": func(b *board.Whole) { t := b.Cards[0].Tasks; t[0], t[1] = t[1], t[0] },
		"the tasks of card c1, by which there are": func(b *board.Whole) { b.Cards[0].Tasks = b.Cards[0].Tasks[1:] },
		"task t2": func(b *board.Whole) { b.Cards[0].Tasks[1].Status = "done" },
	} {
		other := whole()
		change(&other)
		if got := difference(whole(), other); got != want {
			t.Errorf("found %q, want %q", got, want)
		}
	}
}

// panicking is a store whose next Replace panics, if armed.
type panicking struct {
	copystore.Store[*Copy]
	armed bool
}

func (p *panicking) Replace(ctx context.Context, key string, from copystore.Version, value *Copy) (bool, error) {
	if p.armed {
		p.armed = false
		panic("fault")
	}
	return p.Store.Replace(ctx, key, from, value)
}

func TestAPanicAfterASaveDropsTheCopy(t *testing.T) {
	store := &panicking{Store: newMap()}
	m, table, _ := newMemory(t, store, nil)
	put(table, "b1", 1, "text")
	opened(t.Context(), m, "b1", "u-member")
	store.armed = true
	name := "Edited"
	func() {
		defer func() { recover() }()
		m.Change(t.Context(), "u-member", boardchange.Change{Type: boardchange.UpdateCard, BoardID: "b1", CardID: "b0000000-0000-4000-8000-000000000001", Name: &name}, func() {})
	}()
	if store.armed {
		t.Fatal("did not get as far as the store")
	}
	if whole, _, err := opened(t.Context(), m, "b1", "u-member"); err != nil || whole.Cards[0].Name != name {
		t.Errorf("shows %+v, %v; want the edit that was saved", whole.Cards, err)
	}
}

// Otherwise each of them would read the board in turn, and a member's edit wait
// for them all.
func TestOutsidersReadABoardOnceForAll(t *testing.T) {
	for name, store := range map[string]copystore.Store[*Copy]{"kept": newMap(), "too large to keep": copystore.NewMap(2_000, (*Copy).Size)} {
		t.Run(name, func(t *testing.T) {
			arrived := make(chan struct{})
			m, table, fake := newMemory(t, store, func(string) { <-arrived })
			put(table, "b1", 10, "text")
			var opening sync.WaitGroup
			for range 50 {
				opening.Go(func() {
					if whole, status, err := opened(t.Context(), m, "b1", "u-outsider"); err != nil || status != http.StatusForbidden || whole.ID != "" {
						t.Errorf("an outsider gets %d, %+v, %v", status, whole, err)
					}
				})
			}
			for waiting := 0; waiting < 50; time.Sleep(time.Millisecond) {
				m.locks.mu.Lock()
				if turn := m.locks.byBoard["b1"]; turn != nil {
					waiting = turn.users
				}
				m.locks.mu.Unlock()
			}
			close(arrived)
			opening.Wait()
			if queries := len(fake.Calls("Query")); queries != 1 {
				t.Errorf("read the board %d times, want once", queries)
			}
		})
	}
}
