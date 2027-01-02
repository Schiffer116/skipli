package server

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/boardmemory"
	"github.com/Schiffer116/skipli/api/internal/copystore"
	"github.com/Schiffer116/skipli/api/internal/copystore/copystoretest"
)

// memoryFixture is two routers on one table: kept has boards in memory and does
// every write, and plain shows what the table has.
type memoryFixture struct {
	t           *testing.T
	table       *awsfake.Table
	fake        *awsfake.Server
	kept, plain http.Handler
	broadcasts  *recordedBroadcasts
	tokens      map[string]string

	mu      sync.Mutex
	respond awsfake.Respond // replaces the table's answers
}

var memoryUsers = []string{"u-owner", "u-member", "u-other", "u-outsider"}

// memoryKey signs the tokens of every fixture, as making one takes a while.
var memoryKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func newMemoryFixture(t *testing.T, copies copystore.Store[*boardmemory.Copy]) *memoryFixture {
	return newFixture(t, boardCopies{store: copies})
}

func newFixture(t *testing.T, copies boardCopies) *memoryFixture {
	if os.Getenv("TEST_BOARD_COPIES") != "" {
		t.Skip("chooses its stores itself")
	}
	key := memoryKey()
	f := &memoryFixture{t: t, table: awsfake.NewTable(), broadcasts: &recordedBroadcasts{}, tokens: map[string]string{}}
	for _, user := range memoryUsers {
		f.tokens[user] = signToken(t, key, user)
	}
	f.fake = awsfake.New(t, func(op string, body map[string]any) (int, any) {
		switch op {
		case "AdminCreateUser":
			email := body["Username"].(string)
			return 200, map[string]any{"User": map[string]any{"Attributes": []any{
				map[string]any{"Name": "sub", "Value": strings.TrimSuffix(email, "@example.com")},
				map[string]any{"Name": "email", "Value": email},
			}}}
		case "AdminSetUserPassword":
			return 200, map[string]any{}
		}
		f.mu.Lock()
		respond := f.respond
		f.mu.Unlock()
		if respond != nil {
			return respond(op, body)
		}
		return f.table.Respond(op, body)
	})
	verifier := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, testIssuer, testClientID)
	router := func(copies boardCopies) http.Handler {
		return newRouter(f.fake.DynamoDB(), f.fake.Cognito(), verifier, "us-east-1_test", testClientID, "Skipli",
			func(context.Context, string) bool { return true }, f.broadcasts, f.broadcasts, testDecoder, copies, nil)
	}
	f.kept, f.plain = router(copies), router(boardCopies{})
	return f
}

func (f *memoryFixture) answer(respond awsfake.Respond) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = respond
}

// seed adds a board of u-owner's, shared with u-member and u-other.
func (f *memoryFixture) seed(board string) {
	f.table.Put(item(map[string]any{"PK": board, "SK": "META", "ID": board, "Owner": "u-owner", "Name": "Plans", "Description": "of " + board}))
	for _, id := range memoryUsers[:3] {
		f.table.Put(item(map[string]any{"PK": board, "SK": "MEMBER#" + id, "Member": id, "Email": id + "@example.com", "Order": 1}))
	}
	for c := range 3 {
		card := fmt.Sprint("c", c)
		f.table.Put(item(map[string]any{"PK": board, "SK": "CARD#" + card, "ID": card, "Name": card, "Description": "", "Order": 1000 * (c + 1)}))
		for n := range 3 {
			task := fmt.Sprintf("t%d%d", c, n)
			f.table.Put(item(map[string]any{"PK": board, "SK": "TASK#" + card + "#" + task, "ID": task, "CardID": card, "Name": task, "Description": "text", "Status": "pending", "Order": 1000 * (n + 1)}))
		}
	}
}

type action struct{ name, user, method, path, body string }

func (f *memoryFixture) request(ctx context.Context, router http.Handler, a action) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, a.method, "/api"+a.path, strings.NewReader(a.body))
	req.AddCookie(&http.Cookie{Name: "id_token", Value: f.tokens[a.user]})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func (f *memoryFixture) do(a action) int {
	return f.request(context.Background(), f.kept, a).Code
}

func open(user, board string) action { return action{"open", user, "GET", "/boards/" + board, ""} }

