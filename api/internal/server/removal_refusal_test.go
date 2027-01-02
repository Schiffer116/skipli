package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/realtime"
)

// gatewayRemoval is removalFixture with the real realtime handler, and u-member's
// WebSockets s1 and s2 and the owner's s3 open on a stand-in for API Gateway.
type gatewayRemoval struct {
	*removalFixture
	mu   sync.Mutex
	open []string
	// refuses says whether the table refuses a call made after the membership is
	// gone, by its number from 1.
	refuses func(call int, op string) bool
	// closes says whether API Gateway closes connections.
	closes bool
	calls  int
	// hangs says which calls are answered only once hung is closed.
	hangs func(op string, body map[string]any) bool
	hung  chan struct{}
	// forbids says whether the write of the membership is refused, and loses
	// whether its answer is lost after it took effect.
	forbids, loses bool
	// keepIn makes the router again with boards kept in a store.
	keepIn func(copystore.Store[*boardmemory.Copy])
}

func newGatewayRemoval(t *testing.T) *gatewayRemoval {
	g := &gatewayRemoval{removalFixture: newRemovalFixture(t), open: []string{"s1", "s2", "s3"}, closes: true}
	g.refuses = func(int, string) bool { return false }
	for id, user := range map[string]string{"s1": "u-member", "s2": "u-member", "s3": "u-owner"} {
		g.table.Put(item(map[string]any{"PK": "CONNS#b1", "SK": id, "UserID": user, "UserName": user, "Email": ""}))
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		switch {
		case !slices.Contains(g.open, id):
			w.Header().Set("X-Amzn-ErrorType", "GoneException")
			w.WriteHeader(http.StatusGone)
		case req.Method == http.MethodDelete && !g.closes:
			w.WriteHeader(http.StatusForbidden)
		case req.Method == http.MethodDelete:
			g.open = slices.DeleteFunc(g.open, func(open string) bool { return open == id })
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(gateway.Close)

	respond := func(op string, body map[string]any) (int, any) {
		g.mu.Lock()
		refused := false
		if !slices.Contains(g.keys(), "MEMBER#u-member") {
			g.calls++
			refused = g.refuses(g.calls, op)
		}
		transaction := op == "TransactWriteItems"
		refused = refused || transaction && g.forbids
		loses := transaction && g.loses
		g.mu.Unlock()
		if loses {
			g.table.Respond(op, body)
			return 500, map[string]any{"__type": "InternalServerError"}
		}
		if g.hangs != nil && g.hangs(op, body) {
			<-g.hung
		}
		if refused {
			return 400, map[string]any{"__type": "ThrottlingException", "message": "Throughput exceeds the maximum"}
		}
		return g.table.Respond(op, body)
	}
	fake := awsfake.New(t, respond)
	cfg := aws.Config{Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, RetryMaxAttempts: 1}
	rt := realtime.NewHandler(cfg, fake.DynamoDB(), "Skipli", gateway.URL, g.tokens)
	g.keepIn = func(copies copystore.Store[*boardmemory.Copy]) {
		g.router = newRouter(fake.DynamoDB(), fake.Cognito(), g.tokens, "us-east-1_test", testClientID, "Skipli", nil, rt, rt, testDecoder, copies, nil)
	}
	g.keepIn(testCopies())
	return g
}

// left are the WebSockets still open.
func (g *gatewayRemoval) left() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.open)
}

