package copystoretest

import (
	"context"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Schiffer116/skipli/api/internal/copystore"
)

// Value is what the contract keeps.
type Value struct {
	Text  string
	Parts []string
}

type store struct {
	t *testing.T
	copystore.Store[*Value]
}

func (s store) get() copystore.Held[*Value] {
	s.t.Helper()
	held, err := s.Get(context.Background(), "key")
	if err != nil {
		s.t.Fatal(err)
	}
	return held
}

func (s store) drop(keepOut time.Duration) copystore.Version {
	s.t.Helper()
	version, err := s.Drop(context.Background(), "key", keepOut)
	if err != nil {
		s.t.Fatal(err)
	}
	return version
}

func (s store) replace(from copystore.Version, text string, want bool) {
	s.t.Helper()
	kept, err := s.Replace(context.Background(), "key", from, &Value{Text: text, Parts: []string{text}})
	if err != nil {
		s.t.Fatal(err)
	}
	if kept != want {
		s.t.Errorf("replacing version %d by %q: kept %t, want %t", from, text, kept, want)
	}
}

func (s store) holds(text string) {
	s.t.Helper()
	held := s.get()
	if text == "" {
		if held.Present || held.Value != nil || held.Version != 0 {
			s.t.Errorf("holds %+v, want nothing", held)
		}
		return
	}
	if want := (&Value{Text: text, Parts: []string{text}}); !held.Present || held.Withheld || !reflect.DeepEqual(held.Value, want) {
		s.t.Errorf("holds %+v, want %+v", held, want)
	}
}

// Contract runs the tests that every Store has to pass. newStore makes an empty
// one with room for a few hundred small values. It runs where time is simulated
// (testing/synctest), so a store that needs the network can't be made there.
func Contract(t *testing.T, newStore func() copystore.Store[*Value]) {
	test := func(name string, run func(t *testing.T, s store)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { run(t, store{t, newStore()}) })
		})
	}

	test("a value is held once replaced", func(t *testing.T, s store) {
		s.holds("")
		s.replace(s.drop(0), "first", true)
		s.holds("first")
		s.replace(s.get().Version, "second", true)
		s.holds("second")
	})
	test("nothing is kept without a version", func(t *testing.T, s store) {
		s.replace(0, "first", false)
		s.drop(0)
		s.replace(0, "first", false)
		s.holds("")
	})
	test("keys are apart", func(t *testing.T, s store) {
		s.replace(s.drop(0), "first", true)
		if _, err := s.Drop(t.Context(), "other", time.Minute); err != nil {
			t.Fatal(err)
		}
		s.holds("first")
	})
	test("an older copy never takes the place of a newer one", func(t *testing.T, s store) {
		loading := s.drop(0)
		s.replace(s.drop(0), "new", true)
		s.replace(loading, "old", false)
		s.holds("new")

		read := s.get().Version
		s.replace(read, "newer", true)
		s.replace(read, "old", false)
		s.holds("newer")
	})
	test("a copy loaded ahead of a drop is not kept after it", func(t *testing.T, s store) {
		loading := s.drop(0)
		s.drop(0)
		s.replace(loading, "old", false)
		s.holds("")

		s.replace(s.drop(0), "first", true)
		read := s.get().Version
		s.drop(0)
		s.holds("")
		s.replace(read, "old", false)
		s.holds("")
	})
	test("a version serves once", func(t *testing.T, s store) {
		loading := s.drop(0)
		s.replace(loading, "first", true)
		s.replace(loading, "again", false)
		s.holds("first")
	})
	test("nothing is kept until the time is over", func(t *testing.T, s store) {
		s.replace(s.drop(0), "first", true)
		version := s.drop(10 * time.Second)
		s.holds("")
		if !s.get().Withheld {
			t.Error("does not say that values are kept out")
		}
		s.replace(version, "second", false)
		time.Sleep(6 * time.Second)
		version = s.drop(time.Second) // must not shorten it
		time.Sleep(3 * time.Second)
		s.replace(version, "second", false)
		version = s.drop(0)
		s.replace(version, "second", false)
		time.Sleep(time.Second)
		if s.get().Withheld {
			t.Error("still says that values are kept out")
		}
		s.replace(version, "second", true)
		s.holds("second")
	})
	test("a later drop prolongs the time", func(t *testing.T, s store) {
		s.drop(2 * time.Second)
		time.Sleep(time.Second)
		version := s.drop(10 * time.Second)
		time.Sleep(9 * time.Second)
		s.replace(version, "first", false)
		time.Sleep(time.Second)
		s.replace(version, "first", true)
	})
	test("of many who replace one version one succeeds", func(t *testing.T, s store) {
		for round := range 50 {
			version := s.drop(0)
			var mu sync.Mutex
			var winners []string
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Go(func() {
					text := strconv.Itoa(round) + "-" + strconv.Itoa(i)
					kept, err := s.Replace(context.Background(), "key", version, &Value{Text: text, Parts: []string{text}})
					if err != nil {
						t.Error(err)
					}
					if kept {
						mu.Lock()
						winners = append(winners, text)
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			if len(winners) != 1 {
				t.Fatalf("%d of 8 were kept, want 1", len(winners))
			}
			s.holds(winners[0])
		}
	})
	test("no replacement is lost among many", func(t *testing.T, s store) {
		// Each adds one to the number held. A
		// replacement that was lost or made twice would break the count.
		s.replace(s.drop(0), "0", true)
		var mu sync.Mutex
		added := 0
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 50 {
					held, err := s.Get(context.Background(), "key")
					if err != nil || !held.Present {
						t.Errorf("holds %+v, %v", held, err)
						return
					}
					count, _ := strconv.Atoi(held.Value.Text)
					text := strconv.Itoa(count + 1)
					kept, err := s.Replace(context.Background(), "key", held.Version, &Value{Text: text, Parts: []string{text}})
					if err != nil {
						t.Error(err)
					}
					if kept {
						mu.Lock()
						added++
						mu.Unlock()
					}
				}
			})
		}
		wg.Wait()
		s.holds(strconv.Itoa(added))
	})
}
