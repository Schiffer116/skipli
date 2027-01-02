package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

func (f *memoryFixture) compareLists(after string) {
	f.t.Helper()
	for _, user := range memoryUsers {
		got, want := f.request(context.Background(), f.kept, list(user)), f.request(context.Background(), f.plain, list(user))
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			f.t.Fatalf("after %s memory lists for %s\n%d %s\nbut the table\n%d %s", after, user, got.Code, got.Body, want.Code, want.Body)
		}
	}
}

// Lists that were held before a write show it afterwards, each from a list held
// anew: inviting keeps lists out for a while, which would hide a mistake.
func TestListsInMemoryShowWhatTheTableHas(t *testing.T) {
	for n, kind := range []string{"map", "map", "serialized", "unreliable"} {
		held := n > 0
		t.Run(fmt.Sprint(kind, " ", held), func(t *testing.T) {
			for _, a := range append(append(writes("b2"), placings("b2")...),
				action{"create a board", "u-member", "POST", "/boards", `{"name":"A new one","description":"text"}`},
				action{"place the boards", "u-member", "PUT", "/boards/order", `{"boardIds":["b3","b1","b2"]}`},
				action{"leave", "u-other", "DELETE", "/boards/b2/members/u-other", ""},
				action{"place a board of others", "u-outsider", "PUT", "/boards/order", `{"boardIds":["b1"]}`},
			) {
				f := newMemoryFixture(t, newCopies(kind))
				for _, board := range []string{"b1", "b2", "b3"} {
					f.seed(board)
				}
				// Left behind by a deletion that was cut short.
				f.table.Put(item(map[string]any{"PK": "b2", "SK": "TASK#gone#t9", "ID": "t9", "CardID": "gone", "Name": "", "Description": "", "Status": "done", "Order": 1}))
				f.do(change("u-member", "b1", `"type":"updateTask","cardId":"c1","taskId":"t11","status":"done"`))
				// One of the boards is in memory, and the one written to or not.
				f.do(open("u-member", "b1"))
				if held {
					f.do(open("u-member", "b2"))
				}
				f.compareLists("nothing")
				f.compareLists("a list")
				f.do(a)
				f.compareLists(a.name)
				f.compareLists(a.name + " and a list")
			}
		})
	}
}

func TestAListInMemoryAsksTheTableNothing(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	f.seed("b2")
	f.do(open("u-member", "b1"))
	f.do(open("u-member", "b2"))
	f.do(list("u-member"))
	before := len(f.fake.Calls())
	for range 3 {
		if status := f.do(list("u-member")); status != 200 {
			t.Errorf("gets %d", status)
		}
	}
	f.do(open("u-member", "b2"))
	f.do(change("u-member", "b1", `"type":"updateTask","cardId":"c1","taskId":"t11","status":"done"`))
	calls := len(f.fake.Calls())
	if f.do(list("u-member")); len(f.fake.Calls()) != calls {
		t.Error("an edit makes the next list read the table")
	}
	for _, call := range f.fake.Calls()[before:] {
		if call.Op == "BatchGetItem" && !strings.Contains(fmt.Sprint(call.Body), "PROFILE") || call.Body["IndexName"] != nil {
			t.Errorf("asked the table for %s %v", call.Op, call.Body)
		}
	}
}

