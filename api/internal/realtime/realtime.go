// Package realtime is the API behind a board's WebSocket, which carries news
// out only: teammates' saved changes reach the app over it, and nothing is
// written through it. The HTTP handlers hand what they saved to Broadcast.
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"
	gwtypes "github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/profile"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// API Gateway closes a WebSocket after two hours whatever happens, so a
// connection's record never needs to outlive that.
const connectionLifetime = 2 * time.Hour

// $connect has answered, or its Lambda was stopped, well before this.
const connectTimeout = 5 * time.Second

// A broadcast that takes longer than this is abandoned: it's best-effort,
// and the save it follows is already done.
const broadcastTimeout = 5 * time.Second

// How many connections a broadcast posts to at once.
const fanOut = 16

// Gateway sends to API Gateway connections; tests stand in for it.
type Gateway interface {
	PostToConnection(context.Context, *apigatewaymanagementapi.PostToConnectionInput, ...func(*apigatewaymanagementapi.Options)) (*apigatewaymanagementapi.PostToConnectionOutput, error)
	DeleteConnection(context.Context, *apigatewaymanagementapi.DeleteConnectionInput, ...func(*apigatewaymanagementapi.Options)) (*apigatewaymanagementapi.DeleteConnectionOutput, error)
}

type Handler struct {
	db     *dynamodb.Client
	table  string
	tokens *auth.TokenVerifier
	// profiles name the people who connect.
	profiles *profile.Store
	// memory answers who is a member, or is nil where the table is asked.
	memory Memory
	// gateway reaches the connections of the API Gateway stage, or is nil
	// when the connections are the local relay's.
	gateway Gateway

	// The local relay's connections, by board.
	mu    sync.Mutex
	rooms map[string]*room
}

// NewHandler serves the connections of the API Gateway stage at endpoint (its
// https management URL), or, with no endpoint, the local relay's.
func NewHandler(cfg aws.Config, db *dynamodb.Client, table, endpoint string, tokens *auth.TokenVerifier) *Handler {
	var gateway Gateway
	if endpoint != "" {
		gateway = apigatewaymanagementapi.NewFromConfig(cfg, func(o *apigatewaymanagementapi.Options) {
			o.BaseEndpoint = aws.String(endpoint)
		})
	}
	return newHandler(db, table, tokens, gateway)
}

func newHandler(db *dynamodb.Client, table string, tokens *auth.TokenVerifier, gateway Gateway) *Handler {
	return &Handler{
		db:       db,
		table:    table,
		tokens:   tokens,
		profiles: profile.NewStore(db, table),
		gateway:  gateway,
		rooms:    map[string]*room{},
	}
}

// Memory is boards kept in front of the table: boardmemory.Memory.
type Memory interface {
	// Access answers whether someone may open a board, as access.Check does, but
	// misses no removal that has ended.
	Access(ctx context.Context, boardID, userID string) (int, error)
}

// KeepIn has the handler ask memory who is a member, and profiles how people are
// called. It is called before the first connection.
func (h *Handler) KeepIn(memory Memory, profiles *profile.Store) {
	h.memory, h.profiles = memory, profiles
}

// A board's connections are listed under one key, and each also has a
// record of its own that says which board it is on, since a disconnect
// names only the connection.
func boardKey(boardID string) string     { return "CONNS#" + boardID }
func connKey(connectionID string) string { return "CONN#" + connectionID }

// Handle serves the board WebSocket API Gateway: members connect, and the
// app pings to keep an idle connection open and to learn whether it still
// works. Nothing else is accepted.
func (h *Handler) Handle(ctx context.Context, req events.APIGatewayWebsocketProxyRequest) (events.APIGatewayProxyResponse, error) {
	ctx, record := requestlog.Begin(ctx, "")
	connection := slog.String("connection_id", req.RequestContext.ConnectionID)
	defer func() {
		if failure := recover(); failure != nil {
			requestlog.Panic(ctx, failure, connection)
			if req.RequestContext.RouteKey == "$connect" {
				record.Finish(ctx, "socket_refused", http.StatusInternalServerError, connection)
			}
			panic(http.ErrAbortHandler)
		}
	}()
	switch req.RequestContext.RouteKey {
	case "$connect":
		record.SetEdgeID(header(req.Headers, requestlog.EdgeIDHeader))
		code := h.connect(ctx, req)
		record.Finish(ctx, connectMessage(code), code, connection)
		return status(code), nil
	case "$disconnect":
		h.disconnect(ctx, req.RequestContext.ConnectionID)
		record.Finish(ctx, "socket_closed", http.StatusOK, connection,
			slog.Float64("open_s", time.Since(time.UnixMilli(req.RequestContext.ConnectedAt)).Round(time.Second).Seconds()),
			slog.Int64("close_code", req.RequestContext.DisconnectStatusCode))
	case "$default":
		if parse([]byte(req.Body)).Action == "ping" {
			h.answerPing(ctx, req.RequestContext.ConnectionID)
		}
	}
	return status(http.StatusOK), nil
}

