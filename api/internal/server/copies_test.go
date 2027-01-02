package server

import (
	"errors"
	"os"
	"sync/atomic"

	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/copystore/copystoretest"
)

// testCopies is where the tests of this package keep boards, named by
// TEST_BOARD_COPIES: nowhere, unless it is set. `make test` runs them with each.
func testCopies() boardCopies {
	return copiesOf(os.Getenv("TEST_BOARD_COPIES"))
}

func copiesOf(kind string) boardCopies {
	if kind == "check" {
		return boardCopies{newCopies("map"), true}
	}
	return boardCopies{store: newCopies(kind)}
}

func newCopies(kind string) copystore.Store[*boardmemory.Copy] {
	switch kind {
	case "":
		return nil
	case "map":
		return copystore.NewMap(64<<20, (*boardmemory.Copy).Size)
	case "serialized":
		return copystoretest.NewSerialized[*boardmemory.Copy]()
	case "unreliable":
		// Every third call fails, half of those after it had its effect.
		store := copystoretest.NewSerialized[*boardmemory.Copy]()
		var calls atomic.Int64
		store.SetFault(func(string) copystoretest.Fault {
			switch calls.Add(1) % 6 {
			case 2:
				return copystoretest.Fault{Before: errors.New("no connection")}
			case 5:
				return copystoretest.Fault{After: errors.New("connection lost")}
			}
			return copystoretest.Fault{}
		})
		return store
	}
	panic("unknown TEST_BOARD_COPIES " + kind)
}
