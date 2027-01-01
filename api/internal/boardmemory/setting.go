package boardmemory

import (
	"errors"
	"fmt"
	"strconv"
)

// Setting is how a server keeps boards in memory. The zero Setting keeps none.
type Setting struct {
	// Limit is how many bytes of boards to keep, or 0 for none.
	Limit int64
	// Check answers from the table all the same, and logs where the memory would
	// have answered otherwise.
	Check bool
}

// defaultLimit is in MiB. It leaves room for 10,000 WebSockets and the garbage of
// requests on a server with 2 GB.
const defaultLimit = 350

// ParseSetting reads the variables BOARD_MEMORY, "off" (default), "check" or "on",
// and BOARD_MEMORY_LIMIT in MiB. A Lambda never keeps any board: there are many at
// once, and each would miss what the others write.
func ParseSetting(memory, limit string, onLambda bool) (Setting, error) {
	size := defaultLimit
	if limit != "" {
		var err error
		if size, err = strconv.Atoi(limit); err != nil || size < 1 || size > 1<<20 {
			return Setting{}, fmt.Errorf("unknown board memory limit %q: want a number of MiB", limit)
		}
	}
	switch memory {
	case "", "off":
		return Setting{}, nil
	case "check", "on":
		if onLambda {
			return Setting{}, errors.New("boards can't be kept in memory on a Lambda")
		}
		return Setting{Limit: int64(size) << 20, Check: memory == "check"}, nil
	}
	return Setting{}, fmt.Errorf("unknown board memory %q: want \"off\", \"check\" or \"on\"", memory)
}
