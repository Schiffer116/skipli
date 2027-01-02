package profile

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

var people = []auth.User{{ID: "u1", Email: "ann@example.com"}, {ID: "u2", Email: "bea@example.com"}}

// newRemembering makes a Store that remembers, on a table whose answers respond
// may replace.
func newRemembering(t *testing.T, respond func(table *awsfake.Table, op string, body map[string]any) (int, any)) (*Store, *awsfake.Server) {
	table := awsfake.NewTable()
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) { return respond(table, op, body) })
	return NewStore(fake.DynamoDB(), "Skipli").Remember(), fake
}

func answer(table *awsfake.Table, op string, body map[string]any) (int, any) {
	return table.Respond(op, body)
}

func name(t *testing.T, s *Store, user auth.User) string {
	t.Helper()
	names, err := s.Names(t.Context(), []auth.User{user})
	if err != nil {
		t.Fatal(err)
	}
	return names[user.ID]
}

func TestNamesAreReadOnce(t *testing.T) {
	s, fake := newRemembering(t, answer)
	if err := s.save(t.Context(), "u1", "Ann"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		names, err := s.Names(t.Context(), people)
		if err != nil || names["u1"] != "Ann" || names["u2"] != "bea" {
			t.Errorf("got %v, %v", names, err)
		}
	}
	if reads := len(fake.Calls("BatchGetItem")); reads != 1 {
		t.Errorf("read them %d times", reads)
	}
}

// The answer of a read from before a change may arrive after it.
func TestANameReadBeforeAChangeIsNotKept(t *testing.T) {
	var s *Store
	var during func()
	s, _ = newRemembering(t, func(table *awsfake.Table, op string, body map[string]any) (int, any) {
		status, before := table.Respond(op, body)
		if op == "BatchGetItem" && during != nil {
			change := during
			during = nil
			change()
		}
		return status, before
	})
	during = func() {
		if err := s.save(context.Background(), "u1", "Ann"); err != nil {
			t.Error(err)
		}
	}
	name(t, s, people[0]) // either name is right here
	if got := name(t, s, people[0]); got != "Ann" {
		t.Errorf("shows %q after the change", got)
	}
}

// A write whose answer is lost may have taken effect, or still do so.
func TestANameIsNotKeptWhileItsWriteIsInDoubt(t *testing.T) {
	for _, arrives := range []string{"at once", "later", "never"} {
		t.Run(arrives, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stored := "Ann"
				s := (&Store{}).Remember()
				read := func(context.Context, []auth.User, bool) (map[string]string, error) {
					return map[string]string{"u1": stored}, nil
				}
				shown := func() string {
					names, _ := s.memory.names(t.Context(), people[:1], read)
					return names["u1"]
				}
				shown()
				s.memory.change(t.Context(), "u1", func() error {
					if arrives == "at once" {
						stored = "Bea"
					}
					return context.DeadlineExceeded
				})
				if got := shown(); got != stored {
					t.Errorf("shows %q, the table has %q", got, stored)
				}
				time.Sleep(uncertainty - time.Second)
				if arrives == "later" {
					shown()
					stored = "Bea"
				}
				if got := shown(); got != stored {
					t.Errorf("later shows %q, the table has %q", got, stored)
				}
				time.Sleep(2 * time.Second)
				shown()
				stored = "nobody reads this"
				if got := shown(); got == stored {
					t.Error("does not keep the name again")
				}
			})
		})
	}
}

// Reads that overlap without a gap must not keep each other's finds out.
func TestANameAskedForWithoutAPauseIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := (&Store{}).Remember()
		var reads atomic.Int64
		read := func(context.Context, []auth.User, bool) (map[string]string, error) {
			reads.Add(1)
			time.Sleep(10 * time.Millisecond)
			return map[string]string{"u1": "Ann"}, nil
		}
		for range 1000 {
			go s.memory.names(t.Context(), people[:1], read)
			time.Sleep(time.Millisecond)
		}
		synctest.Wait()
		if reads := reads.Load(); reads > 11 {
			t.Errorf("read the name %d times", reads)
		}
	})
}

func TestAPanicDuringAChangeDropsTheName(t *testing.T) {
	s, _ := newRemembering(t, answer)
	s.save(t.Context(), "u1", "Ann")
	name(t, s, people[0])
	func() {
		defer func() { recover() }()
		s.memory.change(t.Context(), "u1", func() error { panic("fault") })
	}()
	if held, _ := s.memory.held.Get(t.Context(), "u1"); held.Present {
		t.Errorf("still holds %q", held.Value)
	}
}

func TestEachNewNameIsInTheNextRead(t *testing.T) {
	s, _ := newRemembering(t, answer)
	var all sync.WaitGroup
	done := make(chan struct{})
	var renaming sync.WaitGroup
	for _, user := range people {
		renaming.Go(func() {
			for n := range 100 {
				want := fmt.Sprint("name ", n)
				if err := s.save(context.Background(), user.ID, want); err != nil {
					t.Error(err)
				}
				if names, err := s.Names(context.Background(), people); err != nil || names[user.ID] != want {
					t.Errorf("shows %v, %v after %q was saved", names, err, want)
				}
			}
		})
	}
	for range 8 {
		all.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					s.Names(context.Background(), people)
				}
			}
		})
	}
	renaming.Wait()
	close(done)
	all.Wait()
}
