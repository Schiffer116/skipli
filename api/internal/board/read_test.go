package board

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/profile"
)

func s(v string) map[string]any { return map[string]any{"S": v} }
func n(v string) map[string]any { return map[string]any{"N": v} }

func item(sk string, attrs map[string]any) map[string]any {
	attrs["PK"] = s("b1")
	attrs["SK"] = s(sk)
	return attrs
}

// newReadTest serves the board's partition as Query pages, in key
// order as DynamoDB would, with the cards and tasks out of their Order.
func newReadTest(t *testing.T, pages ...[]any) (*awsfake.Server, *Handler) {
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		switch op {
		case "Query":
			page := 0
			if key, ok := body["ExclusiveStartKey"].(map[string]any); ok {
				fmt.Sscanf(key["SK"].(map[string]any)["S"].(string), "page%d", &page)
			}
			out := map[string]any{"Items": pages[page]}
			if page+1 < len(pages) {
				out["LastEvaluatedKey"] = map[string]any{"PK": s("b1"), "SK": s(fmt.Sprint("page", page+1))}
			}
			return 200, out
		case "BatchGetItem":
			return 200, map[string]any{"Responses": map[string]any{"Skipli": []any{
				map[string]any{"PK": s("USER#u2"), "SK": s("PROFILE"), "Name": s("Bea")},
			}}}
		}
		return 200, map[string]any{}
	})
	db := fake.DynamoDB()
	return fake, NewHandler(db, "Skipli", nil, nil, profile.NewStore(db, "Skipli"), nil, nil, testDecoder, nil)
}

func task(card, id, order, status string) map[string]any {
	return item("TASK#"+card+"#"+id, map[string]any{
		"ID": s(id), "CardID": s(card), "Name": s(id), "Description": s(""), "Status": s(status), "Order": n(order),
	})
}

