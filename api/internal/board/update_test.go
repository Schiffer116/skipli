package board

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/profile"
)

func TestRenameOfADeletedBoardIsNotFound(t *testing.T) {
	fake := awsfake.New(t, func(string, map[string]any) (int, any) {
		return 400, map[string]any{"__type": "ConditionalCheckFailedException", "message": "missing"}
	})
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, noBroadcast{}, testDecoder, nil)
	req := httptest.NewRequest("PUT", "/boards/b1", strings.NewReader(`{"name":"Plans"}`))
	req.SetPathValue("id", "b1")
	rec := httptest.NewRecorder()
	h.put(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("got %d %q, want 404", rec.Code, rec.Body.String())
	}
	update := fake.Calls("UpdateItem")[0].Body
	if update["ConditionExpression"] != "attribute_exists(SK)" {
		t.Errorf("board rename not guarded against a missing board: %v", update["ConditionExpression"])
	}
}

type sentMessages []broadcast.Message

func (s *sentMessages) Broadcast(_ context.Context, boardID string, m broadcast.Message) {
	*s = append(*s, m)
}

func (s *sentMessages) Disconnect(context.Context, string, string) error { return nil }

func TestRenameIsBroadcastUnderTheSendersChangeID(t *testing.T) {
	fake := awsfake.New(t, func(string, map[string]any) (int, any) { return 200, map[string]any{} })
	var sent sentMessages
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, &sent, testDecoder, nil)
	req := httptest.NewRequest("PUT", "/boards/b1", strings.NewReader(`{"name":"Plans","description":"Q4"}`))
	req.SetPathValue("id", "b1")
	req.Header.Set(broadcast.ChangeIDHeader, "x1")
	rec := httptest.NewRecorder()
	h.put(rec, req)

	if rec.Code != http.StatusNoContent || len(sent) != 1 || sent[0].Type != broadcast.BoardUpdated || sent[0].ID != "x1" ||
		*sent[0].Board.Name != "Plans" || *sent[0].Board.Description != "Q4" {
		t.Fatalf("got %d, sent %+v", rec.Code, sent)
	}
}

func TestRenameLeavesTheDescriptionAlone(t *testing.T) {
	fake := awsfake.New(t, func(string, map[string]any) (int, any) { return 200, map[string]any{} })
	var sent sentMessages
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, &sent, testDecoder, nil)
	req := httptest.NewRequest("PUT", "/boards/b1", strings.NewReader(`{"name":"Plans"}`))
	req.SetPathValue("id", "b1")
	rec := httptest.NewRecorder()
	h.put(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	update := fake.Calls("UpdateItem")[0].Body
	if names := update["ExpressionAttributeNames"].(map[string]any); len(names) != 1 || names["#0"] != "Name" {
		t.Errorf("update sets %v, want only Name", names)
	}
	if body, _ := json.Marshal(sent[0].Board); string(body) != `{"name":"Plans"}` {
		t.Errorf("broadcast %s, want only the name", body)
	}
}

func TestUpdateWithNothingToChangeIsRefused(t *testing.T) {
	h := NewHandler(nil, "Skipli", nil, nil, nil, nil, noBroadcast{}, testDecoder, nil)
	req := httptest.NewRequest("PUT", "/boards/b1", strings.NewReader(`{}`))
	req.SetPathValue("id", "b1")
	rec := httptest.NewRecorder()
	h.put(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", rec.Code)
	}
}

func TestDeletingABoardTellsItsConnectionsAfterItIsGone(t *testing.T) {
	var order []string
	fake := awsfake.New(t, func(op string, _ map[string]any) (int, any) {
		order = append(order, op)
		if op == "GetItem" {
			return 200, map[string]any{"Item": map[string]any{"Owner": map[string]any{"S": "u1"}}}
		}
		if op == "Query" {
			return 200, map[string]any{"Items": []any{map[string]any{"PK": map[string]any{"S": "b1"}, "SK": map[string]any{"S": "META"}}}}
		}
		return 200, map[string]any{}
	})
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, broadcasterFunc(func() { order = append(order, "Broadcast") }), testDecoder, nil)
	req := httptest.NewRequest("DELETE", "/boards/b1", nil)
	req.SetPathValue("id", "b1")
	req = req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: "u1"}))
	rec := httptest.NewRecorder()
	h.delete(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if last := order[len(order)-1]; last != "Broadcast" || order[len(order)-2] != "TransactWriteItems" {
		t.Errorf("calls %v, want the broadcast after the board was deleted", order)
	}
}