// The index names a new membership later than the table. A list read in between
// must not stay.
func TestAListReadFromALateIndexIsNotKept(t *testing.T) {
	for name, add := range map[string]action{
		"invited": {"invite", "u-member", "POST", "/boards/b2/invite", `{"email":"u-outsider@example.com"}`},
		"created": {"create", "u-outsider", "POST", "/boards", `{"name":"New"}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, newCopies("map"))
			f.seed("b1")
			f.seed("b2")
			f.table.Put(item(map[string]any{"PK": "b1", "SK": "MEMBER#u-outsider", "Member": "u-outsider", "Email": "u-outsider@example.com", "Order": 1}))
			var late atomic.Bool
			var old any
			f.answer(func(op string, body map[string]any) (int, any) {
				if body["IndexName"] == nil {
					return f.table.Respond(op, body)
				}
				if late.Load() {
					return 200, old
				}
				status, answer := f.table.Respond(op, body)
				old = answer
				return status, answer
			})
			f.do(list("u-outsider"))
			late.Store(true)
			if status := f.do(add); status >= 300 {
				t.Fatal(status)
			}
			f.do(list("u-outsider"))
			late.Store(false)
			f.compareLists("the index caught up")
		})
	}
}

// Under load DynamoDB may leave out keys of a batch. A list without those boards
// must neither be shown nor kept.
func TestAListAsksAgainForWhatTheTableLeftOut(t *testing.T) {
	for _, ends := range []bool{true, false} {
		f := newMemoryFixture(t, newCopies("map"))
		for _, board := range []string{"b1", "b2", "b3"} {
			f.seed(board)
		}
		var batches atomic.Int64
		f.answer(func(op string, body map[string]any) (int, any) {
			items, _ := body["RequestItems"].(map[string]any)
			table, _ := items["Skipli"].(map[string]any)
			keys, _ := table["Keys"].([]any)
			if op != "BatchGetItem" || len(keys) == 0 || !strings.Contains(fmt.Sprint(keys), "MEMBER#") {
				return f.table.Respond(op, body)
			}
			if batches.Add(1) > 2 && ends {
				return f.table.Respond(op, body)
			}
			rest := keys[1:]
			if !ends {
				rest = keys
			}
			table["Keys"] = keys[:1]
			status, answer := f.table.Respond(op, body)
			text, _ := json.Marshal(answer)
			var all map[string]any
			json.Unmarshal(text, &all)
			all["UnprocessedKeys"] = map[string]any{"Skipli": map[string]any{"Keys": rest, "ConsistentRead": true}}
			return status, all
		})
		rec := f.request(context.Background(), f.kept, list("u-member"))
		f.answer(nil)
		if !ends && rec.Code != 500 {
			t.Errorf("gets %d %s from a table that never answers in full", rec.Code, rec.Body)
		}
		if want := f.request(context.Background(), f.plain, list("u-member")).Body.String(); ends && rec.Body.String() != want {
			t.Errorf("lists %s, want %s", rec.Body, want)
		}
		f.compareLists("an answer with keys left out")
	}
}

func TestAPersonWithManyBoardsIsListedFromMemory(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	for n := range 130 {
		f.seed(fmt.Sprint("b", n))
	}
	var answer struct{ TeamBoards []struct{ ID string } }
	for range 2 {
		rec := f.request(context.Background(), f.kept, list("u-member"))
		if json.Unmarshal(rec.Body.Bytes(), &answer); len(answer.TeamBoards) != 130 {
			t.Errorf("lists %d boards with %d", len(answer.TeamBoards), rec.Code)
		}
	}
}

// A write of someone's own placings may reach the table after its answer was given
// up, and a list may be read while a write is going on. Neither stays.
func TestAListReadAroundAWriteIsNotKept(t *testing.T) {
	mark := placings("b1")[1]
	t.Run("the write arrives late", func(t *testing.T) {
		f := newMemoryFixture(t, newCopies("map"))
		f.seed("b1")
		f.do(open("u-member", "b1")) // or the list would read its place again
		var late map[string]any
		f.answer(func(op string, body map[string]any) (int, any) {
			if op == "UpdateItem" {
				late = body
				return 400, map[string]any{"__type": "AccessDeniedException"}
			}
			return f.table.Respond(op, body)
		})
		if status := f.do(mark); status != 500 {
			t.Fatal(status)
		}
		f.answer(nil)
		f.do(list("u-member"))
		f.table.Respond("UpdateItem", late)
		f.compareLists("the write arrived")
	})
	t.Run("the list was read before", func(t *testing.T) {
		f := newMemoryFixture(t, newCopies("map"))
		f.seed("b1")
		f.do(open("u-member", "b1")) // or the list would read its place again
		var once atomic.Bool
		f.answer(func(op string, body map[string]any) (int, any) {
			status, answer := f.table.Respond(op, body)
			if op == "BatchGetItem" && strings.Contains(fmt.Sprint(body), "MEMBER#u-member") && once.CompareAndSwap(false, true) {
				if status := f.do(mark); status != 204 {
					t.Error(status)
				}
			}
			return status, answer
		})
		f.do(list("u-member"))
		f.compareLists("a write during the read")
	})
}

// Otherwise each list would ask the table for the board again.
func TestABoardThatIsGoneLeavesTheList(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	f.seed("b2")
	f.do(open("u-member", "b1"))
	f.do(list("u-member"))
	f.do(action{"delete", "u-owner", "DELETE", "/boards/b2", ""})
	f.do(list("u-member"))
	f.do(list("u-member"))
	before := len(f.fake.Calls())
	if f.do(list("u-member")); len(f.fake.Calls()) != before {
		t.Errorf("a list still makes %d calls", len(f.fake.Calls())-before)
	}
}

// What was read from a replica that lags behind would stay.
func TestListsInMemoryComeFromConsistentReads(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	f.do(list("u-member"))
	for _, call := range f.fake.Calls("BatchGetItem") {
		if items := call.Body["RequestItems"].(map[string]any)["Skipli"].(map[string]any); items["ConsistentRead"] != true {
			t.Errorf("read %v without consistency", items["Keys"])
		}
	}
}

// Few of the boards on a list are opened, so a list doesn't load them.
func TestAListLoadsNoBoard(t *testing.T) {
	f := newMemoryFixture(t, newCopies("map"))
	f.seed("b1")
	f.seed("b2")
	f.do(open("u-member", "b1"))
	queries := len(f.fake.Calls("Query"))
	f.do(list("u-member"))
	var counted []string
	for _, call := range f.fake.Calls("Query")[queries:] {
		if text := fmt.Sprint(call.Body); call.Body["IndexName"] == nil {
			counted = append(counted, text)
			if !strings.Contains(text, "b2") || !strings.Contains(text, "TASK#") || call.Body["ProjectionExpression"] == nil {
				t.Errorf("asks for %s", text)
			}
		}
	}
	if len(counted) != 1 {
		t.Errorf("counts the tasks of %d boards, want that of the one not in memory", len(counted))
	}
}
