package copystore_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/copystore/copystoretest"
)

func size(v *copystoretest.Value) int64 { return int64(len(v.Text)) }

func TestMapKeepsTheContract(t *testing.T) {
	copystoretest.Contract(t, func() copystore.Store[*copystoretest.Value] { return copystore.NewMap(1<<20, size) })
}

func TestSerializedKeepsTheContract(t *testing.T) {
	copystoretest.Contract(t, func() copystore.Store[*copystoretest.Value] {
		return copystoretest.NewSerialized[*copystoretest.Value]()
	})
}

func TestSerializedFailsBeforeOrAfterTheEffect(t *testing.T) {
	s, failure := copystoretest.NewSerialized[*copystoretest.Value](), errors.New("no connection")
	version, _ := s.Drop(t.Context(), "key", 0)
	for _, c := range []struct {
		fault copystoretest.Fault
		held  bool
	}{{copystoretest.Fault{Before: failure}, false}, {copystoretest.Fault{After: failure}, true}} {
		s.SetFault(func(string) copystoretest.Fault { return c.fault })
		if kept, err := s.Replace(t.Context(), "key", version, &copystoretest.Value{}); kept || err != failure {
			t.Errorf("replacing gives %t, %v", kept, err)
		}
		s.SetFault(nil)
		if held, err := s.Get(t.Context(), "key"); held.Present != c.held || err != nil {
			t.Errorf("after %+v holds %+v, %v", c.fault, held, err)
		}
	}
}

// keep holds a value of the given length, and says whether the store took it.
func keep(t *testing.T, m *copystore.Map[*copystoretest.Value], key string, length int) bool {
	t.Helper()
	version, _ := m.Drop(t.Context(), key, 0)
	kept, _ := m.Replace(t.Context(), key, version, &copystoretest.Value{Text: strings.Repeat("x", length)})
	return kept
}

func has(m *copystore.Map[*copystoretest.Value], key string) bool {
	held, _ := m.Get(context.Background(), key)
	return held.Present
}

func TestMapLetsGoOfTheLongestUnused(t *testing.T) {
	m := copystore.NewMap(40_000, size)
	for _, key := range []string{"a", "b", "c"} {
		keep(t, m, key, 10_000)
	}
	has(m, "a") // uses it
	keep(t, m, "d", 10_000)
	for key, want := range map[string]bool{"a": true, "b": false, "c": true, "d": true} {
		if has(m, key) != want {
			t.Errorf("holds %s: %t, want %t", key, !want, want)
		}
	}
}

func TestMapStaysUnderItsLimit(t *testing.T) {
	const limit = 50_000
	m := copystore.NewMap(limit, size)
	for i := range 2_000 {
		keep(t, m, fmt.Sprint("board", i%300), i*37%9_000)
		m.Drop(t.Context(), fmt.Sprint("never loaded", i), 0)
		if m.Bytes() > limit {
			t.Fatalf("holds %d bytes after %d values", m.Bytes(), i)
		}
	}
	if m.Bytes() < limit/2 {
		t.Errorf("holds only %d bytes", m.Bytes())
	}
}

func TestMapDeclinesAValueAboveItsLimit(t *testing.T) {
	m := copystore.NewMap(20_000, size)
	keep(t, m, "small", 1_000)
	keep(t, m, "grows", 1_000)
	held, _ := m.Get(t.Context(), "grows")
	if kept, _ := m.Replace(t.Context(), "grows", held.Version, &copystoretest.Value{Text: strings.Repeat("x", 30_000)}); kept {
		t.Error("kept a value above its limit")
	}
	if has(m, "grows") {
		t.Error("still holds the value from before")
	}
	if !has(m, "small") {
		t.Error("let go of another for a value it did not take")
	}
}

func TestMapForgetsTheVersionOfAKeyItLetGo(t *testing.T) {
	m := copystore.NewMap(20_000, size)
	loading, _ := m.Drop(t.Context(), "a", 0)
	keep(t, m, "b", 19_000) // pushes a out
	m.Drop(t.Context(), "a", 0)
	if kept, _ := m.Replace(t.Context(), "a", loading, &copystoretest.Value{}); kept {
		t.Error("kept a copy loaded before the key was let go of")
	}
}

func TestMapRemembersWhatIsKeptOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := copystore.NewMap(20_000, size)
		m.Drop(t.Context(), "a", 10*time.Second)
		for i := range 100 {
			keep(t, m, fmt.Sprint(i), 5_000)
		}
		if keep(t, m, "a", 10) {
			t.Error("kept a value that is kept out")
		}
		time.Sleep(10 * time.Second)
		if !keep(t, m, "a", 10) {
			t.Error("still kept out")
		}
	})
}

func BenchmarkMapGet(b *testing.B) {
	m := copystore.NewMap(1<<30, size)
	keys := make([]string, 7_000)
	for i := range keys {
		keys[i] = fmt.Sprintf("a0000000-0000-4000-8000-%012d", i)
		version, _ := m.Drop(b.Context(), keys[i], 0)
		m.Replace(b.Context(), keys[i], version, &copystoretest.Value{})
	}
	var s copystore.Store[*copystoretest.Value] = m
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i = (i + 4_001) % len(keys)
		if held, err := s.Get(b.Context(), keys[i]); err != nil || !held.Present {
			b.Fatal(held, err)
		}
	}
}