// compressed is what someone who takes gzip is answered, and whether it came so.
func (f *memoryFixture) compressed(router http.Handler, user, board string) string {
	req := httptest.NewRequest("GET", "/api/boards/"+board, nil)
	req.AddCookie(&http.Cookie{Name: "id_token", Value: f.tokens[user]})
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	encoding := rec.Header().Get("Content-Encoding")
	if length := rec.Header().Get("Content-Length"); length != "" && length != fmt.Sprint(rec.Body.Len()) {
		f.t.Errorf("announces %s bytes and sends %d", length, rec.Body.Len())
	}
	var body io.Reader = rec.Body
	if encoding == "gzip" {
		var err error
		if body, err = gzip.NewReader(rec.Body); err != nil {
			f.t.Error(err)
			return ""
		}
	}
	text, err := io.ReadAll(body)
	if err != nil {
		f.t.Error(err)
	}
	return fmt.Sprintln(encoding, rec.Header().Get("Content-Type"), rec.Header().Get("Vary"), string(text))
}

func presence(user, board string) action {
	return action{"presence", user, "GET", "/boards/" + board + "/presence", ""}
}

// list asks for someone's boards.
func list(user string) action { return action{"list", user, "GET", "/boards", ""} }

// shown is all that opening a board answers, for each user, their list of boards,
// and whether they may see who is present.
func (f *memoryFixture) shown(router http.Handler, board string) string {
	var all strings.Builder
	for _, user := range memoryUsers {
		rec := f.request(context.Background(), router, open(user, board))
		fmt.Fprintln(&all, user, rec.Code, rec.Header().Get("ETag"), rec.Body)
		listed := f.request(context.Background(), router, list(user))
		fmt.Fprintln(&all, "list", listed.Code, listed.Body)
	}
	for _, user := range []string{"u-member", "u-outsider"} {
		fmt.Fprintln(&all, "presence", f.request(context.Background(), router, presence(user, board)).Code)
	}
	// Who renames themselves in writes.
	fmt.Fprintln(&all, f.request(context.Background(), router, action{"me", "u-other", "GET", "/me", ""}).Body)
	all.WriteString(f.compressed(router, "u-member", board))
	return all.String()
}

// compare fails if memory shows anything else than the table.
func (f *memoryFixture) compare(board, after string) {
	f.t.Helper()
	if got, want := f.shown(f.kept, board), f.shown(f.plain, board); got != want {
		f.t.Fatalf("after %s memory shows\n%s\nbut the table\n%s", after, got, want)
	}
}

func change(user, board, fields string) action {
	return action{fields, user, "POST", "/boards/" + board + "/changes", `{"boardId":"` + board + `",` + fields + `}`}
}

const (
	newCard = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	newTask = "1b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
)

// writes are all ways to write what opening a board shows.
func writes(board string) []action {
	all := []action{
		{"rename the board", "u-member", "PUT", "/boards/" + board, `{"name":"Renamed"}`},
		{"invite", "u-member", "POST", "/boards/" + board + "/invite", `{"email":"u-outsider@example.com"}`},
		{"remove a member", "u-owner", "DELETE", "/boards/" + board + "/members/u-other", ""},
		{"delete the board", "u-owner", "DELETE", "/boards/" + board, ""},
		{"rename oneself", "u-other", "PUT", "/me", `{"name":"Someone else"}`},
	}
	for _, fields := range []string{
		`"type":"createCard","cardId":"` + newCard + `","name":"New","createdAt":""`,
		`"type":"updateCard","cardId":"c1","name":"Edited"`,
		`"type":"deleteCard","cardId":"c1"`,
		`"type":"moveCard","cardId":"c2","afterId":"c0"`,
		`"type":"createTask","cardId":"c1","taskId":"` + newTask + `","name":"New"`,
		`"type":"updateTask","cardId":"c1","taskId":"t11","status":"done","description":"edited"`,
		`"type":"deleteTask","cardId":"c1","taskId":"t11"`,
		`"type":"moveTask","cardId":"c1","taskId":"t11","newCardId":"c0","beforeId":"t00"`,
		`"type":"moveTask","cardId":"c1","taskId":"t11","newCardId":"c1","afterId":"t10"`,
		`"type":"cleanUp","taskIds":["t00","t11","t22"]`,
	} {
		all = append(all, change("u-member", board, fields))
	}
	return all
}

