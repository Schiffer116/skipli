package realtime

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/broadcast"
)

// memberships stand in for boards in memory. during runs before the answer to
// the question of the given number is found, after once it is.
type memberships struct {
	mu     sync.Mutex
	boards map[string]bool // that u-member is on
	asked  int
	during map[int]func()
	after  map[int]func()
}

func (m *memberships) Access(_ context.Context, boardID, userID string) (int, error) {
	m.mu.Lock()
	m.asked++
	during, after := m.during[m.asked], m.after[m.asked]
	m.mu.Unlock()
	if during != nil {
		during()
	}
	if after != nil {
		defer after()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if member, exists := m.boards[boardID]; !exists {
		return http.StatusNotFound, nil
	} else if !member || userID != "u-member" {
		return http.StatusForbidden, nil
	}
	return http.StatusOK, nil
}

func (m *memberships) remove(boardID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.boards[boardID] = false
}

// onServer is a server of our own whose u-member is on b1, b2 and b3, with a
// WebSocket on b1.
func onServer(t *testing.T) (*fixture, *memberships, string, *websocket.Conn) {
	f, members := onMemory(t)
	srv := httptest.NewServer(f.handler.ServeLocal(GatewayLimits))
	t.Cleanup(srv.Close)
	return f, members, srv.URL, f.dial(t, srv.URL)
}

func onMemory(t *testing.T) (*fixture, *memberships) {
	f := setup(t)
	f.handler.gateway = nil
	members := &memberships{boards: map[string]bool{"b1": true, "b2": true, "b3": true, "theirs": false}, during: map[int]func(){}, after: map[int]func(){}}
	f.handler.memory = members
	return f, members
}

func ask(t *testing.T, conn *websocket.Conn, action, boardID string) {
	t.Helper()
	message := fmt.Sprintf(`{"action":%q,"boardId":%q,"id":"q-%s"}`, action, boardID, boardID)
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(message)); err != nil {
		t.Fatal(err)
	}
}

// expect reads the next message, and wants it to be of this type and board.
func expect(t *testing.T, conn *websocket.Conn, kind, boardID string) map[string]any {
	t.Helper()
	got, err := readAny(t, conn)
	if err != nil || got["type"] != kind || got["boardId"] != boardID {
		t.Fatalf("got %v %v, want %s of %s", got, err, kind, boardID)
	}
	return got
}

func TestAWebSocketJoinsAndLeavesBoards(t *testing.T) {
	f, _, _, conn := onServer(t)
	ask(t, conn, "join", "b2")
	if got := expect(t, conn, broadcast.Joined, "b2"); got["id"] != "q-b2" {
		t.Errorf("the answer is to %v", got["id"])
	}
	if got := expect(t, conn, broadcast.PresenceChanged, "b2"); len(got["people"].([]any)) != 1 {
		t.Errorf("present are %v", got["people"])
	}
	for _, boardID := range []string{"b1", "b2"} {
		f.handler.Broadcast(t.Context(), boardID, changed)
		expect(t, conn, broadcast.Change, boardID)
	}

	ask(t, conn, "leave", "b1")
	ask(t, conn, "ping", "")
	if got, err := readAny(t, conn); err != nil || got["type"] != broadcast.Pong {
		t.Fatalf("got %v %v, want the answer to the ping", got, err)
	}
	if people := f.handler.Present(t.Context(), "b1"); len(people) != 0 {
		t.Errorf("%v are still present", people)
	}
	f.handler.Broadcast(t.Context(), "b1", changed)
	f.handler.Broadcast(t.Context(), "b2", changed)
	expect(t, conn, broadcast.Change, "b2")

	ask(t, conn, "join", "b3")
	expect(t, conn, broadcast.Joined, "b3")
	conn.Close(websocket.StatusNormalClosure, "")
	for deadline := time.Now().Add(5 * time.Second); f.handler.room("b2") != nil || f.handler.room("b3") != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still on a board once closed")
		}
	}
}

func TestAWebSocketJoinsOnlyBoardsOfItsPerson(t *testing.T) {
	f, members, _, conn := onServer(t)
	for n, boardID := range []string{"theirs", "missing"} {
		ask(t, conn, "join", boardID)
		expect(t, conn, broadcast.Refused, boardID)
		if f.handler.room(boardID) != nil {
			t.Errorf("is on %s all the same", boardID)
		}
		// Asked once each: a second look comes only after joining. b1 took two.
		members.mu.Lock()
		if want := 3 + n; members.asked != want {
			t.Errorf("%d questions were asked, want %d: it was on %s for a moment", members.asked, want, boardID)
		}
		members.mu.Unlock()
	}
	// The board from before goes on.
	f.handler.Broadcast(t.Context(), "b1", changed)
	expect(t, conn, broadcast.Change, "b1")
}