func (g *gatewayRemoval) set(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

var onlyTheOwners = []string{"s3"}

// Whichever calls the table refuses once the membership is gone, a removal that
// answers success has closed the person's WebSockets, and one that doesn't can be
// repeated.
func TestRemovalWhileTheTableRefusesCalls(t *testing.T) {
	for _, who := range []string{"u-owner", "u-member"} {
		for first := 1; first <= 5; first++ {
			for name, last := range map[string]int{"one call": first, "every call": 1 << 30} {
				t.Run(fmt.Sprintf("%s removes, %s from %d refused", who, name, first), func(t *testing.T) {
					t.Parallel()
					g := newGatewayRemoval(t)
					g.refuses = func(call int, _ string) bool { return call >= first && call <= last }
					got := g.removeWithin(900*time.Millisecond, who, "u-member")
					if left := g.left(); got == 204 && !slices.Equal(left, onlyTheOwners) {
						t.Errorf("answered 204 with %v open", left)
					}
					if last == first && got != 204 {
						t.Errorf("got %d although only one call was refused", got)
					}
					g.set(func() { g.refuses = func(int, string) bool { return false } })
					if got := g.remove(who, "u-member"); got != 204 {
						t.Errorf("repeated, got %d, want 204", got)
					}
					if left := g.left(); !slices.Equal(left, onlyTheOwners) {
						t.Errorf("repeated, left %v open, want %v", left, onlyTheOwners)
					}
				})
			}
		}
	}
}

// Closing needs only to read who is connected.
func TestRemovalClosesAlthoughTheTableRefusesEveryWrite(t *testing.T) {
	g := newGatewayRemoval(t)
	g.refuses = func(_ int, op string) bool { return op == "DeleteItem" }
	if got := g.removeWithin(3*time.Second, "u-owner", "u-member"); got != 204 {
		t.Errorf("got %d, want 204", got)
	}
	if left := g.left(); !slices.Equal(left, onlyTheOwners) {
		t.Errorf("left %v open, want %v", left, onlyTheOwners)
	}
}

// Telling the others is best-effort, so it may not cost the answer.
func TestRemovalAnswersInTimeAlthoughTellingTheOthersHangs(t *testing.T) {
	g := newGatewayRemoval(t)
	hung := make(chan struct{})
	g.hangs = func(op string, body map[string]any) bool { return op == "Query" && body["ConsistentRead"] != true }
	g.hung = hung
	t.Cleanup(func() { close(hung) })
	if got := g.removeWithin(900*time.Millisecond, "u-owner", "u-member"); got != 204 {
		t.Errorf("got %d, want 204", got)
	}
}

func TestRemovalThatAPIGatewayRefusesCanBeRepeated(t *testing.T) {
	g := newGatewayRemoval(t)
	g.closes = false
	if got := g.removeWithin(900*time.Millisecond, "u-owner", "u-member"); got != 500 {
		t.Errorf("got %d, want 500", got)
	}
	g.set(func() { g.closes = true })
	if got := g.remove("u-owner", "u-member"); got != 204 {
		t.Errorf("repeated, got %d, want 204", got)
	}
	if left := g.left(); !slices.Equal(left, onlyTheOwners) {
		t.Errorf("repeated, left %v open, want %v", left, onlyTheOwners)
	}
}

// The write of the membership too, which others of the same board may wait for.
func TestRemovalAnswersInTimeAlthoughItsWriteHangs(t *testing.T) {
	g := newGatewayRemoval(t)
	hung := make(chan struct{})
	g.hangs = func(op string, _ map[string]any) bool { return op == "TransactWriteItems" }
	g.hung = hung
	t.Cleanup(func() { close(hung) })
	if got := g.removeWithin(900*time.Millisecond, "u-owner", "u-member"); got != 500 {
		t.Errorf("got %d, want 500", got)
	}
}

// A board held from before the removal must not let the person in, whatever part of
// the removal failed.
func TestRemovalWithTheBoardInMemory(t *testing.T) {
	for _, c := range []struct {
		name string
		// fails prepares the first attempt, which is answered with want.
		fails func(g *gatewayRemoval)
		want  int
		// ends says whether the first attempt ends the membership.
		ends bool
	}{
		{"the table refuses every write after it", func(g *gatewayRemoval) {
			g.refuses = func(_ int, op string) bool { return op != "GetItem" && op != "Query" && op != "BatchGetItem" }
		}, 204, true},
		{"the WebSockets can't be closed", func(g *gatewayRemoval) { g.closes = false }, 500, true},
		{"the answer of its write is lost", func(g *gatewayRemoval) { g.loses = true }, 500, true},
		{"its write is refused", func(g *gatewayRemoval) { g.forbids = true }, 500, false},
	} {
		for _, kind := range []string{"", "map", "serialized"} {
			t.Run(c.name+", copies: "+kind, func(t *testing.T) {
				t.Parallel()
				g := newGatewayRemoval(t)
				g.keepIn(newCopies(kind))
				enters := func(when string, want bool) {
					t.Helper()
					for _, r := range []struct {
						method, path, body string
						member             int
					}{
						{"GET", "/api/boards/b1", "", 200},
						{"GET", "/api/boards/b1/presence", "", 200},
						{"POST", "/api/boards/b1/changes", `{"type":"updateCard","boardId":"b1","cardId":"c1","name":"x"}`, 204},
					} {
						expected := 403
						if want {
							expected = r.member
						}
						if got := g.request("u-member", r.method, r.path, r.body).Code; got != expected {
							t.Errorf("%s, %s %s gets %d, want %d", when, r.method, r.path, got, expected)
						}
					}
				}
				enters("before", true)
				g.set(func() { c.fails(g) })
				if got := g.removeWithin(900*time.Millisecond, "u-owner", "u-member"); got != c.want {
					t.Errorf("got %d, want %d", got, c.want)
				}
				if left := g.left(); c.want == 204 && !slices.Equal(left, onlyTheOwners) {
					t.Errorf("left %v open, want %v", left, onlyTheOwners)
				}
				enters("after the first attempt", !c.ends)
				g.set(func() {
					g.refuses, g.closes = func(int, string) bool { return false }, true
					g.loses, g.forbids = false, false
				})
				if got := g.remove("u-owner", "u-member"); got != 204 {
					t.Errorf("repeated, got %d, want 204", got)
				}
				if left := g.left(); !slices.Equal(left, onlyTheOwners) {
					t.Errorf("repeated, left %v open, want %v", left, onlyTheOwners)
				}
				enters("repeated", false)
			})
		}
	}
}