// placings are all ways to write what only someone's own list of boards shows.
func placings(board string) []action {
	return []action{
		{"place the board", "u-member", "PUT", "/boards/order", `{"boardIds":["` + board + `"]}`},
		{"mark the board", "u-member", "PUT", "/boards/" + board + "/favorite", `{"favorite":true}`},
		{"unmark the board", "u-member", "PUT", "/boards/" + board + "/favorite", `{"favorite":false}`},
		{"place the favorite", "u-member", "PUT", "/boards/favorites/order", `{"boardIds":["` + board + `"]}`},
	}
}

// whenMarked is where a list has the time at which a board became a favorite.
var whenMarked = regexp.MustCompile(`"favoriteOrder":[0-9]{9,}`)

// stores are the kinds of store that the tests here run with.
func stores(t *testing.T, run func(t *testing.T, copies copystore.Store[*boardmemory.Copy])) {
	for _, kind := range []string{"map", "serialized", "unreliable"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			run(t, newCopies(kind))
		})
	}
	t.Run("map with room for one board", func(t *testing.T) {
		t.Parallel()
		run(t, copystore.NewMap(16_000, (*boardmemory.Copy).Size))
	})
}

func TestBoardsInMemoryShowWhatTheTableHas(t *testing.T) {
	stores(t, func(t *testing.T, copies copystore.Store[*boardmemory.Copy]) {
		seed := mathrand.Uint64()
		t.Logf("seed %d", seed)
		random := mathrand.New(mathrand.NewPCG(seed, 0))
		pick := func(from ...string) string { return from[random.IntN(len(from))] }
		f := newMemoryFixture(t, copies)
		boards := []string{"b1", "b2", "b3"}
		for _, board := range boards {
			f.seed(board)
		}
		card := func() string { return pick("c0", "c1", "c2", newCard, "gone") }
		task := func() string { return pick("t00", "t01", "t02", "t10", "t11", "t12", "t20", "t21", newTask, "gone") }
		neighbour := func(id string) string {
			if random.IntN(3) == 0 {
				return "null"
			}
			return `"` + id + `"`
		}
		text := func() string { return pick("one", "two", `a \"quote\" <b>`, "tiếng Việt", "") }
		outcomes := map[int]int{}
		for step := range 400 {
			board, user := pick(boards...), pick("u-owner", "u-member", "u-member", "u-member", "u-other", "u-outsider")
			a := change(user, board, pick(
				fmt.Sprintf(`"type":"createCard","cardId":"%s","name":"%s","createdAt":""`, newCard, text()),
				fmt.Sprintf(`"type":"updateCard","cardId":"%s","name":"%s"`, card(), text()),
				fmt.Sprintf(`"type":"moveCard","cardId":"%s","beforeId":%s,"afterId":%s`, card(), neighbour(card()), neighbour(card())),
				fmt.Sprintf(`"type":"createTask","cardId":"%s","taskId":"%s","name":"%s"`, card(), newTask, text()),
				fmt.Sprintf(`"type":"updateTask","cardId":"%s","taskId":"%s","description":"%s"`, card(), task(), text()),
				fmt.Sprintf(`"type":"updateTask","cardId":"%s","taskId":"%s","status":"%s"`, card(), task(), pick("pending", "done")),
				fmt.Sprintf(`"type":"moveTask","cardId":"%s","taskId":"%s","newCardId":"%s","beforeId":%s,"afterId":%s`, card(), task(), card(), neighbour(task()), neighbour(task())),
				fmt.Sprintf(`"type":"deleteTask","cardId":"%s","taskId":"%s"`, card(), task()),
				fmt.Sprintf(`"type":"cleanUp","taskIds":["%s"]`, task()),
				`"type":"nonsense"`,
			))
			switch random.IntN(30) {
			case 0:
				a = change(user, board, `"type":"deleteCard","cardId":"`+card()+`"`)
			case 1, 2:
				a = action{"rename the board", user, "PUT", "/boards/" + board, `{"name":"` + text() + `"}`}
			case 3, 4, 5:
				a = action{"invite", user, "POST", "/boards/" + board + "/invite", `{"email":"` + pick(memoryUsers...) + `@example.com"}`}
			case 6, 7:
				member := pick(memoryUsers...)
				a = action{"remove " + member, pick("u-owner", member), "DELETE", "/boards/" + board + "/members/" + member, ""}
			case 8:
				a = action{"rename oneself", user, "PUT", "/me", `{"name":"` + pick("A", "B", "C") + `"}`}
			case 9:
				placed := placings(board)
				a = placed[random.IntN(len(placed))]
				a.user = user
			case 10:
				if f.do(action{"delete", "u-owner", "DELETE", "/boards/" + board, ""}) == 204 {
					f.compare(board, "deleting it")
					f.seed(board) // as if made again
					// Nobody told memory of the new memberships.
					for _, member := range memoryUsers[:3] {
						f.do(action{"place", member, "PUT", "/boards/order", `{"boardIds":["` + board + `"]}`})
					}
				}
			}
			outcomes[f.do(a)]++
			f.compare(board, fmt.Sprintf("%s by %s", a.name, a.user))
			if a.path == "/me" || step%20 == 0 {
				for _, board := range boards {
					f.compare(board, fmt.Sprintf("%s by %s", a.name, a.user))
				}
			}
		}
		for _, status := range []int{204, 403, 404} {
			if outcomes[status] < 10 {
				t.Errorf("only %d answers of %d: %v", outcomes[status], status, outcomes)
			}
		}
	})
}

