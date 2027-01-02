package realtime

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"
	gwtypes "github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

const (
	testIssuer   = "https://cognito-idp.us-east-1.amazonaws.com/us-east-1_test"
	testClientID = "test-client"
	newID        = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
)

// The table: board b1 with its member and the connections open on it, and
// a connection on another board. conn-gone has closed.
var table = map[string]map[string]any{
	"b1/META":                {},
	"b1/MEMBER#u-member":     {},
	"CONNS#b1/conn-member":   {"UserID": map[string]any{"S": "u-member"}, "UserName": map[string]any{"S": "Mem"}, "Email": map[string]any{"S": "mem@example.com"}},
	"CONNS#b1/conn-peer":     {"UserID": map[string]any{"S": "u-peer"}, "UserName": map[string]any{"S": "Peer"}, "Email": map[string]any{"S": "peer@example.com"}},
	"CONNS#b1/conn-peer2":    {"UserID": map[string]any{"S": "u-peer"}, "UserName": map[string]any{"S": "Peer"}, "Email": map[string]any{"S": "peer@example.com"}},
	"CONNS#b1/conn-gone":     {},
	"CONNS#b2/conn-other":    {},
	"CONN#conn-member/BOARD": {"Board": map[string]any{"S": "b1"}},
	"CONN#conn-orphan/BOARD": {},
}

func keyOf(body map[string]any) string {
	key, _ := body["Key"].(map[string]any)
	pk, _ := key["PK"].(map[string]any)
	sk, _ := key["SK"].(map[string]any)
	return fmt.Sprint(pk["S"], "/", sk["S"])
}

// fakeTable answers reads from table; every write succeeds.
func fakeTable(t *testing.T) *awsfake.Server {
	return awsfake.New(t, func(op string, body map[string]any) (int, any) {
		switch op {
		case "GetItem":
			if item, ok := table[keyOf(body)]; ok {
				return 200, map[string]any{"Item": item}
			}
			return 200, map[string]any{}
		case "BatchGetItem":
			request := body["RequestItems"].(map[string]any)["Skipli"].(map[string]any)
			found := []any{}
			for _, key := range request["Keys"].([]any) {
				if stored, ok := table[keyOf(map[string]any{"Key": key})]; ok {
					item := maps.Clone(key.(map[string]any))
					maps.Copy(item, stored)
					found = append(found, item)
				}
			}
			return 200, map[string]any{"Responses": map[string]any{"Skipli": found}}
		case "Query":
			values, _ := json.Marshal(body["ExpressionAttributeValues"])
			var items []any
			for key := range table {
				pk, sk, _ := strings.Cut(key, "/")
				if strings.Contains(string(values), `"`+pk+`"`) && strings.HasPrefix(pk, "CONNS#") {
					item := map[string]any{"SK": map[string]any{"S": sk}}
					for k, v := range table[key] {
						item[k] = v
					}
					items = append(items, item)
				}
			}
			return 200, map[string]any{"Items": items}
		}
		return 200, map[string]any{}
	})
}

// fakeGateway records what reaches each connection; conn-gone has closed.
type fakeGateway struct {
	mu   sync.Mutex
	sent map[string][]string
	// closed are the connections the API closed.
	closed []string
	// closing, when set, runs ahead of every attempt to close a connection and
	// may make it fail.
	closing func(connectionID string) error
	// fail makes pushes to these connections fail; block, when set, holds
	// every push until it is closed, after announcing it on arrived.
	fail    map[string]bool
	block   chan struct{}
	arrived chan string
}

