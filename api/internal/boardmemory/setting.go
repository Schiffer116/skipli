package boardmemory

import (
	"errors"
	"fmt"
	"strconv"
)

// defaultLimit is in MiB. It leaves room for 10,000 WebSockets and the garbage of
// requests on a server with 2 GB.
const defaultLimit = 350

// ParseLimit reads the settings BOARD_MEMORY, "off" (default) or "on", and
// BOARD_MEMORY_LIMIT in MiB. It gives back how many bytes of boards to keep, or 0
// for none. A Lambda never keeps any: there are many at once, and each would miss
// what the others write.
func ParseLimit(memory, limit string, onLambda bool) (int64, error) {
	size := defaultLimit
	if limit != "" {
		var err error
		if size, err = strconv.Atoi(limit); err != nil || size < 1 || size > 1<<20 {
			return 0, fmt.Errorf("unknown board memory limit %q: want a number of MiB", limit)
		}
	}
	switch memory {
	case "", "off":
		return 0, nil
	case "on":
		if onLambda {
			return 0, errors.New("boards can't be kept in memory on a Lambda")
		}
		return int64(size) << 20, nil
	}
	return 0, fmt.Errorf("unknown board memory %q: want \"off\" or \"on\"", memory)
}