// Whichever call to the table fails, whether or not it had its effect, memory
// shows what the table has, and sending the write again completes it.
func TestAnyCallMayFailWithBoardsInMemory(t *testing.T) {
	for i, a := range append(writes("b1"), placings("b1")...) {
		complete := newMemoryFixture(t, nil)
		complete.seed("b1")
		if status := complete.do(a); status/100 != 2 {
			t.Fatalf("%s gets %d", a.name, status)
		}
		want := complete.shown(complete.plain, "b1")
		for _, written := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d %s, written %t", i, a.name, written), func(t *testing.T) {
				t.Parallel()
				for call := 1; ; call++ {
					f := newMemoryFixture(t, newCopies("map"))
					f.seed("b1")
					f.do(open("u-member", "b1")) // now held
					var calls atomic.Int64
					f.answer(func(op string, body map[string]any) (int, any) {
						if int(calls.Add(1)) != call {
							return f.table.Respond(op, body)
						}
						if written {
							f.table.Respond(op, body)
						}
						return 500, map[string]any{"__type": "InternalServerError"}
					})
					first := f.do(a)
					f.answer(nil)
					if int(calls.Load()) < call {
						if call == 1 {
							t.Error("made no call")
						}
						return
					}
					f.compare("b1", fmt.Sprintf("failing call %d", call))
					second := f.do(a)
					f.compare("b1", fmt.Sprintf("failing call %d and sending it again", call))
					if first/100 == 2 || first >= 500 && second < 500 {
						if got := f.shown(f.kept, "b1"); whenMarked.ReplaceAllString(got, "") != whenMarked.ReplaceAllString(want, "") {
							t.Errorf("failing call %d gets %d, then %d, and leaves\n%s\nwant\n%s", call, first, second, got, want)
						}
						continue
					}
					t.Errorf("failing call %d gets %d, then %d", call, first, second)
				}
			})
		}
	}
}

// A write that got no answer may reach the table after the board was opened again.
func TestAWriteThatArrivesLateIsShown(t *testing.T) {
	for _, a := range writes("b1") {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			f := newMemoryFixture(t, newCopies("map"))
			f.seed("b1")
			f.do(open("u-member", "b1"))
			var late func()
			f.answer(func(op string, body map[string]any) (int, any) {
				if late == nil && op != "GetItem" && op != "Query" && op != "BatchGetItem" {
					late = func() { f.table.Respond(op, body) }
					return 500, map[string]any{"__type": "InternalServerError"}
				}
				return f.table.Respond(op, body)
			})
			if status := f.do(a); status < 500 {
				t.Fatalf("gets %d", status)
			}
			f.answer(nil)
			f.compare("b1", "a write without an answer")
			late()
			f.compare("b1", "that write arrived")
		})
	}
}