func (g *fakeGateway) PostToConnection(_ context.Context, in *apigatewaymanagementapi.PostToConnectionInput, _ ...func(*apigatewaymanagementapi.Options)) (*apigatewaymanagementapi.PostToConnectionOutput, error) {
	if g.arrived != nil {
		g.arrived <- *in.ConnectionId
		<-g.block
	}
	if *in.ConnectionId == "conn-gone" {
		return nil, &gwtypes.GoneException{}
	}
	if g.fail[*in.ConnectionId] {
		return nil, errors.New("unreachable")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent[*in.ConnectionId] = append(g.sent[*in.ConnectionId], string(in.Data))
	return &apigatewaymanagementapi.PostToConnectionOutput{}, nil
}

func (g *fakeGateway) DeleteConnection(_ context.Context, in *apigatewaymanagementapi.DeleteConnectionInput, _ ...func(*apigatewaymanagementapi.Options)) (*apigatewaymanagementapi.DeleteConnectionOutput, error) {
	if g.closing != nil {
		if err := g.closing(*in.ConnectionId); err != nil {
			return nil, err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = append(g.closed, *in.ConnectionId)
	return &apigatewaymanagementapi.DeleteConnectionOutput{}, nil
}

type fixture struct {
	db      *awsfake.Server
	gateway *fakeGateway
	handler *Handler
	key     *rsa.PrivateKey
}

// signingKey is made once: generating RSA keys is slow.
var signingKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func setup(t *testing.T) *fixture {
	key := signingKey()
	tokens := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) {
		return &key.PublicKey, nil
	}, testIssuer, testClientID)
	f := &fixture{db: fakeTable(t), gateway: &fakeGateway{sent: map[string][]string{}}, key: key}
	f.handler = newHandler(f.db.DynamoDB(), "Skipli", tokens, f.gateway)
	return f
}

var changed = broadcast.Message{
	Type: broadcast.Change,
	ID:   "x1",
	Change: map[string]any{
		"type": "updateTask", "boardId": "b1", "cardId": "c1", "taskId": "t1",
		"name": "Ship it", "description": "", "status": "done",
	},
}

func sameJSON(a, b string) bool {
	var x, y any
	json.Unmarshal([]byte(a), &x)
	json.Unmarshal([]byte(b), &y)
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

func TestBroadcastReachesEveryConnectionOnTheBoardAndForgetsClosedOnes(t *testing.T) {
	f := setup(t)
	f.handler.Broadcast(context.Background(), "b1", changed)

	want, _ := json.Marshal(changed)
	for _, conn := range []string{"conn-member", "conn-peer"} {
		if sent := f.gateway.sent[conn]; len(sent) != 1 || !sameJSON(sent[0], string(want)) {
			t.Errorf("%s received %v, want %s", conn, sent, want)
		}
	}
	if sent := f.gateway.sent["conn-other"]; len(sent) != 0 {
		t.Errorf("another board's connection received %v", sent)
	}
	deletes := f.db.Calls("DeleteItem")
	if len(deletes) != 1 || keyOf(deletes[0].Body) != "CONNS#b1/conn-gone" {
		t.Errorf("closed connection not forgotten: %v", deletes)
	}
}

func TestBroadcastGoesOutInParallelAndOneFailureDoesNotStopTheRest(t *testing.T) {
	f := setup(t)
	f.gateway.fail = map[string]bool{"conn-member": true}
	f.gateway.block = make(chan struct{})
	f.gateway.arrived = make(chan string, 4)

	done := make(chan struct{})
	go func() {
		f.handler.Broadcast(context.Background(), "b1", changed)
		close(done)
	}()
	// All three pushes are in flight before any returns.
	for range 3 {
		select {
		case <-f.gateway.arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("pushes are not made in parallel")
		}
	}
	close(f.gateway.block)
	<-done
	if len(f.gateway.sent["conn-peer"]) != 1 {
		t.Errorf("peer received %v after another push failed", f.gateway.sent)
	}
}

func TestBoardLevelMessagesShareTheSameDelivery(t *testing.T) {
	f := setup(t)
	f.handler.Broadcast(context.Background(), "b1", broadcast.Message{Type: broadcast.BoardDeleted})
	if sent := f.gateway.sent["conn-peer"]; len(sent) != 1 || !sameJSON(sent[0], `{"type":"deleted"}`) {
		t.Errorf("peer received %v", sent)
	}
}

func handle(f *fixture, route, connection string, headers map[string]string, board string) (int, error) {
	res, err := f.handler.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
		Headers:               headers,
		QueryStringParameters: map[string]string{"boardId": board},
		RequestContext:        events.APIGatewayWebsocketProxyRequestContext{RouteKey: route, ConnectionID: connection},
	})
	return res.StatusCode, err
}

