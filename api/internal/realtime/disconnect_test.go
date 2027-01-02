package realtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gwtypes "github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"
	"github.com/coder/websocket"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

// racingTable is board b1 with u-member and u-peer, both connected, in a table
// whose inconsistent reads of memberships are always out of date: they show the
// board as it was at first. during runs before the call of the given number.
type racingTable struct {
	live, before *awsfake.Table
	counting     sync.Mutex
	calls        int
	during       map[int]func()
}

func text(s string) map[string]any { return map[string]any{"S": s} }

func newRacingTable() *racingTable {
	r := &racingTable{live: awsfake.NewTable(), before: awsfake.NewTable(), during: map[int]func(){}}
	for _, table := range []*awsfake.Table{r.live, r.before} {
		table.Put(map[string]any{"PK": text("b1"), "SK": text("META"), "Owner": text("u-peer")})
		for _, name := range []string{"member", "peer"} {
			table.Put(map[string]any{"PK": text("b1"), "SK": text("MEMBER#u-" + name), "Member": text("u-" + name)})
			table.Put(map[string]any{"PK": text("CONNS#b1"), "SK": text("conn-" + name), "UserID": text("u-" + name), "UserName": text(name), "Email": text("")})
			table.Put(map[string]any{"PK": text("CONN#conn-" + name), "SK": text("BOARD"), "Board": text("b1")})
		}
	}
	return r
}

func (r *racingTable) respond(op string, body map[string]any) (int, any) {
	r.counting.Lock()
	r.calls++
	during := r.during[r.calls]
	r.counting.Unlock()
	if during != nil {
		during()
	}
	inconsistent := body["ConsistentRead"] != true
	if op == "BatchGetItem" || inconsistent && (op == "GetItem" && strings.HasPrefix(keyOf(body), "b1/") || op == "Query") {
		return r.before.Respond(op, body)
	}
	return r.live.Respond(op, body)
}

func (r *racingTable) deleteMembership(user string) {
	r.live.Respond("DeleteItem", map[string]any{"Key": map[string]any{"PK": text("b1"), "SK": text("MEMBER#" + user)}})
}

// connectionsOf are the connections to the board that the table holds of user.
func (r *racingTable) connectionsOf(user string) (ids []string) {
	for _, item := range r.live.Items() {
		if item["PK"].(map[string]any)["S"] == "CONNS#b1" && item["UserID"].(map[string]any)["S"] == user {
			ids = append(ids, item["SK"].(map[string]any)["S"].(string))
		}
	}
	return ids
}

func (f *fixture) onRacingTable(t *testing.T) *racingTable {
	table := newRacingTable()
	f.handler.db = awsfake.New(t, table.respond).DynamoDB()
	return table
}

func TestDisconnectTellsAndClosesOnlyTheRemovedPersonsConnections(t *testing.T) {
	f := setup(t)
	table := f.onRacingTable(t)
	if err := f.handler.Disconnect(context.Background(), "b1", "u-member"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"conn-member"}; !slices.Equal(f.gateway.closed, want) {
		t.Errorf("closed %v, want %v", f.gateway.closed, want)
	}
	if sent := f.gateway.sent["conn-member"]; len(sent) != 1 || !sameJSON(sent[0], `{"type":"memberRemoved","member":"u-member"}`) {
		t.Errorf("the removed person received %v", sent)
	}
	if sent := f.gateway.sent["conn-peer"]; len(sent) != 0 {
		t.Errorf("the peer received %v", sent)
	}
	if left := table.connectionsOf("u-member"); len(left) != 0 {
		t.Errorf("still lists %v", left)
	}
	if left := table.connectionsOf("u-peer"); len(left) != 1 {
		t.Errorf("lists %v for the peer, want their connection", left)
	}
}