func TestReadGivesTheWholeBoardInOrder(t *testing.T) {
	fake, h := newReadTest(t,
		[]any{
			item("CARD#a", map[string]any{"ID": s("a"), "Name": s("Second"), "Description": s(""), "Order": n("2000")}),
			item("CARD#b", map[string]any{"ID": s("b"), "Name": s("First"), "Description": s("d"), "Order": n("1000")}),
			item("CARD#c", map[string]any{"ID": s("c"), "Name": s("Empty"), "Description": s(""), "Order": n("3000")}),
			item("MEMBER#u1", map[string]any{"Member": s("u1"), "Email": s("ann@example.com")}),
		},
		[]any{
			item("MEMBER#u2", map[string]any{"Member": s("u2"), "Email": s("bea@example.com")}),
			item("META", map[string]any{"ID": s("b1"), "Owner": s("u1"), "Name": s("Board"), "Description": s("About")}),
			task("a", "t1", "2000", "done"),
			task("a", "t2", "1000", "pending"),
			task("b", "t3", "1000", "pending"),
			// A task whose card is gone isn't shown.
			task("gone", "t4", "1000", "pending"),
		},
	)

	whole, status, err := h.read(context.Background(), "b1", "u2")
	if err != nil || status != http.StatusOK {
		t.Fatalf("read = %v, %v", status, err)
	}
	got, _ := json.Marshal(whole)
	want := `{"id":"b1","owner":"u1","name":"Board","description":"About",` +
		`"members":[{"id":"u1","email":"ann@example.com","name":"ann"},{"id":"u2","email":"bea@example.com","name":"Bea"}],` +
		`"cards":[` +
		`{"id":"b","name":"First","description":"d","tasks":[{"id":"t3","cardId":"b","name":"t3","description":"","status":"pending"}]},` +
		`{"id":"a","name":"Second","description":"","tasks":[` +
		`{"id":"t2","cardId":"a","name":"t2","description":"","status":"pending"},` +
		`{"id":"t1","cardId":"a","name":"t1","description":"","status":"done"}]},` +
		`{"id":"c","name":"Empty","description":"","tasks":[]}]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if queries := fake.Calls("Query"); len(queries) != 2 {
		t.Errorf("made %d Query calls, want 2 (one per page)", len(queries))
	}
}

// Whoever isn't a member gets nothing of the board, and no profile is read.
func TestReadRefuses(t *testing.T) {
	meta := item("META", map[string]any{"ID": s("b1"), "Owner": s("u1"), "Name": s("Board"), "Description": s("")})
	member := item("MEMBER#u1", map[string]any{"Member": s("u1"), "Email": s("ann@example.com")})
	for _, tc := range []struct {
		name  string
		items []any
		user  string
		want  int
		body  string
	}{
		{"a board that doesn't exist", []any{}, "u1", http.StatusNotFound, "404 page not found\n"},
		{"a member of a board without its board item", []any{member}, "u1", http.StatusNotFound, "404 page not found\n"},
		{"someone who isn't a member", []any{member, meta}, "u", http.StatusForbidden, "not a member of this board\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, h := newReadTest(t, tc.items)
			req := httptest.NewRequest("GET", "/boards/b1", nil)
			req.SetPathValue("id", "b1")
			req = req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: tc.user}))
			rec := httptest.NewRecorder()
			h.get(rec, req)
			if rec.Code != tc.want || rec.Body.String() != tc.body {
				t.Errorf("got %d %q, want %d %q", rec.Code, rec.Body, tc.want, tc.body)
			}
			if calls := fake.Calls("BatchGetItem"); len(calls) != 0 {
				t.Errorf("read %d profiles", len(calls))
			}
		})
	}
}

// A board larger than one page is read to its end for a member, and for no one
// else past the page that shows they aren't one.
func TestReadOfSeveralPages(t *testing.T) {
	pages := [][]any{
		{
			item("CARD#a", map[string]any{"ID": s("a"), "Name": s("Card"), "Description": s(""), "Order": n("1000")}),
			item("MEMBER#u1", map[string]any{"Member": s("u1"), "Email": s("ann@example.com")}),
		},
		{
			item("MEMBER#u2", map[string]any{"Member": s("u2"), "Email": s("bea@example.com")}),
			item("META", map[string]any{"ID": s("b1"), "Owner": s("u1"), "Name": s("Board"), "Description": s("")}),
			task("a", "t1", "1000", "done"),
		},
		{task("a", "t2", "2000", "done")},
		{task("a", "t3", "3000", "done")},
	}
	for user, want := range map[string]struct{ status, queries, tasks int }{
		"u1":       {http.StatusOK, 4, 3},
		"u2":       {http.StatusOK, 4, 3},
		"outsider": {http.StatusForbidden, 2, 0},
	} {
		fake, h := newReadTest(t, pages...)
		whole, status, err := h.read(context.Background(), "b1", user)
		if err != nil || status != want.status {
			t.Fatalf("%s: read = %d, %v, want %d", user, status, err, want.status)
		}
		if got := len(fake.Calls("Query")); got != want.queries {
			t.Errorf("%s: made %d Query calls, want %d", user, got, want.queries)
		}
		tasks := 0
		for _, card := range whole.Cards {
			tasks += len(card.Tasks)
		}
		if tasks != want.tasks {
			t.Errorf("%s: got %d tasks, want %d", user, tasks, want.tasks)
		}
	}
}

// DynamoDB's errors name the role, the account and the table. Anyone signed in
// can ask for a board, so they are told nothing, and the log only the kind.
func TestReadKeepsErrorsPrivate(t *testing.T) {
	const detail = "User: arn:aws:sts::123456789012:assumed-role/Role/API is not authorized to perform: dynamodb:Query"
	db := awsfake.New(t, func(string, map[string]any) (int, any) {
		return 400, map[string]any{"__type": "com.amazonaws.dynamodb.v20120810#AccessDeniedException", "message": detail}
	}).DynamoDB()
	h := NewHandler(db, "Skipli", nil, nil, profile.NewStore(db, "Skipli"), nil, nil, testDecoder, nil)

	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	req := httptest.NewRequest("GET", "/boards/b1", nil)
	req.SetPathValue("id", "b1")
	req = req.WithContext(auth.ContextWithUser(req.Context(), auth.User{ID: "outsider"}))
	rec := httptest.NewRecorder()
	h.get(rec, req)
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "failed to read board\n" {
		t.Errorf("got %d %q", rec.Code, rec.Body)
	}
	if !strings.Contains(logged.String(), `error=AccessDeniedException aws_operation="DynamoDB Query"`) || strings.Contains(logged.String(), "arn:") {
		t.Errorf("logged %q, want the kind of the failure and not its text", logged.String())
	}
}