// The Notes say how a board may have come to hold a task twice. The table changes the
// one in the card that the change names.
func TestATaskHeldTwiceIsShownAsTheTableHasIt(t *testing.T) {
	for _, fields := range []string{`"type":"updateTask","status":"done","name":"edited"`, `"type":"deleteTask"`, `"type":"moveTask","newCardId":"c1"`, `"type":"cleanUp","taskIds":["t00"]`} {
		for _, named := range []string{"c0", "c2"} {
			a := change("u-member", "b1", fields+`,"cardId":"`+named+`","taskId":"t00"`)
			after := func(copies copystore.Store[*boardmemory.Copy]) string {
				f := newMemoryFixture(t, copies)
				f.seed("b1")
				f.table.Put(item(map[string]any{"PK": "b1", "SK": "TASK#c2#t00", "ID": "t00", "CardID": "c2", "Name": "again", "Description": "", "Status": "done", "Order": 9000}))
				f.do(open("u-member", "b1"))
				if status := f.do(a); status != 204 {
					t.Errorf("%s gets %d", a.name, status)
				}
				f.compare("b1", a.name)
				return f.request(context.Background(), f.plain, open("u-member", "b1")).Body.String()
			}
			if got, want := after(newCopies("map")), after(nil); got != want {
				t.Errorf("%s with the board in memory leaves\n%s\nwithout\n%s", a.name, got, want)
			}
		}
	}
}

// Memory says which card a task is in. Should it ever be wrong, the task is looked
// for, and neither left as it was nor made a second time.
func TestAnEditFindsATaskThatIsNotWhereMemoryHasIt(t *testing.T) {
	for _, fields := range []string{`"type":"updateTask","status":"done"`, `"type":"deleteTask"`} {
		f := newMemoryFixture(t, newCopies("map"))
		f.seed("b1")
		f.do(open("u-member", "b1"))
		f.table.Respond("DeleteItem", map[string]any{"TableName": "Skipli", "Key": item(map[string]any{"PK": "b1", "SK": "TASK#c1#t11"})})
		f.table.Put(item(map[string]any{"PK": "b1", "SK": "TASK#c2#t11", "ID": "t11", "CardID": "c2", "Name": "moved", "Description": "", "Status": "pending", "Order": 9000}))
		a := change("u-member", "b1", fields+`,"cardId":"c1","taskId":"t11"`)
		if status := f.do(a); status != 204 {
			t.Errorf("%s gets %d", a.name, status)
		}
		shown := f.request(context.Background(), f.plain, open("u-member", "b1")).Body.String()
		if deleted := strings.Contains(fields, "delete"); strings.Contains(shown, `"t11"`) == deleted || !deleted && !strings.Contains(shown, `"status":"done"`) {
			t.Errorf("after %s the table has %s", a.name, shown)
		}
	}
}

func TestMadeUpIDsLeaveTheBoardsInMemory(t *testing.T) {
	copies := copystore.NewMap(1<<20, (*boardmemory.Copy).Size)
	f := newMemoryFixture(t, copies)
	f.seed("b1")
	f.do(open("u-member", "b1"))
	before := copies.Bytes()
	for n := range 30 {
		for _, a := range []action{open("u-outsider", strings.Repeat("x", 100_000)+fmt.Sprint(n)), presence("u-outsider", strings.Repeat("y", 2_049)+fmt.Sprint(n))} {
			if status := f.do(a); status < 400 {
				t.Errorf("gets %d", status)
			}
		}
	}
	if after := copies.Bytes(); after != before {
		t.Errorf("holds %d bytes, before %d", after, before)
	}
}

// A long answer is still long enough to compress once it is compressed.
func TestALongBoardInMemoryIsCompressedOnce(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	var description strings.Builder
	for range 200 {
		fmt.Fprintf(&description, "%016x", mathrand.Uint64())
	}
	f.table.Put(item(map[string]any{"PK": "b1", "SK": "CARD#c9", "ID": "c9", "Name": "c9", "Description": description.String(), "Order": 9000}))
	f.compare("b1", "loading a long board")
}

// A store that fails may hold a board from before an edit. It must not be shown
// once the store works again.
func TestAStoreThatFailedShowsNothingOld(t *testing.T) {
	for _, a := range writes("b1") {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			copies := copystoretest.NewSerialized[*boardmemory.Copy]()
			f := newMemoryFixture(t, copies)
			f.seed("b1")
			f.do(open("u-member", "b1"))
			copies.SetFault(func(operation string) copystoretest.Fault {
				if operation == "Get" { // so that the edit finds the board held
					return copystoretest.Fault{}
				}
				return copystoretest.Fault{Before: errors.New("no connection")}
			})
			if status := f.do(a); status/100 != 2 {
				t.Fatalf("gets %d", status)
			}
			f.compare("b1", "a write while the store fails")
			copies.SetFault(nil)
			f.compare("b1", "the store works again")
			f.compare("b1", "opening it once more")
		})
	}
}