// An item written a moment ago can be missing from a read that isn't
// consistent. It must not be left without a board.
func TestDeletingABoardDeletesAnItemMissingFromAnOutdatedRead(t *testing.T) {
	text := func(value string) map[string]any { return map[string]any{"S": value} }
	outdated, table := awsfake.NewTable(), awsfake.NewTable()
	for _, sk := range []string{"META", "MEMBER#u1", "CARD#c1"} {
		outdated.Put(map[string]any{"PK": text("b1"), "SK": text(sk), "Owner": text("u1")})
		table.Put(map[string]any{"PK": text("b1"), "SK": text(sk), "Owner": text("u1")})
	}
	table.Put(map[string]any{"PK": text("b1"), "SK": text("TASK#c1#t1")})
	table.Put(map[string]any{"PK": text("b2"), "SK": text("META")})
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if op == "Query" && body["ConsistentRead"] != true {
			return outdated.Respond(op, body)
		}
		return table.Respond(op, body)
	})
	h := NewHandler(fake.DynamoDB(), "Skipli", nil, nil, nil, nil, new(sentMessages), testDecoder, nil)
	req := httptest.NewRequest("DELETE", "/boards/b1", nil)
	req.SetPathValue("id", "b1")
	req = req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: "u1"}))
	rec := httptest.NewRecorder()
	h.delete(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if left := table.Items(); len(left) != 1 || left[0]["PK"].(map[string]any)["S"] != "b2" {
		t.Errorf("left %v, want only board b2", left)
	}
	// Reads: 0.5 to check the owner, 1 to list the items. Writes: the card, the
	// task, and double for the two items of the transaction.
	if read, write := table.Units(); read != 1.5 || write != 6 {
		t.Errorf("used %v read and %v write units, want 1.5 and 6", read, write)
	}
}

// Whichever write a deletion fails at, its owner still has the board and can
// delete it again. A teammate has all of it or none.
func TestDeletingABoardAgainFinishesAFailedDeletion(t *testing.T) {
	const tasks = 30 // with the card, two batches after the teammate's
	text := func(value string) map[string]any { return map[string]any{"S": value} }
	for failing, teammate := range map[int]int{1: http.StatusOK, 2: http.StatusForbidden, 3: http.StatusForbidden, 4: http.StatusForbidden} {
		table := awsfake.NewTable()
		put := func(sk string, attributes map[string]any) {
			item := map[string]any{"PK": text("b1"), "SK": text(sk)}
			maps.Copy(item, attributes)
			table.Put(item)
		}
		put("META", map[string]any{"ID": text("b1"), "Owner": text("u1")})
		put("MEMBER#u1", map[string]any{"Member": text("u1")})
		put("MEMBER#u2", map[string]any{"Member": text("u2")})
		put("CARD#c1", map[string]any{"ID": text("c1")})
		for i := range tasks {
			put(fmt.Sprintf("TASK#c1#t%d", i), map[string]any{"CardID": text("c1")})
		}

		writes := 0
		fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
			if op == "BatchWriteItem" || op == "TransactWriteItems" {
				if writes++; writes == failing {
					return 400, map[string]any{"__type": "ValidationException", "message": "refused"}
				}
			}
			return table.Respond(op, body)
		})
		db := fake.DynamoDB()
		var sent sentMessages
		h := NewHandler(db, "Skipli", nil, nil, profile.NewStore(db, "Skipli"), nil, &sent, testDecoder, nil)
		as := func(user string, handler http.HandlerFunc) *httptest.ResponseRecorder {
			req := httptest.NewRequest("DELETE", "/boards/b1", nil)
			req.SetPathValue("id", "b1")
			rec := httptest.NewRecorder()
			handler(rec, req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: user})))
			return rec
		}

		if rec := as("u1", h.delete); rec.Code != http.StatusInternalServerError || len(sent) != 0 {
			t.Fatalf("write %d fails: got %d and %d broadcasts, want 500 and none", failing, rec.Code, len(sent))
		}
		if status, err := access.Check(context.Background(), db, "Skipli", "b1", "u1"); err != nil || status != http.StatusOK {
			t.Errorf("write %d fails: the owner gets %d, %v, want 200", failing, status, err)
		}
		if list := as("u1", h.list).Body.String(); !strings.Contains(list, `"id":"b1"`) {
			t.Errorf("write %d fails: the owner's list is %s, want the board in it", failing, list)
		}
		whole, status, err := h.read(context.Background(), "b1", "u2")
		if err != nil || status != teammate || status == http.StatusOK && (len(whole.Cards) != 1 || len(whole.Cards[0].Tasks) != tasks) {
			t.Errorf("write %d fails: a teammate gets %d, %v and %+v, want %d and nothing missing", failing, status, err, whole, teammate)
		}
		if rec := as("u2", h.delete); rec.Code != http.StatusForbidden {
			t.Errorf("write %d fails: a teammate's deletion gets %d, want 403", failing, rec.Code)
		}

		if rec := as("u1", h.delete); rec.Code != http.StatusNoContent || len(sent) != 1 {
			t.Errorf("write %d fails: the second deletion gets %d and %d broadcasts, want 204 and 1", failing, rec.Code, len(sent))
		}
		if left := table.Items(); len(left) != 0 {
			t.Errorf("write %d fails: the second deletion leaves %v", failing, left)
		}
	}
}