func TestAWebSocketJoinsNothingOnceTheSessionHasExpired(t *testing.T) {
	f, _, url, _ := onServer(t)
	expires := time.Now().Add(2 * time.Second).Truncate(time.Second)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": testIssuer, "aud": testClientID, "token_use": "id", "exp": expires.Unix(),
		"sub": "u-member", "email": "u-member@example.com",
	}).SignedString(f.key)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(url, "http")+"?boardId=b3",
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	expect(t, conn, broadcast.PresenceChanged, "b3")
	time.Sleep(time.Until(expires))
	ask(t, conn, "join", "b2")
	expect(t, conn, broadcast.Refused, "b2")
}

func TestAWebSocketHasOnlySoManyBoards(t *testing.T) {
	f, members, _, conn := onServer(t)
	for n := range maximumBoards {
		boardID := fmt.Sprint("more-", n)
		members.mu.Lock()
		members.boards[boardID] = true
		members.mu.Unlock()
		ask(t, conn, "join", boardID)
		if n == maximumBoards-1 { // b1 is one of them
			expect(t, conn, broadcast.Refused, boardID)
			break
		}
		expect(t, conn, broadcast.Joined, boardID)
		expect(t, conn, broadcast.PresenceChanged, boardID)
	}
	ask(t, conn, "leave", "b1")
	ask(t, conn, "join", "b2")
	expect(t, conn, broadcast.Joined, "b2")
	if f.handler.room("b1") != nil {
		t.Error("is still on the board it left")
	}
}

func TestARemovedMemberLosesThatBoardOnly(t *testing.T) {
	f, members, _, conn := onServer(t)
	ask(t, conn, "join", "b2")
	expect(t, conn, broadcast.Joined, "b2")
	expect(t, conn, broadcast.PresenceChanged, "b2")

	members.remove("b2")
	if err := f.handler.Disconnect(t.Context(), "b2", "u-member"); err != nil {
		t.Fatal(err)
	}
	f.handler.Broadcast(t.Context(), "b2", changed)
	f.handler.Broadcast(t.Context(), "b1", changed)
	if got := expect(t, conn, broadcast.MemberRemoved, "b2"); got["member"] != "u-member" {
		t.Errorf("told of %v", got["member"])
	}
	expect(t, conn, broadcast.Change, "b1")
	ask(t, conn, "join", "b2")
	expect(t, conn, broadcast.Refused, "b2")

	// With its last board the WebSocket ends, as one from an older app does.
	if err := f.handler.Disconnect(t.Context(), "b1", "u-member"); err != nil {
		t.Fatal(err)
	}
	expect(t, conn, broadcast.MemberRemoved, "b1")
	if got, err := readAny(t, conn); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("got %v %v, want the connection closed", got, err)
	}
}

// The removal ends before the membership is looked up, or just after, the first time or
// the second.
func TestJoiningDuringARemovalNeverStaysOnTheBoard(t *testing.T) {
	for _, moment := range []string{"before answer 3", "after answer 3", "before answer 4", "after answer 4"} { // the first two are for b1
		t.Run(moment, func(t *testing.T) {
			f, members, _, conn := onServer(t)
			at, question := members.during, 3
			switch moment {
			case "after answer 3":
				at = members.after
			case "before answer 4":
				question = 4
			case "after answer 4":
				at, question = members.after, 4
			}
			at[question] = func() {
				members.remove("b2")
				if err := f.handler.Disconnect(context.Background(), "b2", "u-member"); err != nil {
					t.Error(err)
				}
			}
			ask(t, conn, "join", "b2")
			for {
				got, err := readAny(t, conn)
				if err != nil {
					t.Fatal(err)
				}
				if got["type"] == broadcast.Refused {
					break
				}
				if got["type"] != broadcast.MemberRemoved {
					t.Fatalf("got %v", got)
				}
			}
			if f.handler.room("b2") != nil {
				t.Error("is on the board all the same")
			}
			if members.asked < question {
				t.Errorf("only %d questions were asked", members.asked)
			}
		})
	}
}