func connectMessage(status int) string {
	if status == http.StatusOK {
		return "socket_connected"
	}
	return "socket_refused"
}

// request is what the app sends on a WebSocket. ID comes back in the answer.
type request struct{ Action, BoardID, ID string }

// parse gives an empty request for anything else.
func parse(data []byte) request {
	var message request
	if json.Unmarshal(data, &message) != nil {
		return request{}
	}
	return message
}

var pong = []byte(`{"type":"` + broadcast.Pong + `"}`)

// answerPing posts the answer as broadcasts are, as what this Lambda returns for
// a message does not reach the app.
func (h *Handler) answerPing(ctx context.Context, connectionID string) {
	if h.gateway == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, broadcastTimeout)
	defer cancel()
	if _, err := h.gateway.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
		ConnectionId: aws.String(connectionID),
		Data:         pong,
	}); err != nil {
		requestlog.Warn(ctx, "failed to answer a ping", err, slog.String("connection_id", connectionID))
	}
}

func status(code int) events.APIGatewayProxyResponse {
	return events.APIGatewayProxyResponse{StatusCode: code}
}

func header(headers map[string]string, wanted string) string {
	for name, value := range headers {
		if strings.EqualFold(name, wanted) {
			return value
		}
	}
	return ""
}

// ownerParameter is auth.SessionOwnerHeader in the socket's address, as a browser
// can't add headers to it.
const ownerParameter = "owner"

// connect lets a board's members open its socket, and records the
// connection under the board so what's saved there reaches it.
func (h *Handler) connect(ctx context.Context, req events.APIGatewayWebsocketProxyRequest) int {
	user, err := h.tokens.VerifyCookies(header(req.Headers, "Cookie"))
	if err != nil {
		return http.StatusUnauthorized
	}
	requestlog.SetUser(ctx, user.ID)

	if !user.Is(req.QueryStringParameters[ownerParameter]) {
		return http.StatusPreconditionFailed
	}

	boardID := req.QueryStringParameters["boardId"]
	requestlog.SetBoard(ctx, boardID)
	person, allowed, err := h.admit(ctx, boardID, user)
	if err != nil {
		requestlog.Error(ctx, "failed to check membership", err)
		return http.StatusInternalServerError
	}
	if allowed != http.StatusOK {
		return allowed
	}

	id := req.RequestContext.ConnectionID
	expires := &types.AttributeValueMemberN{Value: strconv.FormatInt(time.Now().Add(connectionLifetime).Unix(), 10)}
	record := access.Key(boardKey(boardID), id)
	record["ExpiresAt"] = expires
	record["UserID"] = &types.AttributeValueMemberS{Value: person.ID}
	record["UserName"] = &types.AttributeValueMemberS{Value: person.Name}
	record["Email"] = &types.AttributeValueMemberS{Value: person.Email}
	pointer := access.Key(connKey(id), "BOARD")
	pointer["Board"] = &types.AttributeValueMemberS{Value: boardID}
	pointer["ExpiresAt"] = expires
	for _, item := range []map[string]types.AttributeValue{record, pointer} {
		if _, err := h.db.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(h.table), Item: item}); err != nil {
			requestlog.Error(ctx, "failed to store connection", err)
			return http.StatusInternalServerError
		}
	}
	// Someone removed since admit read the membership: Disconnect either found
	// the record just stored, or had already run, and then this finds them gone.
	member, err := h.isMember(ctx, boardID, user.ID)
	if err != nil || !member {
		h.forget(ctx, boardID, id)
		h.forgetBoardOf(ctx, id)
		if err != nil {
			requestlog.Error(ctx, "failed to check membership again", err)
			return http.StatusInternalServerError
		}
		return http.StatusForbidden
	}
	// A connection can't be posted to until $connect has answered, so the
	// newcomer reads who is here with Present instead.
	h.sendPresence(ctx, boardID, id)
	return http.StatusOK
}

