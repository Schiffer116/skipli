package board

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// Whole is everything the app shows for an open board, in one read: the
// board, its members, and its cards in order, each with its tasks in order.
type Whole struct {
	ID          string   `json:"id"`
	Owner       string   `json:"owner"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Members     []Member `json:"members"`
	Cards       []Card   `json:"cards"`
	// Stray counts the tasks that are in no card, as a deletion that was cut short
	// can leave them. Only the list of boards counts them.
	Stray TaskCount `json:"-"`
}

// TaskCount is how many tasks there are, and how many of them are done.
type TaskCount struct{ All, Done int }

// Add counts a task with this status.
func (c *TaskCount) Add(status string) {
	c.All++
	if status == "done" {
		c.Done++
	}
}

type Card struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Tasks       []Task  `json:"tasks"`
	Order       float64 `json:"-"`
}

type Task struct {
	ID          string  `json:"id"`
	CardID      string  `json:"cardId"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	Order       float64 `json:"-"`
}

// Reader reads whole boards from the table.
type Reader struct {
	db      *dynamodb.Client
	table   string
	decoder Decoder
}

func NewReader(db *dynamodb.Client, table string, decoder Decoder) *Reader {
	return &Reader{db: db, table: table, decoder: decoder}
}

// Read reads a whole board but for its members' names, which are in their
// profiles. Its board item, members, cards and tasks all share the board's
// partition, so one Query (paged past 1 MB) finds them all, and shows whether
// userID is a member. Like access.Check, it answers 200 with the board for a
// member, 403 for anyone else, and 404 when the board doesn't exist. A
// consistent read sees every write already accepted, for twice the read units.
func (r *Reader) Read(ctx context.Context, boardID, userID string, consistent bool) (Whole, int, error) {
	return r.read(ctx, boardID, func(sk string) bool { return sk == "MEMBER#"+userID }, consistent)
}

// ReadForAll is Read for whoever asks: who may see the board is then for the
// caller to decide, by its members.
func (r *Reader) ReadForAll(ctx context.Context, boardID string, consistent bool) (Whole, int, error) {
	return r.read(ctx, boardID, func(string) bool { return true }, consistent)
}

// read gives back the board if one of its members' sort keys is admitted.
func (r *Reader) read(ctx context.Context, boardID string, admits func(sk string) bool, consistent bool) (whole Whole, status int, err error) {
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("PK").Equal(expression.Value(boardID))).
		Build()
	if err != nil {
		return Whole{}, 0, err
	}
	pages := dynamodb.NewQueryPaginator(r.db, &dynamodb.QueryInput{
		TableName:                 aws.String(r.table),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		KeyConditionExpression:    expr.KeyCondition(),
		ConsistentRead:            aws.Bool(consistent),
	})

	exists, member := false, false
	whole.Members = []Member{}
	cards := []Card{}
	var tasks []Task
	for pages.HasMorePages() {
		items, err := r.decoder.nextPage(ctx, pages)
		if err != nil {
			return Whole{}, 0, err
		}
		for _, item := range items {
			switch sk := item.SK; {
			case sk == "META":
				exists = true
				whole.ID, whole.Owner, whole.Name, whole.Description = item.ID, item.Owner, item.Name, item.Description
			case strings.HasPrefix(sk, "MEMBER#"):
				whole.Members = append(whole.Members, Member{ID: item.Member, Email: item.Email})
				member = member || admits(sk)
			case strings.HasPrefix(sk, "CARD#"):
				cards = append(cards, Card{ID: item.ID, Name: item.Name, Description: item.Description, Tasks: []Task{}, Order: item.Order})
			case strings.HasPrefix(sk, "TASK#"):
				tasks = append(tasks, Task{ID: item.ID, CardID: item.CardID, Name: item.Name, Description: item.Description, Status: item.Status, Order: item.Order})
			}
		}
		// Members come before the board item, in key order, so by now the
		// caller's would have been seen. The rest is only read for a member.
		if exists && !member {
			return Whole{}, http.StatusForbidden, nil
		}
	}
	if !exists {
		return Whole{}, http.StatusNotFound, nil
	}

	// Items come back in key order, so a stable sort keeps ties in a fixed
	// order too.
	slices.SortStableFunc(cards, func(a, b Card) int { return cmp.Compare(a.Order, b.Order) })
	slices.SortStableFunc(tasks, func(a, b Task) int { return cmp.Compare(a.Order, b.Order) })
	at := map[string]int{}
	for i, card := range cards {
		at[card.ID] = i
	}
	for _, task := range tasks {
		if i, ok := at[task.CardID]; ok {
			cards[i].Tasks = append(cards[i].Tasks, task)
		} else {
			whole.Stray.Add(task.Status)
		}
	}
	whole.Cards = cards
	return whole, http.StatusOK, nil
}

// Answer is a board as its members are shown it, with their names.
func (whole Whole) Answer(ctx context.Context, names Names) (Answer, int, error) {
	of, err := names(ctx, whole.Members)
	if err != nil {
		return Answer{}, 0, err
	}
	answer, err := encode(whole.Named(of))
	return answer, http.StatusOK, err
}

// Named is the board with these names of its members, in their order.
func (whole Whole) Named(names []string) Whole {
	whole.Members = slices.Clone(whole.Members)
	for i := range whole.Members {
		whole.Members[i].Name = names[i]
	}
	return whole
}

// names reads the names of members from their profiles.
func (h *Handler) names(ctx context.Context, members []Member) ([]string, error) {
	users := make([]auth.User, len(members))
	for i, m := range members {
		users[i] = auth.User{ID: m.ID, Email: m.Email}
	}
	byID, err := h.profiles.Names(ctx, users)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = byID[m.ID]
	}
	return names, nil
}

func (h *Handler) get(w http.ResponseWriter, req *http.Request) {
	user, ok := auth.UserFromContext(req.Context())
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}
	answer, status, err := h.boards.Open(req.Context(), req.PathValue("id"), user.ID, h.names)
	if err != nil {
		// The caller may not be a member, so the detail is only logged.
		requestlog.Error(req.Context(), "failed to read board", err)
		http.Error(w, "failed to read board", http.StatusInternalServerError)
		return
	}
	if status != http.StatusOK {
		refuse(w, req, status)
		return
	}

	answer.send(w, req)
}