// However someone goes, the others on each board are sent a list without them.
func TestTheOthersAreToldWhoeverLeavesAndHow(t *testing.T) {
	long := GatewayLimits
	idle, lifetime := long, long
	idle.Idle, lifetime.Lifetime = 300*time.Millisecond, 300*time.Millisecond
	for _, way := range []struct {
		name   string
		limits Limits
		end    func(*fixture, *memberships, *websocket.Conn)
		boards []string // that hear of it
	}{
		{"closed by the app", long, func(_ *fixture, _ *memberships, conn *websocket.Conn) {
			conn.Close(websocket.StatusNormalClosure, "")
		}, []string{"b1", "b2"}},
		{"removed from a board", long, func(f *fixture, members *memberships, _ *websocket.Conn) {
			members.remove("b2")
			f.handler.Disconnect(t.Context(), "b2", "u-member")
		}, []string{"b2"}},
		{"removed from the last board", long, func(f *fixture, members *memberships, conn *websocket.Conn) {
			ask(t, conn, "leave", "b1")
			for len(f.handler.Present(t.Context(), "b1")) > 1 {
				time.Sleep(time.Millisecond)
			}
			members.remove("b2")
			f.handler.Disconnect(t.Context(), "b2", "u-member")
		}, []string{"b1", "b2"}},
		{"idle", idle, func(*fixture, *memberships, *websocket.Conn) {}, []string{"b1", "b2"}},
		{"open for its lifetime", lifetime, func(*fixture, *memberships, *websocket.Conn) {}, []string{"b1", "b2"}},
	} {
		t.Run(way.name, func(t *testing.T) {
			f, members := onMemory(t)
			srv := httptest.NewServer(f.handler.ServeLocal(way.limits))
			t.Cleanup(srv.Close)
			ours, theirs := peers(t, 2)
			watching := map[string]*websocket.Conn{"b1": theirs[0], "b2": theirs[1]}
			for n, boardID := range []string{"b1", "b2"} {
				f.handler.join(boardID, ours[n], broadcast.Person{ID: "u-watcher"})
				f.handler.enter(boardID, ours[n])
			}
			conn := f.dial(t, srv.URL)
			ask(t, conn, "join", "b2")
			present := func(boardID string) int {
				return len(expect(t, watching[boardID], broadcast.PresenceChanged, boardID)["people"].([]any))
			}
			for boardID := range watching {
				if people := present(boardID); people != 2 {
					t.Fatalf("%d are present on %s, want both", people, boardID)
				}
			}
			go func() { // answers the server's closing
				for {
					if _, _, err := conn.Read(context.Background()); err != nil {
						return
					}
				}
			}()
			way.end(f, members, conn)
			for _, boardID := range way.boards {
				if people := present(boardID); people != 1 {
					t.Errorf("%d are present on %s, want only the other", people, boardID)
				}
			}
		})
	}
}

// What is saved while the membership is looked up again is sent only to someone who
// turns out to be a member still.
func TestNothingIsSentBeforeTheMembershipIsConfirmed(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(fmt.Sprint("removed ", removed), func(t *testing.T) {
			f, members, _, conn := onServer(t)
			members.during[4] = func() { // the second look at b2
				f.handler.Broadcast(context.Background(), "b2", changed)
				if people := f.handler.Present(context.Background(), "b2"); len(people) != 0 {
					t.Errorf("%v are present already", people)
				}
				if removed {
					members.remove("b2")
				}
			}
			ask(t, conn, "join", "b2")
			if removed {
				expect(t, conn, broadcast.Refused, "b2")
				return
			}
			expect(t, conn, broadcast.Change, "b2")
			expect(t, conn, broadcast.Joined, "b2")
			expect(t, conn, broadcast.PresenceChanged, "b2")
		})
	}
}

// A named board tells the app that it can ask for more on the same WebSocket.
func TestNoMessageOverAPIGatewayNamesItsBoard(t *testing.T) {
	f := setup(t)
	if _, err := handle(f, "$default", "conn-member", nil, ""); err != nil {
		t.Fatal(err)
	}
	f.handler.Broadcast(t.Context(), "b1", changed)
	f.handler.Disconnect(t.Context(), "b1", "u-member")
	f.handler.sendPresence(t.Context(), "b1", "")
	if len(f.gateway.sent) == 0 {
		t.Fatal("nothing was sent")
	}
	for connection, messages := range f.gateway.sent {
		for _, message := range messages {
			if strings.Contains(message, "boardId") && !strings.Contains(message, `"change"`) {
				t.Errorf("%s got %s", connection, message)
			}
		}
	}
}

// A look at the membership that hangs on a busy board must not hold messages
// without end.
func TestANewcomerIsHeldOnlySoMuch(t *testing.T) {
	f, _ := onMemory(t)
	ours, theirs := peers(t, 1)
	f.handler.join("b1", ours[0], broadcast.Person{ID: "u-member"})
	message := changed
	message.Change = strings.Repeat("x", 100_000)
	for range maximumWaiting/100_000 + 2 {
		f.handler.Broadcast(t.Context(), "b1", message)
	}
	if got, err := readAny(t, theirs[0]); err == nil {
		t.Errorf("got %v, want the connection closed", got["type"])
	}
	if held := f.handler.room("b1").newcomers[ours[0]].held; held != nil {
		t.Errorf("%d messages are still held", len(held))
	}
}
