package board

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/clientid"
	"github.com/Schiffer116/skipli/api/internal/invitation"
	"github.com/Schiffer116/skipli/api/internal/profile"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

const memberIndexName = "Member"

type Handler struct {
	db             *dynamodb.Client
	table          string
	tokens         *auth.TokenVerifier
	users          *auth.Directory
	profiles       *profile.Store
	canReceiveMail func(context.Context, string) bool
	broadcaster    broadcast.Broadcaster
	boards         Boards
	lists          *lists
	invitations    *invitation.Mailer
}

// NewHandler builds the board routes. canReceiveMail vets invite addresses
// before a user is created for them; production passes auth.CanReceiveMail.
func NewHandler(db *dynamodb.Client, table string, tokens *auth.TokenVerifier, users *auth.Directory, profiles *profile.Store, canReceiveMail func(context.Context, string) bool, broadcaster broadcast.Broadcaster, decoder Decoder, invitations *invitation.Mailer) *Handler {
	return &Handler{db: db, table: table, tokens: tokens, users: users, profiles: profiles, canReceiveMail: canReceiveMail, broadcaster: broadcaster, boards: tableOnly{NewReader(db, table, decoder)}, invitations: invitations}
}

// KeepIn has the handler open and write boards through memory.
func (h *Handler) KeepIn(memory Boards) *Handler {
	h.boards = memory
	return h
}

func (h *Handler) RegisterRoutes(router *http.ServeMux) {
	router.HandleFunc("GET /boards", h.tokens.RequireAuth(h.list))
	router.HandleFunc("GET /boards/{id}", h.tokens.RequireAuth(h.get))
	router.HandleFunc("POST /boards", h.tokens.RequireAuth(h.create))
	router.HandleFunc("PUT /boards/order", h.tokens.RequireAuth(h.order))
	router.HandleFunc("PUT /boards/favorites/order", h.tokens.RequireAuth(h.orderFavorites))
	router.HandleFunc("PUT /boards/{id}", h.member(h.put))
	router.HandleFunc("PUT /boards/{id}/favorite", h.member(h.favorite))
	router.HandleFunc("POST /boards/{id}/invite", h.member(h.invite))
	router.HandleFunc("DELETE /boards/{id}", h.member(h.delete))
	router.HandleFunc("DELETE /boards/{id}/members/{memberId}", h.tokens.RequireAuth(h.removeMember))
}

func (h *Handler) member(next http.HandlerFunc) http.HandlerFunc {
	return RequireMember(h.db, h.table, h.tokens, "id", next)
}

// RequireMember is tokens.RequireAuth plus a check that the caller is a
// member of the board named by the {param} path value. Every route under a
// board goes through it, except opening the board, whose own Query finds the
// members: a non-member gets 403, and a board that doesn't exist gets 404.
func RequireMember(db *dynamodb.Client, table string, tokens *auth.TokenVerifier, param string, next http.HandlerFunc) http.HandlerFunc {
	return RequireAccess(func(ctx context.Context, boardID, userID string) (int, error) {
		return access.Check(ctx, db, table, boardID, userID)
	}, tokens, param, next)
}

// RequireAccess is RequireMember with another way to check, which answers as
// access.Check does.
func RequireAccess(check func(ctx context.Context, boardID, userID string) (int, error), tokens *auth.TokenVerifier, param string, next http.HandlerFunc) http.HandlerFunc {
	return tokens.RequireAuth(func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		boardID := req.PathValue(param)

		user, ok := auth.UserFromContext(ctx)
		if !ok {
			http.Error(w, "missing user in context", http.StatusInternalServerError)
			return
		}

		switch status, err := check(ctx, boardID, user.ID); {
		case err != nil:
			requestlog.Error(ctx, "failed to check membership", err)
			http.Error(w, "failed to check membership", http.StatusInternalServerError)
		case status == http.StatusOK:
			next(w, req)
		default:
			refuse(w, req, status)
		}
	})
}

// refuse answers someone who may not open the board: 404 when it doesn't
// exist, otherwise 403.
func refuse(w http.ResponseWriter, req *http.Request, status int) {
	if status == http.StatusNotFound {
		http.NotFound(w, req)
		return
	}
	http.Error(w, "not a member of this board", http.StatusForbidden)
}

