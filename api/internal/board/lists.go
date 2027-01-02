package board

import (
	"context"
	"errors"
	"net/http"
	"strings"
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

// Summaries gives back what the list of boards shows of a board, for a member, or
// the status that Boards.Open has for anyone else.
type Summaries interface {
	Summary(ctx context.Context, boardID, userID string) (Board, int, error)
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

// listFromMemory gives back the boards of someone and their order by board id.
func (h *Handler) listFromMemory(ctx context.Context, userID string) ([]Board, map[string]float64, error) {
	placed, err := h.placements(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	all := make([]Board, len(placed))
	statuses := make([]int, len(placed))
	err = atOnce(ctx, len(placed), func(ctx context.Context, i int) (err error) {
		all[i], statuses[i], err = h.lists.summaries.Summary(ctx, placed[i].boardID, userID)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	boards, orders := make([]Board, 0, len(placed)), make(map[string]float64, len(placed))
	for i, p := range placed {
		if statuses[i] != http.StatusOK {
			// Deleted, or the person was removed: the next list is read again.
			h.lists.changed(ctx, userID, 0)
			continue
		}
		all[i].Favorite, all[i].FavoriteOrder = p.favorite, p.favoriteOrder
		boards = append(boards, all[i])
		orders[all[i].ID] = p.order
	}
	return boards, orders, nil
}

// placements gives back what is held, or reads and keeps it.
func (h *Handler) placements(ctx context.Context, userID string) ([]placement, error) {
	held, _ := h.lists.held.Get(ctx, userID)
	if held.Present && time.Since(held.Value.read) < listAge {
		return held.Value.of, nil
	}
	// Ahead of the read, so that a change meanwhile keeps an old list out.
	from := held.Version
	if from == 0 {
		from, _ = h.lists.held.Drop(ctx, userID, 0)
	}
	read := time.Now()
	ids, err := h.boardIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	placed, err := h.readPlacements(ctx, ids, userID)
	if err != nil {
		return nil, err
	}
	h.lists.held.Replace(ctx, userID, from, placements{placed, read})
	return placed, nil
}

var errBatchIncomplete = errors.New("the table left out boards of a list")

// readPlacements reads someone's memberships. A board that they have just left is
// not among them, although the index may still name it.
func (h *Handler) readPlacements(ctx context.Context, ids []string, userID string) ([]placement, error) {
	placed := make([]placement, 0, len(ids))
	for len(ids) > 0 {
		batch := ids[:min(len(ids), maxKeys)]
		ids = ids[len(batch):]
		keys := make([]map[string]types.AttributeValue, len(batch))
		for i, id := range batch {
			keys[i] = access.Key(id, "MEMBER#"+userID)
		}
		for attempt := 1; len(keys) > 0; attempt++ {
			if attempt > maxBatchAttempts {
				return nil, errBatchIncomplete
			}
			if attempt > 1 {
				requestlog.Warn(ctx, "asking again for boards of a list", errBatchIncomplete)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(attempt-1) * 50 * time.Millisecond):
				}
			}
			output, err := h.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
				RequestItems: map[string]types.KeysAndAttributes{h.table: {Keys: keys, ConsistentRead: aws.Bool(true)}},
			})
			if err != nil {
				return nil, err
			}
			var items []boardItem
			if err := attributevalue.UnmarshalListOfMaps(output.Responses[h.table], &items); err != nil {
				return nil, err
			}
			for _, item := range items {
				placed = append(placed, placement{strings.Clone(item.PK), item.Order, item.IsFavorite, item.FavoriteAt})
			}
			keys = output.UnprocessedKeys[h.table].Keys
		}
	}
	return placed, nil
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
