// Package copystore keeps copies of what the table holds, each under a key and
// with a version, so that an older copy never takes the place of a newer one. It
// knows nothing of what it keeps: when to load, change or drop a copy, and who
// may see it, is decided by the packages that use a Store.
//
// Map, in this process's memory, is the only implementation. Another one, such as
// an external cache, has to pass copystoretest.Contract, and would still need:
//
//   - one writer of the table, or what replaces that rule: a Drop ahead of each
//     write and a limit to a copy's age, for a server that fails between writing
//     the table and the store;
//   - certainty that a confirmed Drop is never lost. A replica that takes over
//     without it would bring an old copy back, and could let a removed member in.
//     So a new primary has to start empty, or under a new term as below;
//   - memory that never evicts a key that is kept out, whatever its policy is:
//     forgetting it would admit a copy too early;
//   - keys that name the writer's term, so that a server that starts finds no
//     copy from before it;
//   - a way to pass live updates and removals of members between servers, as each
//     holds its own WebSockets;
//   - a round trip for each open, and its own price.
package copystore

import (
	"context"
	"time"
)

// Version names one state of a key. The store makes it, and never uses one twice
// for the same key. The zero Version is never one of them.
type Version uint64

// Held is what a store has of a key.
type Held[V any] struct {
	// Value must not be changed, as others may be reading it. Its exported fields
	// are its content: a store may keep those alone and give back an equal value,
	// not the same one.
	Value V
	// Version is what Replace has to start from. It is set if Present is. Without a
	// value a store may set it too, to what the last Drop gave back.
	Version Version
	Present bool
	// Withheld says that a Drop keeps every value out for now. So there is no use
	// in loading one to keep it.
	Withheld bool
}

// Store keeps values of one kind. Every call may be made at the same time as any
// other, may fail, and ends within a time the implementation sets. After an error
// a call may have taken effect or not.
type Store[V any] interface {
	// Get gives back what is held. Nothing held and an error both mean that the
	// table has to be read, never that a person is shown an error.
	Get(ctx context.Context, key string) (Held[V], error)
	// Replace keeps value if the key still has the version from, and says whether
	// it does. A store may also decline for reasons of its own, such as its size,
	// and then holds nothing for the key.
	Replace(ctx context.Context, key string, from Version, value V) (bool, error)
	// Drop removes what is held and gives back the one version that the next
	// Replace can start from: whoever loads a value calls it ahead of reading the
	// table, so that a change meanwhile makes their Replace fail. Until keepOut has
	// passed no value is kept. A later Drop never shortens that time.
	Drop(ctx context.Context, key string, keepOut time.Duration) (Version, error)
}
