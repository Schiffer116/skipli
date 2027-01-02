package profile

import (
	"context"
	"strings"
	"time"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/copystore"
)

const (
	// memoryLimit is room for some 100,000 names.
	memoryLimit = 32 << 20
	// uncertainty is how long a name is not kept after a write whose result is
	// unknown, as it may still reach the table.
	uncertainty = 10 * time.Second
)

// memory holds people's names as they are shown, for a server that is the only one
// to write to the table. They stay in this process even if an external cache should
// keep the boards: each open needs the name of every member.
type memory struct{ held *copystore.Map[string] }

// Remember keeps the names that are read from now on, until they are changed.
func (s *Store) Remember() *Store {
	s.memory = &memory{copystore.NewMap(memoryLimit, func(name string) int64 { return int64(len(name)) })}
	return s
}

// names gives back what is held, and reads and keeps the rest.
func (m *memory) names(ctx context.Context, users []auth.User, read func(context.Context, []auth.User, bool) (map[string]string, error)) (map[string]string, error) {
	names := make(map[string]string, len(users))
	var missing []auth.User
	var from []copystore.Version
	for _, u := range users {
		if held, _ := m.held.Get(ctx, u.ID); held.Present {
			names[u.ID] = held.Value
		} else {
			// Ahead of the read, so that a change meanwhile keeps an old name out.
			// Others may be reading the name already. Their version serves for this
			// read too: a new one would keep out what they find.
			version := held.Version
			if version == 0 {
				version, _ = m.held.Drop(ctx, u.ID, 0)
			}
			missing, from = append(missing, u), append(from, version)
		}
	}
	if missing == nil {
		return names, nil
	}
	found, err := read(ctx, missing, true)
	if err != nil {
		return nil, err
	}
	for i, u := range missing {
		names[u.ID] = found[u.ID]
		m.held.Replace(ctx, u.ID, from[i], strings.Clone(found[u.ID]))
	}
	return names, nil
}

// change runs a write of someone's name. Once it has ended, nobody is shown the
// name from before.
func (m *memory) change(ctx context.Context, userID string, write func() error) error {
	keepOut := uncertainty
	defer func() { m.held.Drop(ctx, userID, keepOut) }()
	err := write()
	if err == nil {
		keepOut = 0
	}
	return err
}
