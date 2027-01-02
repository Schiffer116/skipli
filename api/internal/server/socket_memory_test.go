package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/realtime"
)

// socketFixture is memoryFixture with the realtime handler of a server, so that
// kept opens WebSockets by what is in memory.
type socketFixture struct {
	*memoryFixture
	realtime *realtime.Handler
	url      string
}

func newSocketFixture(t *testing.T, copies copystore.Store[*boardmemory.Copy]) *socketFixture {
	f := &socketFixture{memoryFixture: newMemoryFixture(t, nil)}
	tokens := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &memoryKey().PublicKey, nil }, testIssuer, testClientID)
	f.realtime = realtime.NewHandler(aws.Config{}, f.fake.DynamoDB(), "Skipli", "", tokens)
	f.kept = newRouter(f.fake.DynamoDB(), f.fake.Cognito(), tokens, "us-east-1_test", testClientID, "Skipli",
		func(context.Context, string) bool { return true }, f.realtime, f.realtime, testDecoder, boardCopies{store: copies}, nil)
	server := httptest.NewServer(f.realtime.ServeLocal(realtime.GatewayLimits))
	t.Cleanup(server.Close)
	f.url = "ws" + strings.TrimPrefix(server.URL, "http")
	f.seed("b1")
	return f
}

// dial opens a WebSocket and gives back the status if it is refused.
func (f *socketFixture) dial(user string) (*websocket.Conn, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, answer, err := websocket.Dial(ctx, f.url+"?boardId=b1", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + f.tokens[user]}}})
	if err != nil {
		if answer == nil {
			f.t.Error(err)
			return nil, 0
		}
		return nil, answer.StatusCode
	}
	f.t.Cleanup(func() { conn.CloseNow() })
	return conn, http.StatusSwitchingProtocols
}

// closed reads until the connection is closed, and says whether the server did
// so as the person is no member.
func closed(conn *websocket.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return websocket.CloseStatus(err) == websocket.StatusPolicyViolation
		}
	}
}

// waitUntilAbsent fails if someone whose WebSockets were closed still counts as
// present after a while: the server forgets them once the app has closed its end.
func (f *socketFixture) waitUntilAbsent(user string) {
	f.t.Helper()
	for giveUp := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if !slices.ContainsFunc(f.realtime.Present(context.Background(), "b1"), func(p broadcast.Person) bool { return p.ID == user }) {
			return
		}
		if time.Now().After(giveUp) {
			f.t.Errorf("%s still counts as present", user)
			return
		}
	}
}

// interrupted is a Store that runs something ahead of one of its calls.
type interrupted struct {
	copystore.Store[*boardmemory.Copy]
	before func()
}

func (s *interrupted) Get(ctx context.Context, key string) (copystore.Held[*boardmemory.Copy], error) {
	s.before()
	return s.Store.Get(ctx, key)
}

func (s *interrupted) Replace(ctx context.Context, key string, from copystore.Version, value *boardmemory.Copy) (bool, error) {
	s.before()
	return s.Store.Replace(ctx, key, from, value)
}

func (s *interrupted) Drop(ctx context.Context, key string, keepOut time.Duration) (copystore.Version, error) {
	s.before()
	return s.Store.Drop(ctx, key, keepOut)
}

// during runs first, and second ahead of the n-th call that first makes to the
// table or the store, waiting for it unless it waits for first. It is false if
// there is no such call.
func during(t *testing.T, held bool, n int, first, second func(f *socketFixture)) (*socketFixture, bool) {
	var calls atomic.Int64
	var armed atomic.Bool
	var f *socketFixture
	ended := make(chan struct{})
	step := func() {
		if !armed.Load() || int(calls.Add(1)) != n {
			return
		}
		go func() {
			defer close(ended)
			second(f)
		}()
		select {
		case <-ended:
		case <-time.After(interruption):
		}
	}
	f = newSocketFixture(t, &interrupted{newCopies("map"), step})
	f.answer(func(op string, body map[string]any) (int, any) {
		step()
		return f.table.Respond(op, body)
	})
	if held {
		f.do(open("u-member", "b1"))
	}
	armed.Store(true)
	first(f)
	if int(calls.Load()) < n {
		return f, false
	}
	<-ended
	armed.Store(false)
	return f, true
}

// Whenever during the opening of a WebSocket its person is removed or leaves, or
// during that the WebSocket is opened, it doesn't stay open.
func TestNoSocketOutlivesARemovalWithBoardsInMemory(t *testing.T) {
	for _, by := range []string{"u-owner", "u-member"} {
		for _, held := range []bool{false, true} {
			for _, opensFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("by %s, held %t, opens first %t", by, held, opensFirst), func(t *testing.T) {
					t.Parallel()
					for n := 1; ; n++ {
						var conn *websocket.Conn
						connect := func(f *socketFixture) {
							conn, _ = f.dial("u-member")
							if conn == nil {
								return
							}
							// Once the server has decided it sends who is present, or closes.
							if _, _, err := conn.Read(context.Background()); websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
								conn = nil
							}
						}
						remove := func(f *socketFixture) {
							if status := f.do(action{"remove", by, "DELETE", "/boards/b1/members/u-member", ""}); status != 204 {
								t.Errorf("before call %d the removal gets %d", n, status)
							}
						}
						first, second := remove, connect
						if opensFirst {
							first, second = connect, remove
						}
						f, ran := during(t, held, n, first, second)
						if !ran {
							if n == 1 {
								t.Error("nothing was interrupted")
							}
							return
						}
						if conn != nil && !closed(conn) {
							t.Errorf("before call %d, the WebSocket stayed open", n)
						}
						f.waitUntilAbsent("u-member")
						if _, status := f.dial("u-member"); status != http.StatusForbidden {
							t.Errorf("before call %d, another WebSocket gets %d", n, status)
						}
						if status := f.do(presence("u-member", "b1")); status != http.StatusForbidden {
							t.Errorf("before call %d, asking who is present gets %d", n, status)
						}
					}
				})
			}
		}
	}
}