type CreateRequest struct {
	// ID is optional: the app names boards it creates offline.
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (h *Handler) create(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	var r CreateRequest
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer req.Body.Close()

	id, err := clientid.Pick(r.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	board := &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{
				Put: &types.Put{
					TableName: aws.String(h.table),
					Item: map[string]types.AttributeValue{
						"PK":          &types.AttributeValueMemberS{Value: id},
						"SK":          &types.AttributeValueMemberS{Value: "META"},
						"Owner":       &types.AttributeValueMemberS{Value: user.ID},
						"ID":          &types.AttributeValueMemberS{Value: id},
						"Name":        &types.AttributeValueMemberS{Value: r.Name},
						"Description": &types.AttributeValueMemberS{Value: r.Description},
					},
					ConditionExpression: aws.String("attribute_not_exists(PK)"),
				},
			},
			{
				Put: &types.Put{
					TableName: aws.String(h.table),
					Item: map[string]types.AttributeValue{
						"PK":     &types.AttributeValueMemberS{Value: id},
						"SK":     &types.AttributeValueMemberS{Value: "MEMBER#" + user.ID},
						"Member": &types.AttributeValueMemberS{Value: user.ID},
						"Email":  &types.AttributeValueMemberS{Value: user.Email},
						"Order":  &types.AttributeValueMemberN{Value: strconv.FormatInt(time.Now().UnixMilli(), 10)},
					},
				},
			},
		},
	}
	// Someone who opens it meanwhile could find it without its owner.
	taken := false
	err = h.boards.Exclusive(ctx, id, func(ctx context.Context) error {
		ctx, cancel := Saving(ctx)
		defer cancel()
		_, err := h.db.TransactWriteItems(ctx, board)
		if taken = clientid.Taken(err); taken {
			return nil
		}
		return err
	})
	h.lists.changed(ctx, user.ID, indexDelay)
	if taken {
		http.Error(w, "an item with this id already exists", http.StatusConflict)
		return
	}
	if err != nil {
		requestlog.Error(ctx, "failed to create board", err)
		http.Error(w, err.Error(), failureStatus(err))
		return
	}
	requestlog.SetBoard(ctx, id)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(Board{ID: id, Owner: user.ID, Name: r.Name, Description: r.Description})
}

type Member struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

type Board struct {
	ID          string `json:"id"`
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Favorite    bool   `json:"favorite" dynamodbav:"-"`
	// Where the caller's favorites bar puts this board; 0 for a favorite
	// from before the bar had its own order.
	FavoriteOrder float64 `json:"favoriteOrder" dynamodbav:"-"`
	TaskCount     int     `json:"taskCount" dynamodbav:"-"`
	DoneCount     int     `json:"doneCount" dynamodbav:"-"`
}

type boardItem struct {
	Board
	PK         string
	SK         string
	Order      float64
	IsFavorite bool    `dynamodbav:"Favorite"`
	FavoriteAt float64 `dynamodbav:"FavoriteOrder"`
}

type ListResponse struct {
	Boards     []Board `json:"boards"`
	TeamBoards []Board `json:"teamBoards"`
}

