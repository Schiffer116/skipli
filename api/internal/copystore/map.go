package copystore

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"time"
)

// Map is a Store in this process's memory. Its calls never fail or wait, apart
// from a lock that is held for a lookup. Above its limit it lets go of the keys
// that were unused the longest.
type Map[V any] struct {
	limit int64
	size  func(V) int64

	mu      sync.Mutex
	latest  Version
	bytes   int64
	byKey   map[string]*list.Element // of *slot[V]
	recency *list.List               // the most recently used first
}

type slot[V any] struct {
	key     string
	value   V
	present bool
	version Version
	bytes   int64
	// keepOut is when values may be kept again.
	keepOut time.Time
}

// slotBytes is about what a key costs besides its text and its value: the slot,
// its place in the list and its entry in the map.
const slotBytes = 250

// NewMap makes a Map for up to limit bytes, as counted by size. What a value may
// still add to itself after Replace has to be in its size from the start. Once it
// turns out to be less, the size may say so: each Get counts it again.
func NewMap[V any](limit int64, size func(V) int64) *Map[V] {
	return &Map[V]{limit: limit, size: size, byKey: map[string]*list.Element{}, recency: list.New()}
}

func (m *Map[V]) Get(_ context.Context, key string) (Held[V], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	element := m.byKey[key]
	if element == nil {
		return Held[V]{}, nil
	}
	s := element.Value.(*slot[V])
	if !s.present {
		if s.withheld() {
			return Held[V]{Withheld: true}, nil
		}
		return Held[V]{Version: s.version}, nil
	}
	m.recency.MoveToFront(element)
	m.weigh(s, m.size(s.value))
	return Held[V]{Value: s.value, Version: s.version, Present: true}, nil
}

func (m *Map[V]) Replace(_ context.Context, key string, from Version, value V) (bool, error) {
	bytes := m.size(value)
	m.mu.Lock()
	defer m.mu.Unlock()
	element := m.byKey[key]
	if element == nil {
		return false, nil // let go of meanwhile, and with it the version
	}
	s := element.Value.(*slot[V])
	if s.version != from || s.withheld() {
		return false, nil
	}
	m.clear(s)
	if s.bytes+bytes > m.limit {
		return false, nil
	}
	s.value, s.present = value, true
	m.weigh(s, bytes)
	m.recency.MoveToFront(element)
	m.evict()
	return true, nil
}

func (m *Map[V]) Drop(_ context.Context, key string, keepOut time.Duration) (Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	element := m.byKey[key]
	if element == nil {
		// A key taken from a request would keep all of the request in memory.
		key = strings.Clone(key)
		s := &slot[V]{key: key, bytes: slotBytes + int64(len(key))}
		m.bytes += s.bytes
		element = m.recency.PushFront(s)
		m.byKey[key] = element
	}
	s := element.Value.(*slot[V])
	m.clear(s)
	if until := time.Now().Add(keepOut); keepOut > 0 && until.After(s.keepOut) {
		s.keepOut = until
	}
	m.recency.MoveToFront(element)
	m.evict()
	return s.version, nil
}

// Bytes is how much is held, as counted for the limit.
func (m *Map[V]) Bytes() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bytes
}

func (s *slot[V]) withheld() bool { return time.Now().Before(s.keepOut) }

// clear removes the value of a slot and gives it a new version.
func (m *Map[V]) clear(s *slot[V]) {
	var none V
	m.latest++
	s.value, s.present, s.version = none, false, m.latest
	m.weigh(s, 0)
}

// weigh counts a slot with a value of so many bytes.
func (m *Map[V]) weigh(s *slot[V], value int64) {
	bytes := slotBytes + int64(len(s.key)) + value
	m.bytes += bytes - s.bytes
	s.bytes = bytes
}

// evict lets go of keys until the limit is kept. The one in front is in use, and
// one that is withheld has to be remembered until its time is over.
func (m *Map[V]) evict() {
	for element := m.recency.Back(); m.bytes > m.limit && element != nil && element != m.recency.Front(); {
		s, before := element.Value.(*slot[V]), element.Prev()
		if !s.withheld() {
			m.bytes -= s.bytes
			m.recency.Remove(element)
			delete(m.byKey, s.key)
		}
		element = before
	}
}