// Memory and the table let the same people in.
func TestWhoOpensASocketWithBoardsInMemory(t *testing.T) {
	stores(t, func(t *testing.T, copies copystore.Store[*boardmemory.Copy]) {
		f := newSocketFixture(t, copies)
		enters := func(when string, want map[string]int) {
			t.Helper()
			for range 2 { // not held, then held
				for user, status := range want {
					if _, got := f.dial(user); got != status {
						t.Errorf("%s, %s gets %d, want %d", when, user, got, status)
					}
				}
			}
		}
		const opened, refused = http.StatusSwitchingProtocols, http.StatusForbidden
		enters("at first", map[string]int{"u-owner": opened, "u-member": opened, "u-outsider": refused})
		f.do(action{"invite", "u-member", "POST", "/boards/b1/invite", `{"email":"u-outsider@example.com"}`})
		enters("once invited", map[string]int{"u-outsider": opened})
		f.do(action{"leave", "u-member", "DELETE", "/boards/b1/members/u-member", ""})
		enters("after leaving", map[string]int{"u-owner": opened, "u-member": refused})
		f.do(action{"invite", "u-owner", "POST", "/boards/b1/invite", `{"email":"u-member@example.com"}`})
		enters("invited again", map[string]int{"u-member": opened})
		f.do(action{"delete", "u-owner", "DELETE", "/boards/b1", ""})
		enters("once the board is deleted", map[string]int{"u-owner": http.StatusNotFound, "u-member": http.StatusNotFound})
	})
}

// present is how u-other is called in the message about who is present that a new
// WebSocket of theirs gets, once they have no other.
func (f *socketFixture) present() string {
	f.waitUntilAbsent("u-other")
	conn, _ := f.dial("u-other")
	if conn == nil {
		return "refused"
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err.Error()
		}
		var message broadcast.Message
		if json.Unmarshal(data, &message); message.Type == broadcast.PresenceChanged {
			for _, person := range message.People {
				if person.ID == "u-other" {
					return person.Name
				}
			}
		}
	}
}

// Whenever during any of these someone renames themselves, all show the new name
// from then on.
func TestARenamingShowsAtOnceWithBoardsInMemory(t *testing.T) {
	rename := func(f *socketFixture) {
		if status := f.do(action{"rename", "u-other", "PUT", "/me", `{"name":"New name"}`}); status != 200 {
			f.t.Errorf("renaming gets %d", status)
		}
	}
	for name, first := range map[string]func(f *socketFixture){
		"opening the board": func(f *socketFixture) { f.do(open("u-member", "b1")) },
		"opening a WebSocket": func(f *socketFixture) {
			if conn, _ := f.dial("u-other"); conn != nil {
				conn.Read(context.Background()) // once the server has decided
				conn.CloseNow()
			}
		},
		"reading one's name": func(f *socketFixture) { f.do(action{"me", "u-other", "GET", "/me", ""}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for n := 1; ; n++ {
				f, ran := during(t, false, n, first, rename)
				if !ran {
					if n == 1 {
						t.Error("nothing was interrupted")
					}
					return
				}
				f.compare("b1", fmt.Sprintf("renaming before call %d", n))
				if got := f.present(); got != "New name" {
					t.Errorf("renamed before call %d, a new WebSocket shows %q", n, got)
				}
			}
		})
	}
}

func TestSocketsAndRemovalsAtOnceWithBoardsInMemory(t *testing.T) {
	f := newSocketFixture(t, newCopies("map"))
	for round := range 15 {
		var all sync.WaitGroup
		conns := make([]*websocket.Conn, 12)
		for i := range conns {
			all.Go(func() { conns[i], _ = f.dial("u-member") })
		}
		all.Go(func() {
			time.Sleep(time.Duration(round) * 300 * time.Microsecond)
			if status := f.do(action{"remove", "u-owner", "DELETE", "/boards/b1/members/u-member", ""}); status != 204 {
				t.Errorf("the removal gets %d", status)
			}
		})
		all.Wait()
		for _, conn := range conns {
			if conn != nil && !closed(conn) {
				t.Errorf("round %d: a WebSocket outlived the removal", round)
			}
		}
		if status := f.do(action{"invite", "u-owner", "POST", "/boards/b1/invite", `{"email":"u-member@example.com"}`}); status/100 != 2 {
			t.Fatalf("inviting again gets %d", status)
		}
	}
}

func TestASocketOfABoardInMemoryAsksTheTableNothing(t *testing.T) {
	f := newSocketFixture(t, newCopies("map"))
	f.do(open("u-member", "b1"))
	before := len(f.fake.Calls())
	f.dial("u-other")
	f.do(presence("u-other", "b1"))
	if calls := f.fake.Calls(); len(calls) != before {
		t.Errorf("made the calls %v", calls[before:])
	}
}
