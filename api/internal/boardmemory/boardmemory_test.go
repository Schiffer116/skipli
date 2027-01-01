package boardmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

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
					if whole, status, err := m.Open(t.Context(), "b1", "u-member"); err != nil || status != http.StatusOK || len(whole.Cards) != 1 {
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
	m.Open(t.Context(), "b1", "u-member")
	name, edited := "Edited", make(chan error)
	go func() {
		edited <- m.Change(context.Background(), "u-member", boardchange.Change{Type: boardchange.UpdateCard, BoardID: "b1", CardID: "b0000000-0000-4000-8000-000000000001", Name: &name})
	}()
	for !saving.Load() {
		time.Sleep(time.Millisecond)
	}
	whole, status, err := m.Open(t.Context(), "b1", "u-member")
	if err != nil || status != http.StatusOK || whole.Cards[0].Name != "Card" {
		t.Errorf("during an edit opening gives %d %v, %v; want the board from before", status, whole.Cards, err)
	}
	close(release)
	if err := <-edited; err != nil {
		t.Fatal(err)
	}
	if whole, _, _ := m.Open(t.Context(), "b1", "u-member"); whole.Cards[0].Name != name {
		t.Errorf("after the edit the card is %q", whole.Cards[0].Name)
	}
}

func TestNobodyWaitsLongForAWrite(t *testing.T) {
	m, table, _ := newMemory(t, newMap(), nil)
	put(table, "b1", 1, "text")
	m.waitLimit = 20 * time.Millisecond
	err := m.Exclusive(t.Context(), "b1", func(context.Context) error {
		if _, status, err := m.Open(t.Context(), "b1", "u-member"); err != nil || status != http.StatusOK {
			t.Errorf("opening gives %d, %v; want the board from the table", status, err)
		}
		if err := m.Change(t.Context(), "u-member", boardchange.Change{Type: boardchange.CleanUp, BoardID: "b1", TaskIDs: []string{}}); boardchange.Status(err) != http.StatusServiceUnavailable {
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
	m.Open(t.Context(), "b1", "u-member")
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

// A store outside the process would have to keep a copy as bytes.
func TestACopySurvivesBeingWrittenAsBytes(t *testing.T) {
	before := &Copy{Board: board.Whole{ID: "b1", Owner: "u", Name: "<b>", Members: []board.Member{{ID: "u", Email: "e"}},
		Cards: []board.Card{{ID: "c1", Tasks: []board.Task{}}, {ID: "c2", Tasks: []board.Task{{ID: "t", CardID: "c2", Name: "n", Description: "d", Status: "done"}}}}}}
	bytes, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	after := new(Copy)
	if err := json.Unmarshal(bytes, after); err != nil || !reflect.DeepEqual(before, after) {
		t.Errorf("read back as %+v, %v", after, err)
	}
}

func TestSizeIsNearTheMemoryTaken(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	for _, c := range []struct {
		boards      int64
		tasks       int
		description string
	}{{2_000, 2, ""}, {200, 75, strings.Repeat("words ", 20)}, {200, 75, strings.Repeat("words ", 300)}, {100, 1_000, "short"}} {
		table := awsfake.NewTable()
		put(table, "b1", c.tasks, c.description)
		server := httptest.NewServer(awsfake.Handler(table.Respond)) // remembers no calls
		defer server.Close()
		reader := board.NewReader(dynamodb.New(dynamodb.Options{Region: "us-east-1", BaseEndpoint: &server.URL, Credentials: aws.AnonymousCredentials{}}), "Skipli", board.DirectDecoder)
		var copies []*Copy
		read := func() {
			whole, _, err := reader.Read(t.Context(), "b1", "u-member", true)
			if err != nil {
				t.Fatal(err)
			}
			copies = append(copies, &Copy{Board: whole})
		}
		read() // opens the connections
		before := heap()
		for range c.boards {
			read()
		}
		taken, size := (heap()-before)/c.boards, copies[0].Size()
		t.Logf("%d tasks, descriptions of %d: takes %d bytes, estimated as %d", c.tasks, len(c.description), taken, size)
		if size < taken*3/4 || size > taken*3/2 {
			t.Errorf("%d tasks: takes %d bytes, estimated as %d", c.tasks, taken, size)
		}
		runtime.KeepAlive(copies)
	}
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
	m.Open(t.Context(), "b1", "u-member")
	store.armed = true
	name := "Edited"
	func() {
		defer func() { recover() }()
		m.Change(t.Context(), "u-member", boardchange.Change{Type: boardchange.UpdateCard, BoardID: "b1", CardID: "b0000000-0000-4000-8000-000000000001", Name: &name})
	}()
	if store.armed {
		t.Fatal("did not get as far as the store")
	}
	if whole, _, err := m.Open(t.Context(), "b1", "u-member"); err != nil || whole.Cards[0].Name != name {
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
					if whole, status, err := m.Open(t.Context(), "b1", "u-outsider"); err != nil || status != http.StatusForbidden || whole.ID != "" {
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