func TestPingIsAnsweredOnItsConnectionOnly(t *testing.T) {
	for body, want := range map[string]map[string][]string{
		`{"action":"ping"}`: {"conn-member": {`{"type":"pong"}`}},
		`{"action":"x"}`:    {},
		`ping`:              {},
		"":                  {},
	} {
		f := setup(t)
		res, err := f.handler.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
			Body:           body,
			RequestContext: events.APIGatewayWebsocketProxyRequestContext{RouteKey: "$default", ConnectionID: "conn-member"},
		})
		if err != nil || res.StatusCode != 200 {
			t.Errorf("%q answered %d %v", body, res.StatusCode, err)
		}
		if !maps.EqualFunc(f.gateway.sent, want, slices.Equal) {
			t.Errorf("%q sent %v, want %v", body, f.gateway.sent, want)
		}
		if calls := f.db.Calls(); len(calls) != 0 {
			t.Errorf("%q reached the table: %v", body, calls)
		}
	}
}

func TestPingOfAClosedConnectionIsNoFailure(t *testing.T) {
	f := setup(t)
	res, err := f.handler.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
		Body:           `{"action":"ping"}`,
		RequestContext: events.APIGatewayWebsocketProxyRequestContext{RouteKey: "$default", ConnectionID: "conn-gone"},
	})
	if err != nil || res.StatusCode != 200 {
		t.Errorf("answered %d %v", res.StatusCode, err)
	}
}

func TestDisconnectForgetsTheConnection(t *testing.T) {
	f := setup(t)
	handle(f, "$disconnect", "conn-member", nil, "")
	var forgotten []string
	for _, call := range f.db.Calls("DeleteItem") {
		forgotten = append(forgotten, keyOf(call.Body))
	}
	slices.Sort(forgotten)
	// conn-gone is dropped too, when the presence update finds it closed.
	if want := []string{"CONN#conn-member/BOARD", "CONNS#b1/conn-gone", "CONNS#b1/conn-member"}; !slices.Equal(forgotten, want) {
		t.Errorf("forgot %v, want %v", forgotten, want)
	}

	f = setup(t)
	handle(f, "$disconnect", "conn-orphan", nil, "")
	if deletes := f.db.Calls("DeleteItem"); len(deletes) != 0 {
		t.Errorf("unknown connection deleted %v", deletes)
	}
}

func (f *fixture) token(t *testing.T, sub string, key *rsa.PrivateKey) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":       testIssuer,
		"aud":       testClientID,
		"exp":       time.Now().Add(time.Hour).Unix(),
		"token_use": "id",
		"sub":       sub,
		"email":     sub + "@example.com",
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestConnectLetsOnlyMembersOpenABoardsSocket(t *testing.T) {
	f := setup(t)
	forger, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, cookie, board string
		want                int
	}{
		{"no cookie", "", "b1", 401},
		{"forged token", "id_token=" + f.token(t, "u-member", forger), "b1", 401},
		{"outsider", "id_token=" + f.token(t, "u-outsider", f.key), "b1", 403},
		{"missing board", "id_token=" + f.token(t, "u-member", f.key), "missing", 404},
		{"member", "id_token=" + f.token(t, "u-member", f.key), "b1", 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, _ := handle(f, "$connect", "conn-new", map[string]string{"cookie": c.cookie}, c.board)
			if code != c.want {
				t.Fatalf("got %d, want %d", code, c.want)
			}
		})
	}

	var stored []string
	for _, call := range f.db.Calls("PutItem") {
		item := call.Body["Item"].(map[string]any)
		stored = append(stored, fmt.Sprint(item["PK"].(map[string]any)["S"], "/", item["SK"].(map[string]any)["S"]))
	}
	slices.Sort(stored)
	if want := []string{"CONN#conn-new/BOARD", "CONNS#b1/conn-new"}; !slices.Equal(stored, want) {
		t.Errorf("stored %v for the member's connection, want %v", stored, want)
	}
}