// Whenever a removal comes, the person removed can do nothing after it.
func TestARemovalEndsAccessToABoardInMemory(t *testing.T) {
	requests := append(writes("b1"), open("u-member", "b1"), presence("u-member", "b1"))
	requests = slices.DeleteFunc(requests, func(a action) bool { return a.user != "u-member" })
	removal := action{"remove", "u-owner", "DELETE", "/boards/b1/members/u-member", ""}
	for _, a := range requests {
		for _, held := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, held %t", a.name, held), func(t *testing.T) {
				t.Parallel()
				for call := 1; ; call++ {
					f := newMemoryFixture(t, newCopies("map"))
					f.seed("b1")
					if held {
						f.do(open("u-member", "b1"))
					}
					var calls atomic.Int64
					removed := make(chan int, 1)
					f.answer(func(op string, body map[string]any) (int, any) {
						if int(calls.Add(1)) == call {
							done := make(chan struct{})
							go func() {
								removed <- f.do(removal)
								close(done)
							}()
							select {
							case <-done:
							case <-time.After(interruption): // it waits for this request
							}
						}
						return f.table.Respond(op, body)
					})
					f.do(a)
					if int(calls.Load()) < call {
						return
					}
					if status := <-removed; status != 204 {
						t.Fatalf("before call %d the removal gets %d", call, status)
					}
					f.answer(nil)
					for _, next := range requests {
						if status := f.do(next); status != 403 {
							t.Errorf("removed before call %d of it, %s gets %d", call, next.name, status)
						}
					}
					f.compare("b1", "the removal")
				}
			})
		}
	}
}

func TestManyAtOnceWithBoardsInMemory(t *testing.T) {
	stores(t, func(t *testing.T, copies copystore.Store[*boardmemory.Copy]) {
		f := newMemoryFixture(t, copies)
		boards := []string{"b1", "b2", "b3"}
		for _, board := range boards {
			f.seed(board)
		}
		var editing, reading sync.WaitGroup
		done := make(chan struct{})
		for writer := range 18 {
			editing.Go(func() {
				board, task := boards[writer%3], fmt.Sprintf("t%d%d", writer/3%3, writer/9)
				user := memoryUsers[writer%3]
				for n := range 12 {
					text := fmt.Sprintf("writer %d edit %d.", writer, n)
					edit := change(user, board, fmt.Sprintf(`"type":"updateTask","cardId":"c%d","taskId":"%s","description":"%s"`, writer/3%3, task, text))
					status := f.do(edit)
					// On a computer this busy one may wait in vain for its turn. The
					// app sends it again.
					for again := 0; status == http.StatusServiceUnavailable && again < 3; again++ {
						status = f.do(edit)
					}
					if status != 204 {
						t.Errorf("an edit gets %d", status)
						return
					}
					for name, router := range map[string]http.Handler{"memory": f.kept, "the table": f.plain} {
						if body := f.request(context.Background(), router, open(user, board)).Body.String(); !strings.Contains(body, text) {
							t.Errorf("%s does not show %q right after it was saved", name, text)
						}
					}
				}
			})
		}
		// No copy may go back in time for one reader.
		edits := regexp.MustCompile(`writer (\d+) edit (\d+)\.`)
		for reader := range 30 {
			reading.Go(func() {
				latest := map[string]int{}
				for {
					select {
					case <-done:
						return
					default:
					}
					body := f.request(context.Background(), f.kept, open("u-member", boards[reader%3])).Body.String()
					for _, found := range edits.FindAllStringSubmatch(body, -1) {
						var n int
						fmt.Sscan(found[2], &n)
						// While the store fails an open reads the table, which may
						// have an edit that the writer hasn't been told of. The next
						// may find the copy from before it once more.
						if n < latest[found[1]] && !strings.HasSuffix(t.Name(), "unreliable") {
							t.Errorf("shows edit %d of writer %s after edit %d", n, found[1], latest[found[1]])
							return
						}
						latest[found[1]] = n
					}
				}
			})
		}
		editing.Wait()
		close(done)
		reading.Wait()
		for _, board := range boards {
			f.compare(board, "all edits")
		}
	})
}