func TestDisconnectFailsWhenAConnectionMayStayOpen(t *testing.T) {
	for _, c := range []struct {
		failing string
		gone    bool
		fails   bool
	}{
		{"Query", false, true},
		{"DeleteItem", false, false},
		// It may open after all, and would then get what the board is sent.
		{"DeleteItem", true, true},
	} {
		f := setup(t)
		if c.gone {
			f.gateway.closing = func(string) error { return &gwtypes.GoneException{} }
		}
		table := newRacingTable()
		f.handler.db = awsfake.New(t, func(op string, body map[string]any) (int, any) {
			if op == c.failing {
				return 400, map[string]any{"__type": "ValidationException", "message": "no"}
			}
			return table.respond(op, body)
		}).DynamoDB()
		if err := f.handler.Disconnect(context.Background(), "b1", "u-member"); (err != nil) != c.fails {
			t.Errorf("%s fails, gone %t: got %v", c.failing, c.gone, err)
		}
	}
}

// addConnections lists more connections of u-member to the board.
func (r *racingTable) addConnections(ids ...string) {
	for _, id := range ids {
		r.live.Put(map[string]any{"PK": text("CONNS#b1"), "SK": text(id), "UserID": text("u-member"), "UserName": text("member"), "Email": text("")})
	}
}

// API Gateway says "gone" of connections that are still opening, too.
func TestDisconnectClosesConnectionsThatAreStillOpening(t *testing.T) {
	f := setup(t)
	table := f.onRacingTable(t)
	table.addConnections("conn-second", "conn-third")
	var mu sync.Mutex
	attempts := map[string]int{}
	allTried := make(chan struct{})
	f.gateway.closing = func(id string) error {
		mu.Lock()
		attempts[id]++
		attempt := attempts[id]
		if attempt == 1 && len(attempts) == 3 {
			close(allTried)
		}
		mu.Unlock()
		// None is waited for before the others are tried.
		select {
		case <-allTried:
		case <-time.After(4 * time.Second):
			t.Error("the connections are closed one after the other")
		}
		switch attempt {
		case 1:
			return &gwtypes.GoneException{}
		case 2:
			return errors.New("unreachable")
		}
		return nil
	}
	if err := f.handler.Disconnect(context.Background(), "b1", "u-member"); err != nil {
		t.Fatal(err)
	}
	slices.Sort(f.gateway.closed)
	if want := []string{"conn-member", "conn-second", "conn-third"}; !slices.Equal(f.gateway.closed, want) {
		t.Errorf("closed %v, want %v", f.gateway.closed, want)
	}
}

// API Gateway says "gone" of a connection that is still opening, which a message
// to the board must not take for closed: nothing would reach it once it is open,
// nor would a removal find it.
func TestBroadcastForgetsOnlyConnectionsThatCannotBeOpening(t *testing.T) {
	for _, c := range []struct {
		name string
		age  time.Duration
		kept bool
	}{
		{"opening", 0, true},
		{"closed", connectTimeout + 2*time.Second, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			table := f.onRacingTable(t)
			record := map[string]any{"PK": text("CONNS#b1"), "SK": text("conn-gone"), "UserID": text("u-new"), "UserName": text("new"), "Email": text("")}
			record["ExpiresAt"] = map[string]any{"N": strconv.FormatInt(time.Now().Add(connectionLifetime-c.age).Unix(), 10)}
			for _, table := range []*awsfake.Table{table.live, table.before} {
				table.Put(record)
			}
			f.handler.Broadcast(context.Background(), "b1", changed)
			if kept := len(table.connectionsOf("u-new")) == 1; kept != c.kept {
				t.Errorf("kept: %t, want %t", kept, c.kept)
			}
		})
	}
}