// admit answers whether a user may open the board's socket, as access.Check does,
// and how they show to the others on it. For a member, one call reads both.
func (h *Handler) admit(ctx context.Context, boardID string, user auth.User) (broadcast.Person, int, error) {
	if h.memory != nil {
		allowed, err := h.memory.Access(ctx, boardID, user.ID)
		if err != nil || allowed != http.StatusOK {
			return broadcast.Person{}, allowed, err
		}
		return h.person(ctx, user), allowed, nil
	}
	out, err := h.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
		RequestItems: map[string]types.KeysAndAttributes{h.table: {Keys: []map[string]types.AttributeValue{
			access.Key(boardID, "MEMBER#"+user.ID), profile.Key(user.ID),
		}}},
	})
	member := false
	person := broadcast.Person{ID: user.ID, Name: profile.DefaultName(user.Email), Email: user.Email}
	if err == nil && len(out.UnprocessedKeys) == 0 {
		for _, item := range out.Responses[h.table] {
			sk, _ := item["SK"].(*types.AttributeValueMemberS)
			name, _ := item["Name"].(*types.AttributeValueMemberS)
			if sk != nil && sk.Value == "MEMBER#"+user.ID {
				member = true
			} else if name != nil && name.Value != "" {
				person.Name = name.Value
			}
		}
	}
	if member {
		return person, http.StatusOK, nil
	}

	// Not a member, or not everything was read. One by one, a name that can't be
	// read keeps nobody out.
	allowed, err := access.Check(ctx, h.db, h.table, boardID, user.ID)
	if err != nil || allowed != http.StatusOK {
		return broadcast.Person{}, allowed, err
	}
	return h.person(ctx, user), allowed, nil
}

// isMember says whether someone is a member of the board at this moment.
func (h *Handler) isMember(ctx context.Context, boardID, userID string) (bool, error) {
	if h.memory != nil {
		allowed, err := h.memory.Access(ctx, boardID, userID)
		return allowed == http.StatusOK, err
	}
	return access.IsMember(ctx, h.db, h.table, boardID, userID)
}

// person is how a signed-in user shows to the others on a board.
func (h *Handler) person(ctx context.Context, user auth.User) broadcast.Person {
	name := profile.DefaultName(user.Email)
	if names, err := h.profiles.Names(ctx, []auth.User{user}); err != nil {
		requestlog.Warn(ctx, "failed to read profile", err)
	} else {
		name = names[user.ID]
	}
	return broadcast.Person{ID: user.ID, Name: name, Email: user.Email}
}

// sendPresence tells the board's connections, but for one, who is there now.
func (h *Handler) sendPresence(ctx context.Context, boardID, except string) {
	if h.gateway == nil {
		h.sendPresenceLocal(ctx, boardID)
		return
	}
	h.send(ctx, boardID, broadcast.Message{Type: broadcast.PresenceChanged, People: h.Present(ctx, boardID)}, except)
}

// disconnect forgets a closed connection. A record left behind (this call
// is best-effort too) is dropped when a broadcast finds it gone, or expires.
func (h *Handler) disconnect(ctx context.Context, connectionID string) {
	out, err := h.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(h.table),
		Key:       access.Key(connKey(connectionID), "BOARD"),
	})
	if err != nil {
		requestlog.Warn(ctx, "failed to find connection", err)
		return
	}
	board, _ := out.Item["Board"].(*types.AttributeValueMemberS)
	if board == nil {
		return
	}
	requestlog.SetBoard(ctx, board.Value)
	h.forget(ctx, board.Value, connectionID)
	h.forgetBoardOf(ctx, connectionID)
	h.sendPresence(ctx, board.Value, connectionID)
}

// forget deletes a connection's record under its board, so that nothing sent to
// the board reaches it any more.
func (h *Handler) forget(ctx context.Context, boardID, connectionID string) error {
	_, err := h.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(h.table), Key: access.Key(boardKey(boardID), connectionID)})
	if err != nil {
		requestlog.Warn(ctx, "failed to forget connection", err)
	}
	return err
}

// forgetBoardOf deletes the record of which board a connection is on.
func (h *Handler) forgetBoardOf(ctx context.Context, connectionID string) {
	h.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(h.table), Key: access.Key(connKey(connectionID), "BOARD")})
}