func (h *Handler) list(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	if h.lists != nil {
		boards, orders, err := h.listFromMemory(ctx, user.ID)
		if err != nil {
			requestlog.Error(ctx, "failed to list boards", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		answerList(w, user.ID, boards, orders)
		return
	}

	ids, err := h.boardIDs(ctx, user.ID)
	if err != nil {
		requestlog.Error(ctx, "failed to find the boards of a user", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var keys []map[string]types.AttributeValue
	for _, id := range ids {
		keys = append(keys, access.Key(id, "META"), access.Key(id, "MEMBER#"+user.ID))
	}

	// The Member index is KEYS_ONLY, so it only gives back which boards this
	// member belongs to: fetch each board's META item for the full data, and
	// the caller's own MEMBER# item for their Order. BatchGetItem caps at 100
	// keys per call (so 50 boards, at two keys each) and can return
	// UnprocessedKeys under throttling; neither is handled here yet.
	var items []boardItem
	if len(keys) > 0 {
		batchOutput, err := h.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
			RequestItems: map[string]types.KeysAndAttributes{
				h.table: {Keys: keys},
			},
		})
		if err != nil {
			requestlog.Error(ctx, "failed to batch get boards", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if err := attributevalue.UnmarshalListOfMaps(batchOutput.Responses[h.table], &items); err != nil {
			requestlog.Error(ctx, "failed to unmarshal boards", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	memberBoards := []Board{}
	orders := map[string]float64{}
	favorites := map[string]bool{}
	favoriteOrders := map[string]float64{}
	for _, item := range items {
		if item.SK != "META" {
			orders[item.PK] = item.Order
			favorites[item.PK] = item.IsFavorite
			favoriteOrders[item.PK] = item.FavoriteAt
		}
	}
	for _, item := range items {
		// The index may still name a board that the caller has just left.
		if _, member := orders[item.PK]; member && item.SK == "META" {
			memberBoards = append(memberBoards, item.Board)
		}
	}
	for i := range memberBoards {
		memberBoards[i].Favorite = favorites[memberBoards[i].ID]
		memberBoards[i].FavoriteOrder = favoriteOrders[memberBoards[i].ID]
	}
	if err := h.countTasks(ctx, memberBoards); err != nil {
		requestlog.Error(ctx, "failed to count tasks", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	answerList(w, user.ID, memberBoards, orders)
}

// boardIDs asks the index which boards someone is a member of.
func (h *Handler) boardIDs(ctx context.Context, userID string) ([]string, error) {
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("Member").Equal(expression.Value(userID))).
		Build()
	if err != nil {
		return nil, err
	}
	pages := dynamodb.NewQueryPaginator(h.db, &dynamodb.QueryInput{
		TableName:                 aws.String(h.table),
		IndexName:                 aws.String(memberIndexName),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		KeyConditionExpression:    expr.KeyCondition(),
		ProjectionExpression:      aws.String("PK"),
	})
	var ids []string
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			if id, ok := item["PK"].(*types.AttributeValueMemberS); ok {
				ids = append(ids, id.Value)
			}
		}
	}
	return ids, nil
}

// answerList sends someone's boards by their order.
func answerList(w http.ResponseWriter, userID string, memberBoards []Board, orders map[string]float64) {
	// Memberships from before Order existed read as 0 and sort first; name
	// breaks ties so they at least come back in a stable order.
	sort.Slice(memberBoards, func(i, j int) bool {
		a, b := memberBoards[i], memberBoards[j]
		if orders[a.ID] != orders[b.ID] {
			return orders[a.ID] < orders[b.ID]
		}
		return a.Name < b.Name
	})

	// Split into non-overlapping sets: boards the caller owns, and boards
	// they're just a member of. Unlike the old API's two overlapping
	// Firestore queries, an owned board appears only in boards here.
	boards := []Board{}
	teamBoards := []Board{}
	for _, b := range memberBoards {
		if b.Owner == userID {
			boards = append(boards, b)
		} else {
			teamBoards = append(teamBoards, b)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(ListResponse{Boards: boards, TeamBoards: teamBoards})
}

type OrderRequest struct {
	BoardIDs []string `json:"boardIds"`
}

// order saves the caller's own ordering of their boards, as the full list of
// ids for one section of the workspace page (owned or team). Each id's
// position becomes the Order on the caller's MEMBER# item for that board, so
// every member keeps their own order. Rewriting the whole section rather
// than a single before/after midpoint (like cards) keeps it correct for
// memberships that predate Order, which would all tie at 0.
func (h *Handler) order(w http.ResponseWriter, req *http.Request) {
	h.saveOrder(w, req, "Order", 0)
}

// orderFavorites saves the order of the caller's favorites bar the same way,
// in its own FavoriteOrder so it doesn't disturb the order of the board
// list. Positions start at 1: 0 is what a favorite from before this order
// existed reads as, and those stay ahead of the ones placed since.
func (h *Handler) orderFavorites(w http.ResponseWriter, req *http.Request) {
	h.saveOrder(w, req, "FavoriteOrder", 1)
}

func (h *Handler) saveOrder(w http.ResponseWriter, req *http.Request, attribute string, first int) {
	ctx := req.Context()

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	var r OrderRequest
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer req.Body.Close()

	if len(r.BoardIDs) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// TransactWriteItems' cap; same unhandled-at-scale caveat as list.
	if len(r.BoardIDs) > 100 {
		http.Error(w, "too many boards", http.StatusBadRequest)
		return
	}

	// A transaction can't touch the same item twice.
	// This is questionable design.
	seen := map[string]bool{}
	for _, id := range r.BoardIDs {
		if seen[id] {
			http.Error(w, "duplicate board id", http.StatusBadRequest)
			return
		}
		seen[id] = true
	}

	transactItems := make([]types.TransactWriteItem, 0, len(r.BoardIDs))
	for i, id := range r.BoardIDs {
		// The condition matters: UpdateItem on a missing key would create
		// the item, i.e. quietly make the caller a member of any board id
		// they send.
		transactItems = append(transactItems, types.TransactWriteItem{
			Update: &types.Update{
				TableName: aws.String(h.table),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: id},
					"SK": &types.AttributeValueMemberS{Value: "MEMBER#" + user.ID},
				},
				UpdateExpression:    aws.String("SET #order = :order"),
				ConditionExpression: aws.String("attribute_exists(PK)"),
				ExpressionAttributeNames: map[string]string{
					"#order": attribute,
				},
				ExpressionAttributeValues: map[string]types.AttributeValue{
					":order": &types.AttributeValueMemberN{Value: strconv.Itoa(first + i)},
				},
			},
		})
	}

	_, err := h.db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})
	h.lists.written(ctx, user.ID, err)
	if err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			for _, reason := range canceled.CancellationReasons {
				if aws.ToString(reason.Code) == "ConditionalCheckFailed" {
					http.Error(w, "not a member of every board", http.StatusForbidden)
					return
				}
			}
		}
		requestlog.Error(ctx, "failed to reorder boards", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type FavoriteRequest struct {
	Favorite bool `json:"favorite"`
}

func (h *Handler) favorite(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	var r FavoriteRequest
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer req.Body.Close()

	// A board favorited now goes last in the bar: the millisecond clock is
	// past every position the bar has handed out.
	update := "SET #favorite = :favorite"
	values := map[string]types.AttributeValue{
		":favorite": &types.AttributeValueMemberBOOL{Value: r.Favorite},
	}
	if r.Favorite {
		update += ", #order = :order"
		values[":order"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(time.Now().UnixMilli(), 10)}
	} else {
		update = "SET #favorite = :favorite REMOVE #order"
	}

	_, err := h.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(h.table),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: req.PathValue("id")},
			"SK": &types.AttributeValueMemberS{Value: "MEMBER#" + user.ID},
		},
		UpdateExpression:    aws.String(update),
		ConditionExpression: aws.String("attribute_exists(PK)"),
		ExpressionAttributeNames: map[string]string{
			"#favorite": "Favorite",
			"#order":    "FavoriteOrder",
		},
		ExpressionAttributeValues: values,
	})
	h.lists.written(ctx, user.ID, err)
	var notMember *types.ConditionalCheckFailedException
	if errors.As(err, &notMember) {
		http.Error(w, "not a member of this board", http.StatusForbidden)
		return
	}
	if err != nil {
		requestlog.Error(ctx, "failed to set favorite", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type InviteRequest struct {
	Email string `json:"email"`
}

// InviteResponse says whether the person invited was mailed. They are a member
// either way.
type InviteResponse struct {
	EmailSent bool `json:"emailSent"`
}

// invite makes someone a member, then mails them unless they were one already.
func (h *Handler) invite(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	id := req.PathValue("id")
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	var r InviteRequest
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer req.Body.Close()

	inviteeEmail := auth.NormalizeEmail(r.Email)
	if inviteeEmail == "" {
		http.Error(w, "missing email", http.StatusBadRequest)
		return
	}
	if !h.canReceiveMail(ctx, inviteeEmail) {
		http.Error(w, "email address can't receive mail", http.StatusBadRequest)
		return
	}

	// Cognito is as far away, so this is done by the time it has answered.
	h.invitations.Connect(ctx)
	invitee, err := h.users.Ensure(ctx, inviteeEmail)
	if err != nil {
		requestlog.Error(ctx, "failed to look up invitee", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var added bool
	var status int
	err = h.boards.Exclusive(ctx, id, func(ctx context.Context) (err error) {
		ctx, cancel := Saving(ctx)
		defer cancel()
		added, status, err = h.addMember(ctx, id, user.ID, invitee)
		return err
	})
	if added || err != nil {
		h.lists.changed(ctx, invitee.ID, indexDelay)
	}
	if err != nil {
		requestlog.Error(ctx, "failed to invite member", err)
		http.Error(w, err.Error(), failureStatus(err))
		return
	}
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}

	sent := added && h.invitations.Send(ctx, user, id, invitee.Email)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(InviteResponse{EmailSent: sent})
}

func (h *Handler) delete(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	id := req.PathValue("id")

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	meta, err := h.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(h.table),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: id},
			"SK": &types.AttributeValueMemberS{Value: "META"},
		},
	})
	if err != nil {
		requestlog.Error(ctx, "failed to get board", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if meta.Item == nil {
		http.NotFound(w, req)
		return
	}
	var board Board
	if err := attributevalue.UnmarshalMap(meta.Item, &board); err != nil {
		requestlog.Error(ctx, "failed to unmarshal board", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if board.Owner != user.ID {
		http.Error(w, "only the owner can delete this board", http.StatusForbidden)
		return
	}

	// A large board takes longer than Saving allows. Whoever waits for it gives up
	// before that.
	ctx = context.WithoutCancel(ctx)
	if err := h.boards.Exclusive(ctx, id, func(ctx context.Context) error { return h.deleteItems(ctx, id, board.Owner) }); err != nil {
		requestlog.Error(ctx, "failed to delete board", err)
		http.Error(w, err.Error(), failureStatus(err))
		return
	}
	h.broadcaster.Broadcast(ctx, id, broadcast.Message{Type: broadcast.BoardDeleted, ID: req.Header.Get(broadcast.ChangeIDHeader)})

	w.WriteHeader(http.StatusNoContent)
}

// deleteItems deletes everything a board has. It isn't atomic, but one that
// fails partway can be repeated: the board item and its owner's membership go
// last, together, as without either the owner could neither find the board nor
// delete it again. The other memberships go first, so that nobody is shown, or
// changes, a board with parts missing.
func (h *Handler) deleteItems(ctx context.Context, boardID, ownerID string) error {
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("PK").Equal(expression.Value(boardID))).
		Build()
	if err != nil {
		return err
	}
	pages := dynamodb.NewQueryPaginator(h.db, &dynamodb.QueryInput{
		TableName:                 aws.String(h.table),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		KeyConditionExpression:    expr.KeyCondition(),
		// An item written a moment ago would otherwise be missed and stay in the
		// table without a board.
		ConsistentRead: aws.Bool(true),
	})

	ownerSK := "MEMBER#" + ownerID
	var members, deletes []types.WriteRequest
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		var keys []struct{ SK string }
		if err := attributevalue.UnmarshalListOfMaps(page.Items, &keys); err != nil {
			return err
		}
		for _, key := range keys {
			request := types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: access.Key(boardID, key.SK)}}
			switch {
			case key.SK == "META" || key.SK == ownerSK:
			case strings.HasPrefix(key.SK, "MEMBER#"):
				members = append(members, request)
			default:
				deletes = append(deletes, request)
			}
		}
	}

	for _, requests := range [][]types.WriteRequest{members, deletes} {
		for len(requests) > 0 {
			batch := requests[:min(25, len(requests))]
			requests = requests[len(batch):]

			out, err := h.db.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
				RequestItems: map[string][]types.WriteRequest{h.table: batch},
			})
			if err != nil {
				return err
			}
			requests = append(requests, out.UnprocessedItems[h.table]...)
		}
	}

	_, err = h.db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Delete: &types.Delete{TableName: aws.String(h.table), Key: access.Key(boardID, ownerSK)}},
			{Delete: &types.Delete{TableName: aws.String(h.table), Key: access.Key(boardID, "META")}},
		},
	})
	return err
}

