// Package copystoretest holds what every copystore.Store has to do, as tests, and
// a store that keeps bytes, to show that nobody relies on sharing memory with a
// store.
package copystoretest

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Schiffer116/skipli/api/internal/copystore"
)

// Fault is what goes wrong with one call of a Serialized store.
type Fault struct {
	// Delay is how long the call takes.
	Delay time.Duration
	// Before fails the call ahead of its effect, and After once it has had it.
	Before, After error
}

// Serialized is a Store that keeps each value as JSON, as a store outside the
// process would have to, and that can be slow and fail.
type Serialized[V any] struct {
	mu     sync.Mutex
	latest copystore.Version
	byKey  map[string]*record
	fault  func(operation string) Fault
}

type record struct {
	text    []byte // nil if nothing is held
	version copystore.Version
	keepOut time.Time
}

func NewSerialized[V any]() *Serialized[V] {
	return &Serialized[V]{byKey: map[string]*record{}}
}

// SetFault has fault asked at each call, by the name of the method. Nil ends all
// faults.
func (s *Serialized[V]) SetFault(fault func(operation string) Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = fault
}

// call runs effect with the fault of the operation around it.
func (s *Serialized[V]) call(ctx context.Context, operation string, effect func() error) error {
	s.mu.Lock()
	ask := s.fault
	s.mu.Unlock()
	var fault Fault
	if ask != nil {
		fault = ask(operation)
	}
	if fault.Delay > 0 {
		select {
		case <-time.After(fault.Delay):
		case <-ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fault.Before != nil {
		return fault.Before
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := effect(); err != nil {
		return err
	}
	return fault.After
}

func (s *Serialized[V]) Get(ctx context.Context, key string) (held copystore.Held[V], err error) {
	err = s.call(ctx, "Get", func() error {
		r := s.byKey[key]
		if r == nil {
			return nil
		}
		if r.text == nil {
			held.Withheld = time.Now().Before(r.keepOut)
			return nil
		}
		held.Version, held.Present = r.version, true
		return json.Unmarshal(r.text, &held.Value)
	})
	if err != nil {
		return copystore.Held[V]{}, err
	}
	return held, nil
}

func (s *Serialized[V]) Replace(ctx context.Context, key string, from copystore.Version, value V) (kept bool, err error) {
	text, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	err = s.call(ctx, "Replace", func() error {
		r := s.byKey[key]
		if r == nil || r.version != from || time.Now().Before(r.keepOut) {
			return nil
		}
		s.latest++
		r.text, r.version, kept = text, s.latest, true
		return nil
	})
	return kept && err == nil, err
}

func (s *Serialized[V]) Drop(ctx context.Context, key string, keepOut time.Duration) (version copystore.Version, err error) {
	err = s.call(ctx, "Drop", func() error {
		r := s.byKey[key]
		if r == nil {
			r = &record{}
			s.byKey[key] = r
		}
		s.latest++
		r.text, r.version, version = nil, s.latest, s.latest
		if until := time.Now().Add(keepOut); keepOut > 0 && until.After(r.keepOut) {
			r.keepOut = until
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}