func TestDisconnectGivesUpOnAConnectionThatStaysGone(t *testing.T) {
	for _, c := range []struct {
		name string
		left time.Duration
		// The least and most attempts, as a busy machine makes fewer.
		least, most int
	}{
		{"with time left", time.Minute, 2, 1 + int(openingLimit/closingPause)},
		{"at the deadline", closingPause / 2, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			f.onRacingTable(t)
			attempts := 0
			f.gateway.closing = func(string) error {
				attempts++
				return &gwtypes.GoneException{}
			}
			ctx, cancel := context.WithTimeout(context.Background(), c.left)
			defer cancel()
			if err := f.handler.Disconnect(ctx, "b1", "u-member"); err != nil {
				t.Errorf("a dead connection fails the removal: %v", err)
			}
			if attempts < c.least || attempts > c.most {
				t.Errorf("tried %d times, want %d to %d", attempts, c.least, c.most)
			}
		})
	}
}

// Whenever during the opening of a socket its person is removed, the socket is
// refused or the board no longer lists it. The same with the opening at any
// moment of the removal.
func TestASocketOpenedDuringARemovalNeverStaysOnTheBoard(t *testing.T) {
	connect := func(f *fixture) int {
		code, _ := handle(f, "$connect", "conn-new", map[string]string{"cookie": "id_token=" + f.token(t, "u-member", f.key)}, "b1")
		return code
	}
	check := func(t *testing.T, table *racingTable, code int) {
		if left := table.connectionsOf("u-member"); len(left) != 0 {
			t.Errorf("connecting answered %d and the board still lists %v", code, left)
		}
	}
	remove := func(f *fixture, table *racingTable) {
		table.deleteMembership("u-member")
		if err := f.handler.Disconnect(context.Background(), "b1", "u-member"); err != nil {
			t.Error(err)
		}
	}

	refusals, acceptances := 0, 0
	for call := 1; ; call++ {
		f := setup(t)
		table := f.onRacingTable(t)
		ran := false
		table.during[call] = func() {
			ran = true
			remove(f, table)
		}
		code := connect(f)
		if !ran {
			break
		}
		if code == http.StatusOK {
			acceptances++
		} else {
			refusals++
		}
		t.Run(fmt.Sprintf("removal before call %d of connecting", call), func(t *testing.T) { check(t, table, code) })
	}
	if refusals == 0 || acceptances == 0 {
		t.Errorf("%d refusals and %d acceptances, want some of each", refusals, acceptances)
	}

	for call := 1; ; call++ {
		f := setup(t)
		table := f.onRacingTable(t)
		ran, code := false, 0
		table.during[call] = func() {
			ran = true
			code = connect(f)
		}
		remove(f, table)
		if !ran {
			break
		}
		t.Run(fmt.Sprintf("connecting before call %d of the removal", call), func(t *testing.T) { check(t, table, code) })
	}
}

func TestLocalRelayDisconnectsARemovedMember(t *testing.T) {
	f := setup(t)
	table := f.onRacingTable(t)
	f.handler.gateway = nil
	srv := httptest.NewServer(f.handler.ServeLocal(GatewayLimits))
	t.Cleanup(srv.Close)
	conn := f.dial(t, srv.URL)

	table.deleteMembership("u-member")
	if err := f.handler.Disconnect(context.Background(), "b1", "u-member"); err != nil {
		t.Fatal(err)
	}
	f.handler.Broadcast(context.Background(), "b1", changed)
	if got, err := read(t, conn); err != nil || got["type"] != broadcast.MemberRemoved || got["member"] != "u-member" {
		t.Fatalf("got %v %v, want to be told of the removal", got, err)
	}
	if got, err := read(t, conn); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("got %v %v, want the connection closed", got, err)
	}
}

// The relay's first read of the membership is out of date here.
func TestLocalRelayClosesASocketOpenedDuringARemoval(t *testing.T) {
	f := setup(t)
	table := f.onRacingTable(t)
	f.handler.gateway = nil
	srv := httptest.NewServer(f.handler.ServeLocal(GatewayLimits))
	t.Cleanup(srv.Close)
	table.deleteMembership("u-member")

	header := http.Header{"Cookie": {"id_token=" + f.token(t, "u-member", f.key)}, "Origin": {"http://localhost:5173"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"?boardId=b1", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if got, err := readAny(t, conn); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("got %v %v, want the connection closed", got, err)
	}
}