// PutBoardRequest carries only the fields changed, so a rename and a
// teammate's new description both survive.
type PutBoardRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

func (h *Handler) put(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()

	id := req.PathValue("id")

	var r PutBoardRequest
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		requestlog.Info(ctx, "failed to decode request body", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer req.Body.Close()

	var update expression.UpdateBuilder
	for name, value := range map[string]*string{"Name": r.Name, "Description": r.Description} {
		if value != nil {
			update = update.Set(expression.Name(name), expression.Value(*value))
		}
	}
	if r.Name == nil && r.Description == nil {
		http.Error(w, "nothing to update", http.StatusBadRequest)
		return
	}
	expr, err := expression.NewBuilder().WithUpdate(update).Build()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ctx = context.WithoutCancel(ctx)
	missing := false
	err = h.boards.Exclusive(ctx, id, func(ctx context.Context) error {
		ctx, cancel := Saving(ctx)
		defer cancel()
		_, err := h.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(h.table),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: id},
				"SK": &types.AttributeValueMemberS{Value: "META"},
			},
			UpdateExpression:          expr.Update(),
			ExpressionAttributeNames:  expr.Names(),
			ExpressionAttributeValues: expr.Values(),
			ConditionExpression:       aws.String("attribute_exists(SK)"),
		})
		var failed *types.ConditionalCheckFailedException
		if missing = errors.As(err, &failed); missing {
			return nil
		}
		return err
	})
	if missing {
		http.Error(w, "board not found", http.StatusNotFound)
		return
	}
	if err != nil {
		requestlog.Error(ctx, "failed to update board", err)
		http.Error(w, err.Error(), failureStatus(err))
		return
	}
	h.broadcaster.Broadcast(ctx, id, broadcast.Message{
		Type:  broadcast.BoardUpdated,
		ID:    req.Header.Get(broadcast.ChangeIDHeader),
		Board: &broadcast.Detail{Name: r.Name, Description: r.Description},
	})

	w.WriteHeader(http.StatusNoContent)
}