// DynamoDB may leave part of a batch undone. A teammate whose membership was
// must not be shown the board once its cards and tasks are being deleted.
func TestDeletingABoardFinishesTheMembershipsFirst(t *testing.T) {
	const tasks = 60
	text := func(value string) map[string]any { return map[string]any{"S": value} }
	table := awsfake.NewTable()
	put := func(sk string, attributes map[string]any) {
		item := map[string]any{"PK": text("b1"), "SK": text(sk)}
		maps.Copy(item, attributes)
		table.Put(item)
	}
	put("META", map[string]any{"ID": text("b1"), "Owner": text("u1")})
	for _, user := range []string{"u1", "u2", "u3"} {
		put("MEMBER#"+user, map[string]any{"Member": text(user)})
	}
	put("CARD#c1", map[string]any{"ID": text("c1")})
	for i := range tasks {
		put(fmt.Sprintf("TASK#c1#t%d", i), map[string]any{"CardID": text("c1")})
	}

	batches := 0
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if op != "BatchWriteItem" {
			return table.Respond(op, body)
		}
		switch batches++; batches {
		case 1: // all but u3's membership
			var done, undone []any
			for _, request := range body["RequestItems"].(map[string]any)["Skipli"].([]any) {
				key := request.(map[string]any)["DeleteRequest"].(map[string]any)["Key"].(map[string]any)
				if key["SK"].(map[string]any)["S"] == "MEMBER#u3" {
					undone = append(undone, request)
				} else {
					done = append(done, request)
				}
			}
			table.Respond(op, map[string]any{"RequestItems": map[string]any{"Skipli": done}})
			return 200, map[string]any{"UnprocessedItems": map[string]any{"Skipli": undone}}
		case 3:
			return 400, map[string]any{"__type": "ValidationException", "message": "refused"}
		}
		return table.Respond(op, body)
	})
	db := fake.DynamoDB()
	h := NewHandler(db, "Skipli", nil, nil, profile.NewStore(db, "Skipli"), nil, new(sentMessages), testDecoder, nil)
	remove := func() int {
		req := httptest.NewRequest("DELETE", "/boards/b1", nil)
		req.SetPathValue("id", "b1")
		rec := httptest.NewRecorder()
		h.delete(rec, req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: "u1"})))
		return rec.Code
	}

	if status := remove(); status != http.StatusInternalServerError {
		t.Fatalf("the first deletion gets %d, want 500", status)
	}
	for user, want := range map[string]int{"u1": http.StatusOK, "u2": http.StatusForbidden, "u3": http.StatusForbidden} {
		whole, status, err := h.read(context.Background(), "b1", user)
		if err != nil || status != want {
			t.Errorf("%s gets %d, %v and %d cards, want %d", user, status, err, len(whole.Cards), want)
		}
	}
	if status := remove(); status != http.StatusNoContent {
		t.Errorf("the second deletion gets %d, want 204", status)
	}
	if left := table.Items(); len(left) != 0 {
		t.Errorf("the second deletion leaves %v", left)
	}
}

type broadcasterFunc func()

func (f broadcasterFunc) Broadcast(context.Context, string, broadcast.Message) { f() }

func (f broadcasterFunc) Disconnect(context.Context, string, string) error { return nil }
