package board

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/requestlog"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	// listsLimit is room for the lists of some 30,000 people.
	listsLimit = 32 << 20
	// listUncertainty is how long a list is not kept after a write whose result is
	// unknown, as it may still reach the table.
	listUncertainty = 10 * time.Second
	// indexDelay is how long a list is not kept after its owner got another board:
	// the index shows that later than the table does, usually within a second. A
	// list read before that would lack the board for as long as it is kept.
	indexDelay = time.Minute
	// listAge is how long a list is kept, should the index ever take longer.
	listAge = 5 * time.Minute
	// maxKeys is how many items one BatchGetItem may ask for.
	maxKeys = 100
	// maxBatchAttempts bounds how often the keys that a BatchGetItem left out are
	// asked for again.
	maxBatchAttempts = 5
)

// Summaries gives back what the list of boards shows of a board in memory, for a
// member, or the status that Boards.Open has for anyone else. The status is 0 for a
// board that is not in memory.
type Summaries interface {
	Summary(ctx context.Context, boardID, userID string) (Board, int)
}

// placement is where someone's list has a board. What the board itself adds is in
// its own copy, and so is whether they are still a member.
type placement struct {
	boardID       string
	order         float64
	favorite      bool
	favoriteOrder float64
}

type placements struct {
	of   []placement
	read time.Time
}

// lists holds which boards people have and how they placed them, for a server that
// is the only one to write to the table.
type lists struct {
	held      *copystore.Map[placements]
	summaries Summaries
}

// RememberLists keeps the lists of boards that are read from now on.
func (h *Handler) RememberLists(summaries Summaries) *Handler {
	h.lists = &lists{held: copystore.NewMap(listsLimit, placements.size), summaries: summaries}
	return h
}

func (p placements) size() int64 {
	size := int64(24)
	for _, one := range p.of {
		size += 40 + int64(len(one.boardID))
	}
	return size
}

// changed makes sure that nobody is shown their list from before. Without lists in
// memory it does nothing.
func (l *lists) changed(ctx context.Context, userID string, keepOut time.Duration) {
	if l != nil {
		l.held.Drop(ctx, userID, keepOut)
	}
}

// written is changed after a write of someone's placements that ended with err.
func (l *lists) written(ctx context.Context, userID string, err error) {
	if err != nil {
		l.changed(ctx, userID, listUncertainty)
		return
	}
	l.changed(ctx, userID, 0)
}

// listFromMemory gives back the boards of someone and their order by board id. Boards
// that are not in memory are read, and their tasks counted, as without it: loading
// them whole costs more, and few are opened afterwards.
func (h *Handler) listFromMemory(ctx context.Context, userID string) ([]Board, map[string]float64, error) {
	held, _ := h.lists.held.Get(ctx, userID)
	known := held.Present && time.Since(held.Value.read) < listAge
	placed := held.Value.of
	from, read := held.Version, time.Now()
	if !known {
		// Ahead of the read, so that a change meanwhile keeps an old list out.
		if from == 0 {
			from, _ = h.lists.held.Drop(ctx, userID, 0)
		}
		ids, err := h.boardIDs(ctx, userID)
		if err != nil {
			return nil, nil, err
		}
		placed = make([]placement, len(ids))
		for i, id := range ids {
			placed[i].boardID = id
		}
	}

	all := make([]Board, len(placed))
	statuses := make([]int, len(placed)) // 0 for a board that is not in memory
	var keys []map[string]types.AttributeValue
	for i, p := range placed {
		all[i], statuses[i] = h.lists.summaries.Summary(ctx, p.boardID, userID)
		if statuses[i] == 0 {
			keys = append(keys, access.Key(p.boardID, "META"))
		}
		if statuses[i] == 0 || !known {
			keys = append(keys, access.Key(p.boardID, "MEMBER#"+userID))
		}
	}
	items, err := h.readItems(ctx, keys)
	if err != nil {
		return nil, nil, err
	}
	if !known {
		// The index may still name a board that the person has just left.
		kept := make([]placement, 0, len(placed))
		for _, p := range placed {
			if item, member := items[itemKey{p.boardID, false}]; member {
				kept = append(kept, placement{p.boardID, item.Order, item.IsFavorite, item.FavoriteAt})
			}
		}
		h.lists.held.Replace(ctx, userID, from, placements{kept, read})
	}

	boards, orders := make([]Board, 0, len(placed)), make(map[string]float64, len(placed))
	var uncounted []int
	for i, p := range placed {
		if statuses[i] == 0 || !known {
			item, member := items[itemKey{p.boardID, false}]
			if !member {
				statuses[i] = http.StatusForbidden
			}
			p = placement{p.boardID, item.Order, item.IsFavorite, item.FavoriteAt}
		}
		if statuses[i] == 0 {
			if meta, exists := items[itemKey{p.boardID, true}]; exists {
				all[i], statuses[i] = meta.Board, http.StatusOK
				uncounted = append(uncounted, len(boards))
			}
		}
		if statuses[i] != http.StatusOK {
			// Deleted, or the person was removed: the next list is read again.
			h.lists.changed(ctx, userID, 0)
			continue
		}
		all[i].Favorite, all[i].FavoriteOrder = p.favorite, p.favoriteOrder
		boards = append(boards, all[i])
		orders[p.boardID] = p.order
	}
	err = atOnce(ctx, len(uncounted), func(ctx context.Context, i int) error { return h.countBoardTasks(ctx, &boards[uncounted[i]]) })
	return boards, orders, err
}

var errBatchIncomplete = errors.New("the table left out items of a list")

// itemKey names an item that a list is made of: a board's own, or else the
// person's membership in it.
type itemKey struct {
	boardID string
	meta    bool
}

// readItems reads those of the keys that exist.
func (h *Handler) readItems(ctx context.Context, keys []map[string]types.AttributeValue) (map[itemKey]boardItem, error) {
	found := make(map[itemKey]boardItem, len(keys))
	for rest := keys; len(rest) > 0; {
		batch := rest[:min(len(rest), maxKeys)]
		rest = rest[len(batch):]
		for attempt := 1; len(batch) > 0; attempt++ {
			if attempt > maxBatchAttempts {
				return nil, errBatchIncomplete
			}
			if attempt > 1 {
				requestlog.Warn(ctx, "asking again for items of a list", errBatchIncomplete)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(attempt-1) * 50 * time.Millisecond):
				}
			}
			output, err := h.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
				RequestItems: map[string]types.KeysAndAttributes{h.table: {Keys: batch, ConsistentRead: aws.Bool(true)}},
			})
			if err != nil {
				return nil, err
			}
			var items []boardItem
			if err := attributevalue.UnmarshalListOfMaps(output.Responses[h.table], &items); err != nil {
				return nil, err
			}
			for _, item := range items {
				found[itemKey{item.PK, item.SK == "META"}] = item
			}
			batch = output.UnprocessedKeys[h.table].Keys
		}
	}
	return found, nil
}

// atOnce runs do for each of count, maxCountsAtOnce at the same time. The first
// failure stops the rest.
func atOnce(ctx context.Context, count int, do func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var wg sync.WaitGroup
	slots := make(chan struct{}, maxCountsAtOnce)
	for i := range count {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := do(ctx, i); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}