// Disconnect ends the connections of someone whose membership has been deleted.
// The others hear of it once API Gateway reports each as closed (disconnect).
func (h *Handler) Disconnect(ctx context.Context, boardID, userID string) error {
	ctx, cancel := context.WithTimeout(ctx, broadcastTimeout)
	defer cancel()

	message := broadcast.Message{Type: broadcast.MemberRemoved, Member: userID}
	if h.gateway == nil {
		message.BoardID = boardID
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	h.disconnectLocal(ctx, boardID, userID, data)
	if h.gateway == nil {
		return nil
	}

	// Read consistently, to miss none that connect has just stored.
	conns, err := h.listConnections(ctx, boardID, true)
	if err != nil {
		return err
	}
	failures := make([]error, len(conns))
	var closing sync.WaitGroup
	for i, conn := range conns {
		if conn.UserID != userID {
			continue
		}
		closing.Go(func() {
			// Closed first, as that works while the table refuses writes too. A
			// connection that couldn't be closed stays listed, for the next attempt.
			closed, err := h.closeGateway(ctx, conn.ID, data)
			if err != nil {
				failures[i] = err
				return
			}
			// One that is closed is also forgotten by disconnect. One that was only
			// "gone" may still open.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), forgetLimit)
			defer cancel()
			if err := h.forget(ctx, boardID, conn.ID); err != nil && !closed {
				failures[i] = err
			}
		})
	}
	closing.Wait()
	return errors.Join(failures...)
}

// "Gone" is API Gateway's answer for a connection that has closed, but also for
// one whose $connect it has not finished: connect stores the record before it
// answers, so Disconnect can find a connection that isn't open yet. Taken as
// closed, that one would open a moment later and stay, showing its person an old
// board. Nothing tells the two apart, so closing is tried every closingPause for
// openingLimit, in which $connect normally finishes.
const (
	openingLimit = time.Second
	closingPause = 100 * time.Millisecond
	// forgetLimit is the time to forget a connection, also once the rest is used up.
	forgetLimit = 200 * time.Millisecond
)

// closeGateway sends a connection its last message and closes it, as soon as it
// is open. API Gateway may close it before the message is out: the app then
// learns of the removal as it tries to reconnect. closed is false, without an
// error, for one that stayed "gone".
func (h *Handler) closeGateway(ctx context.Context, connectionID string, data []byte) (closed bool, err error) {
	id := aws.String(connectionID)
	giveUp := time.Now().Add(openingLimit)
	for {
		_, sent := h.gateway.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{ConnectionId: id, Data: data})
		_, err := h.gateway.DeleteConnection(ctx, &apigatewaymanagementapi.DeleteConnectionInput{ConnectionId: id})
		if err != nil && time.Now().Add(closingPause).Before(giveUp) {
			select {
			case <-time.After(closingPause):
				continue
			case <-ctx.Done():
			}
		}
		var gone *gwtypes.GoneException
		if sent != nil && !errors.As(sent, &gone) {
			requestlog.Warn(ctx, "failed to tell a connection of the removal", sent, slog.String("connection_id", connectionID))
		}
		if err != nil && !errors.As(err, &gone) {
			requestlog.Warn(ctx, "failed to close a connection", err, slog.String("connection_id", connectionID))
		}
		if errors.As(err, &gone) {
			return false, nil
		}
		return err == nil, err
	}
}

// Broadcast pushes a message to every connection open on the board,
// forgetting the ones API Gateway says are gone, unless they may still be opening.
// Connections that can't be reached are skipped: the app refetches the board
// whenever it reconnects.
func (h *Handler) Broadcast(ctx context.Context, boardID string, message broadcast.Message) {
	h.send(ctx, boardID, message, "")
}

// send is Broadcast that skips one connection, which may not be open yet or
// is closing.
func (h *Handler) send(ctx context.Context, boardID string, message broadcast.Message, except string) {
	ctx, cancel := context.WithTimeout(ctx, broadcastTimeout)
	defer cancel()

	if h.gateway == nil {
		message.BoardID = boardID
	}
	data, err := json.Marshal(message)
	if err != nil {
		requestlog.Warn(ctx, "failed to encode message", err)
		return
	}

	started := time.Now()
	var reached deliveries
	h.broadcastLocal(boardID, data, &reached)
	if h.gateway != nil {
		h.broadcastGateway(ctx, boardID, data, except, &reached)
	}
	reached.log(ctx, boardID, message.Type, time.Since(started))
}

// deliveries counts what became of a broadcast.
type deliveries struct{ delivered, gone, failed atomic.Int64 }