func TestConnectRefusesSomeoneElsesSession(t *testing.T) {
	for owner, want := range map[string]int{"u-other": 412, "u-member": 200} {
		f := setup(t)
		res, err := f.handler.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
			Headers:               map[string]string{"cookie": "id_token=" + f.token(t, "u-member", f.key)},
			QueryStringParameters: map[string]string{"boardId": "b1", "owner": owner},
			RequestContext:        events.APIGatewayWebsocketProxyRequestContext{RouteKey: "$connect", ConnectionID: "conn-new"},
		})
		if err != nil || res.StatusCode != want {
			t.Errorf("connecting for %s answered %d %v, want %d", owner, res.StatusCode, err, want)
		}
		if calls := f.db.Calls(); want == 412 && len(calls) > 0 {
			t.Errorf("a refused connection reached the table: %v", calls)
		}
	}
}

func TestPresenceListsEachPersonOnce(t *testing.T) {
	f := setup(t)
	got := f.handler.Present(context.Background(), "b1")
	want := []broadcast.Person{
		{ID: "u-member", Name: "Mem", Email: "mem@example.com"},
		{ID: "u-peer", Name: "Peer", Email: "peer@example.com"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("present %v, want %v", got, want)
	}
	if got := f.handler.Present(context.Background(), "b2"); got == nil || len(got) != 0 {
		t.Errorf("another board's connection without a person listed: %v", got)
	}
}

func TestConnectAndDisconnectTellTheOthersWhoIsPresent(t *testing.T) {
	f := setup(t)
	cookie := "id_token=" + f.token(t, "u-new", f.key)
	table["b1/MEMBER#u-new"] = map[string]any{}
	defer delete(table, "b1/MEMBER#u-new")
	if code, _ := handle(f, "$connect", "conn-new", map[string]string{"cookie": cookie}, "b1"); code != 200 {
		t.Fatalf("connect answered %d", code)
	}
	for _, conn := range []string{"conn-member", "conn-peer"} {
		sent := f.gateway.sent[conn]
		if len(sent) != 1 || !strings.Contains(sent[0], `"type":"presence"`) || !strings.Contains(sent[0], `"u-member"`) {
			t.Errorf("%s received %v, want the presence list", conn, sent)
		}
	}
	// The connection that is still connecting can't be posted to.
	if sent := f.gateway.sent["conn-new"]; len(sent) != 0 {
		t.Errorf("newcomer received %v", sent)
	}
	if sent := f.gateway.sent["conn-other"]; len(sent) != 0 {
		t.Errorf("another board heard of it: %v", sent)
	}

	f.gateway.sent = map[string][]string{}
	handle(f, "$disconnect", "conn-member", nil, "")
	if sent := f.gateway.sent["conn-peer"]; len(sent) != 1 || !strings.Contains(sent[0], `"presence"`) {
		t.Errorf("peer received %v after a disconnect", sent)
	}
	if sent := f.gateway.sent["conn-member"]; len(sent) != 0 {
		t.Errorf("the closing connection was posted to: %v", sent)
	}
}

// Whatever goes wrong with reading the name, a member gets in, and nobody else.
func TestAdmitReadsMembershipAndNameTogether(t *testing.T) {
	profile := map[string]any{"PK": map[string]any{"S": "USER#u-member"}, "SK": map[string]any{"S": "PROFILE"}, "Name": map[string]any{"S": "Mem"}}
	member := map[string]any{"PK": map[string]any{"S": "b1"}, "SK": map[string]any{"S": "MEMBER#u-member"}}
	answer := func(found []any, unprocessed ...any) func() (int, any) {
		body := map[string]any{"Responses": map[string]any{"Skipli": found}}
		if len(unprocessed) > 0 {
			body["UnprocessedKeys"] = map[string]any{"Skipli": map[string]any{"Keys": unprocessed}}
		}
		return func() (int, any) { return 200, body }
	}
	keyOnly := func(item map[string]any) map[string]any { return map[string]any{"PK": item["PK"], "SK": item["SK"]} }
	failure := func() (int, any) { return 400, map[string]any{"__type": "ValidationException", "message": "no"} }

	for _, c := range []struct {
		name    string
		user    string
		batches []func() (int, any) // the answers to BatchGetItem, the last one repeated
		status  int
		shown   string
		calls   []string
	}{
		{"both read", "u-member", []func() (int, any){answer([]any{profile, member})}, 200, "Mem", []string{"BatchGetItem"}},
		{"no profile", "u-member", []func() (int, any){answer([]any{member})}, 200, "u-member", []string{"BatchGetItem"}},
		{"name not text", "u-member", []func() (int, any){answer([]any{member, map[string]any{"PK": profile["PK"], "SK": profile["SK"], "Name": map[string]any{"BOOL": true}}})}, 200, "u-member", []string{"BatchGetItem"}},
		{"name left for later", "u-member", []func() (int, any){answer([]any{member}, keyOnly(profile)), answer([]any{profile})}, 200, "Mem", []string{"BatchGetItem", "GetItem", "BatchGetItem"}},
		{"membership left for later", "u-member", []func() (int, any){answer([]any{profile}, keyOnly(member)), answer([]any{profile})}, 200, "Mem", []string{"BatchGetItem", "GetItem", "BatchGetItem"}},
		{"name can't be read", "u-member", []func() (int, any){failure}, 200, "u-member", []string{"BatchGetItem", "GetItem", "BatchGetItem"}},
		{"outsider", "u-outsider", []func() (int, any){answer([]any{profile})}, 403, "", []string{"BatchGetItem", "GetItem", "GetItem"}},
		{"outsider, name can't be read", "u-outsider", []func() (int, any){failure}, 403, "", []string{"BatchGetItem", "GetItem", "GetItem"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			batches := 0
			fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
				if op == "BatchGetItem" {
					batches++
					return c.batches[min(batches, len(c.batches))-1]()
				}
				if item, ok := table[keyOf(body)]; ok {
					return 200, map[string]any{"Item": item}
				}
				return 200, map[string]any{}
			})
			f.handler = newHandler(fake.DynamoDB(), "Skipli", nil, f.gateway)

			person, status, err := f.handler.admit(context.Background(), "b1", auth.User{ID: c.user, Email: c.user + "@example.com"})
			if err != nil || status != c.status || person.Name != c.shown {
				t.Errorf("got %q, %d, %v; want %q, %d", person.Name, status, err, c.shown, c.status)
			}
			var calls []string
			for _, call := range fake.Calls() {
				calls = append(calls, call.Op)
			}
			if !slices.Equal(calls, c.calls) {
				t.Errorf("made the calls %v, want %v", calls, c.calls)
			}
		})
	}
}

func TestAdmitFailsWhenMembershipCannotBeRead(t *testing.T) {
	fake := awsfake.New(t, func(string, map[string]any) (int, any) {
		return 400, map[string]any{"__type": "ValidationException", "message": "no"}
	})
	h := newHandler(fake.DynamoDB(), "Skipli", nil, nil)
	if _, status, err := h.admit(context.Background(), "b1", auth.User{ID: "u-member", Email: "m@example.com"}); err == nil || status == http.StatusOK {
		t.Errorf("got %d, %v; want an error", status, err)
	}
}