// A save goes on after the browser has gone, and is told to the others.
func TestASaveOutlivesItsRequest(t *testing.T) {
	for _, kind := range []string{"", "map"} {
		for _, a := range writes("b1") {
			if a.path == "/me" {
				continue
			}
			t.Run(kind+" "+a.name, func(t *testing.T) {
				t.Parallel()
				f := newMemoryFixture(t, newCopies(kind))
				f.seed("b1")
				f.do(open("u-member", "b1"))
				before := f.table.Items()
				ctx, leave := context.WithCancel(context.Background())
				defer leave()
				f.answer(func(op string, body map[string]any) (int, any) {
					if op != "GetItem" && op != "Query" && op != "BatchGetItem" {
						leave()
						time.Sleep(20 * time.Millisecond) // the client has heard of it
					}
					return f.table.Respond(op, body)
				})
				if status := f.request(ctx, f.kept, a).Code; status/100 != 2 {
					t.Errorf("gets %d", status)
				}
				f.answer(nil)
				if sameItems(before, f.table.Items()) {
					t.Error("nothing was saved")
				}
				if sent := f.broadcasts.take(); len(sent) == 0 && a.name != "invite" {
					t.Error("nobody was told")
				}
				f.compare("b1", "a save whose browser has gone")
			})
		}
	}
}

func TestUnitsWithBoardsInMemory(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	edit := change("u-member", "b1", `"type":"updateTask","cardId":"c1","taskId":"t11","description":"edited"`)
	for _, step := range []struct {
		name        string
		do          action
		read, write float64
	}{
		{"the first open", open("u-member", "b1"), 1 + 3, 0}, // the board, and three names, consistently
		{"the next open", open("u-other", "b1"), 0, 0},
		{"who is present", presence("u-other", "b1"), 0, 0},
		{"one's own name", action{"me", "u-other", "GET", "/me", ""}, 0, 0},
		{"an outsider's open", open("u-outsider", "b1"), 0, 0},
		{"an edit", edit, 0, 1},
		{"an edit of a task that was in another card then", change("u-member", "b1", `"type":"updateTask","cardId":"c0","taskId":"t11","status":"done"`), 0, 1},
		{"a deletion", change("u-member", "b1", `"type":"deleteTask","cardId":"c1","taskId":"t12"`), 0, 1},
		{"an open after it", open("u-member", "b1"), 0, 0},
		{"a new name", action{"rename", "u-other", "PUT", "/me", `{"name":"New"}`}, 0, 1},
		{"an open after that", open("u-member", "b1"), 1, 0},
	} {
		read, write := f.table.Units()
		f.do(step.do)
		readAfter, writeAfter := f.table.Units()
		if read, write = readAfter-read, writeAfter-write; read != step.read || write != step.write {
			t.Errorf("%s used %v read and %v write units, want %v and %v", step.name, read, write, step.read, step.write)
		}
	}
}

// Every route that writes has to be listed here with what it does to boards in
// memory: a forgotten one would leave old boards there.
func TestEveryWritingRouteIsKnownToTheMemory(t *testing.T) {
	const (
		changes = "goes through boardmemory.Memory.Change"
		alone   = "writes in boardmemory.Memory.Exclusive"
		none    = "writes nothing that opening a board shows"
		names   = "writes a name through profile.Store.save"
	)
	known := map[string]string{
		"POST /boards/{boardId}/changes":         changes,
		"POST /boards":                           alone,
		"PUT /boards/{id}":                       alone,
		"DELETE /boards/{id}":                    alone,
		"POST /boards/{id}/invite":               alone,
		"DELETE /boards/{id}/members/{memberId}": alone,
		"PUT /boards/order":                      none,
		"PUT /boards/favorites/order":            none,
		"PUT /boards/{id}/favorite":              none,
		"PUT /me":                                names,
	}
	route := regexp.MustCompile(`"((?:POST|PUT|PATCH|DELETE) /[^"]*)"`)
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || slices.Contains([]string{"cli", "workload", "profiling"}, filepath.Base(filepath.Dir(file))) {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range route.FindAllStringSubmatch(string(source), -1) {
			found[match[1]] = true
			if known[match[1]] == "" && !strings.HasPrefix(match[1], "POST /auth/") {
				t.Errorf("%s has the route %q: what does it do to boards in memory?", file, match[1])
			}
		}
	}
	for name := range known {
		if !found[name] {
			t.Errorf("there is no route %q any more", name)
		}
	}
}