// log tells how many connections a broadcast reached. Who is present changes with
// every connection, so that is only logged when somebody missed it.
func (d *deliveries) log(ctx context.Context, boardID, kind string, took time.Duration) {
	level := slog.LevelInfo
	switch {
	case d.failed.Load() > 0:
		level = slog.LevelWarn
	case kind == broadcast.PresenceChanged:
		level = slog.LevelDebug
	}
	if !slog.Default().Enabled(ctx, level) {
		return
	}
	requestlog.SetBoard(ctx, boardID)
	delivered, gone, failed := d.delivered.Load(), d.gone.Load(), d.failed.Load()
	slog.LogAttrs(ctx, level, "broadcast", slog.String("type", kind),
		slog.Int64("connections", delivered+gone+failed), slog.Int64("delivered", delivered),
		slog.Int64("gone", gone), slog.Int64("failed", failed), slog.Float64("ms", requestlog.Milliseconds(took)))
}

// Present lists the people with the board open, each once.
func (h *Handler) Present(ctx context.Context, boardID string) []broadcast.Person {
	people := []broadcast.Person{}
	if r := h.room(boardID); r != nil {
		r.mu.Lock()
		people = r.people()
		r.mu.Unlock()
	}
	if h.gateway != nil {
		for _, conn := range h.connections(ctx, boardID) {
			if conn.UserID != "" {
				people = append(people, broadcast.Person{ID: conn.UserID, Name: conn.UserName, Email: conn.Email})
			}
		}
	}
	return inOrder(people)
}

// inOrder sorts people by name, and keeps one of each.
func inOrder(people []broadcast.Person) []broadcast.Person {
	slices.SortStableFunc(people, func(a, b broadcast.Person) int { return strings.Compare(a.ID, b.ID) })
	people = slices.CompactFunc(people, func(a, b broadcast.Person) bool { return a.ID == b.ID })
	slices.SortStableFunc(people, func(a, b broadcast.Person) int {
		return strings.Compare(strings.ToLower(a.Name)+"\x00"+a.ID, strings.ToLower(b.Name)+"\x00"+b.ID)
	})
	return people
}

// connection is a board's connection as the table holds it.
type connection struct {
	ID       string `dynamodbav:"SK"`
	UserID   string
	UserName string
	Email    string
	// ExpiresAt is connectionLifetime after it connected, in Unix seconds.
	ExpiresAt int64
}

// mayBeOpening says whether $connect may not have finished yet. API Gateway then
// calls the connection "gone", as it does a closed one.
func (c connection) mayBeOpening() bool {
	connected := time.Unix(c.ExpiresAt, 0).Add(-connectionLifetime)
	return time.Since(connected) < connectTimeout
}

// connections lists the board's connections in the table, or those found
// before a failure.
func (h *Handler) connections(ctx context.Context, boardID string) []connection {
	conns, err := h.listConnections(ctx, boardID, false)
	if err != nil {
		requestlog.Warn(ctx, "failed to list connections", err)
	}
	return conns
}

func (h *Handler) listConnections(ctx context.Context, boardID string, consistent bool) ([]connection, error) {
	expr, err := expression.NewBuilder().WithKeyCondition(
		expression.Key("PK").Equal(expression.Value(boardKey(boardID))),
	).WithProjection(expression.NamesList(
		expression.Name("SK"), expression.Name("UserID"), expression.Name("UserName"), expression.Name("Email"), expression.Name("ExpiresAt"),
	)).Build()
	if err != nil {
		return nil, err
	}

	var conns []connection
	pages := dynamodb.NewQueryPaginator(h.db, &dynamodb.QueryInput{
		TableName:                 aws.String(h.table),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		KeyConditionExpression:    expr.KeyCondition(),
		ProjectionExpression:      expr.Projection(),
		ConsistentRead:            aws.Bool(consistent),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return conns, err
		}
		var found []connection
		if err := attributevalue.UnmarshalListOfMaps(page.Items, &found); err != nil {
			return conns, err
		}
		conns = append(conns, found...)
	}
	return conns, nil
}

func (h *Handler) broadcastGateway(ctx context.Context, boardID string, data []byte, except string, reached *deliveries) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, fanOut)
	for _, conn := range h.connections(ctx, boardID) {
		if conn.ID == except {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			_, err := h.gateway.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
				ConnectionId: aws.String(conn.ID),
				Data:         data,
			})
			var gone *gwtypes.GoneException
			switch {
			case err == nil:
				reached.delivered.Add(1)
			case errors.As(err, &gone):
				reached.gone.Add(1)
				if !conn.mayBeOpening() {
					h.forget(ctx, boardID, conn.ID)
				}
			default:
				reached.failed.Add(1)
				requestlog.Warn(ctx, "failed to send to a connection", err, slog.String("connection_id", conn.ID))
			}
		})
	}
	wg.Wait()
}