// Read out of date, a card could be placed in the table elsewhere than in memory,
// and a board from before a write be kept.
func TestBoardsInMemoryComeFromConsistentReads(t *testing.T) {
	for _, a := range append(writes("b1"), open("u-member", "b1")) {
		if !strings.HasSuffix(a.path, "/changes") && a.method != "GET" {
			continue
		}
		f := newMemoryFixture(t, newCopies("map"))
		f.seed("b1")
		f.do(a)
		for _, call := range f.fake.Calls("GetItem", "Query", "BatchGetItem") {
			asked := call.Body
			if call.Op == "BatchGetItem" {
				asked = asked["RequestItems"].(map[string]any)["Skipli"].(map[string]any)
			}
			if asked["ConsistentRead"] != true {
				t.Errorf("%s reads what may be out of date: %s %v", a.name, call.Op, call.Body)
			}
		}
	}
}

// Cards that share an order are shown by their ids, so one moved between them may
// not end up there. Only the table knows.
func TestAMoveAmongEqualOrdersIsShownAsTheTableHasIt(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	for _, card := range []string{"c0", "c1"} {
		f.table.Put(item(map[string]any{"PK": "b1", "SK": "CARD#" + card, "ID": card, "Name": card, "Description": "", "Order": 1000}))
	}
	f.do(open("u-member", "b1"))
	if status := f.do(change("u-member", "b1", `"type":"moveCard","cardId":"c2","beforeId":"c0","afterId":"c1"`)); status != 204 {
		t.Fatalf("gets %d", status)
	}
	f.compare("b1", "the move")
}

// Nothing else may write to the table, but if something does, the next edit that
// meets it ends the old copy.
func TestAForeignWriteIsNoticedByAnEditThatMeetsIt(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	f.do(open("u-member", "b1"))
	f.table.Respond("DeleteItem", map[string]any{"Key": item(map[string]any{"PK": "b1", "SK": "TASK#c1#t11"})})
	if status := f.do(change("u-member", "b1", `"type":"updateTask","cardId":"c1","taskId":"t11","status":"done"`)); status != 404 {
		t.Errorf("gets %d, want 404", status)
	}
	f.compare("b1", "an edit of a task that is gone")
}

// AWS repeats in an error what it complains about, such as an address.
func TestFailuresWithBoardsInMemoryAreLoggedWithoutTheirText(t *testing.T) {
	copies := copystoretest.NewSerialized[*boardmemory.Copy]()
	f := newMemoryFixture(t, copies)
	f.seed("b1")
	lines := collectLog(t)
	refuse := func(failing string) {
		f.answer(func(op string, body map[string]any) (int, any) {
			if op == failing {
				return 400, map[string]any{"__type": "ValidationException", "message": "SECRET"}
			}
			return f.table.Respond(op, body)
		})
	}
	edit := change("u-member", "b1", `"type":"updateCard","cardId":"c1","name":"SECRET"`)
	for _, c := range []struct {
		message, failing string
		prepare          func()
	}{
		{"failed to check membership", "GetItem", func() {
			copies.Drop(t.Context(), "b1", time.Minute) // or the copy would tell
		}},
		{"failed to apply change", "UpdateItem", func() {}},
		{"failed to drop a board from memory, reading the table for it", "", func() {
			copies.SetFault(func(string) copystoretest.Fault { return copystoretest.Fault{Before: errors.New("SECRET")} })
		}},
	} {
		refuse(c.failing)
		c.prepare()
		f.do(edit)
		found := false
		for _, line := range lines.take(t, "") {
			if strings.Contains(fmt.Sprint(line), "SECRET") {
				t.Errorf("logged %v", line)
			}
			if line["msg"] == c.message {
				found = line["error"] != nil && line["request_id"] != nil
			}
		}
		if !found {
			t.Errorf("want %q logged with the kind of the error and the request's id", c.message)
		}
	}
}
