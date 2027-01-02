package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

// removalFixture is the real router on a table with board b1: u-owner's, shared
// with u-member and u-other, who have both made it a favorite.
type removalFixture struct {
	t          *testing.T
	key        *rsa.PrivateKey
	tokens     *auth.TokenVerifier
	table      *awsfake.Table
	respond    awsfake.Respond // replaces the table's answers
	onCall     func()          // runs ahead of every call to the table or Cognito
	broadcasts *recordedBroadcasts
	router     http.Handler
}

func newRemovalFixture(t *testing.T) *removalFixture {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &removalFixture{t: t, key: key, table: awsfake.NewTable(), broadcasts: &recordedBroadcasts{}}
	f.respond = f.table.Respond
	f.table.Put(item(map[string]any{"PK": "b1", "SK": "META", "ID": "b1", "Owner": "u-owner", "Name": "Plans", "Description": ""}))
	for _, id := range []string{"u-owner", "u-member", "u-other"} {
		member := item(map[string]any{"PK": "b1", "SK": "MEMBER#" + id, "Member": id, "Email": id + "@example.com", "Order": 1, "FavoriteOrder": 1})
		member["Favorite"] = map[string]any{"BOOL": true}
		f.table.Put(member)
	}
	f.table.Put(item(map[string]any{"PK": "b1", "SK": "CARD#c1", "ID": "c1", "Name": "Made by u-member", "Description": "", "Order": 1000}))

	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if f.onCall != nil {
			f.onCall()
		}
		if op == "AdminCreateUser" {
			email := body["Username"].(string)
			return 200, map[string]any{"User": map[string]any{"Attributes": []any{
				map[string]any{"Name": "sub", "Value": strings.TrimSuffix(email, "@example.com")},
				map[string]any{"Name": "email", "Value": email},
			}}}
		}
		if op == "AdminSetUserPassword" {
			return 200, map[string]any{}
		}
		return f.respond(op, body)
	})
	tokens := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, testIssuer, testClientID)
	canReceiveMail := func(context.Context, string) bool { return true }
	f.tokens = tokens
	f.router = newRouter(fake.DynamoDB(), fake.Cognito(), tokens, "us-east-1_test", testClientID, "Skipli", canReceiveMail, f.broadcasts, f.broadcasts, testDecoder, testCopies(), nil)
	return f
}

func (f *removalFixture) request(user, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "id_token", Value: signToken(f.t, f.key, user)})
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func (f *removalFixture) remove(user, member string) int {
	return f.request(user, "DELETE", "/api/boards/b1/members/"+member, "").Code
}

// keys are the sort keys of everything in the table.
func (f *removalFixture) keys() (keys []string) {
	for _, stored := range f.table.Items() {
		keys = append(keys, stored["SK"].(map[string]any)["S"].(string))
	}
	return keys
}

func TestWhoMayRemoveWhom(t *testing.T) {
	everything := []string{"CARD#c1", "MEMBER#u-member", "MEMBER#u-other", "MEMBER#u-owner", "META"}
	for _, c := range []struct {
		name, user, member string
		want               int
		removed            string
	}{
		{"the owner removes a member", "u-owner", "u-member", 204, "MEMBER#u-member"},
		{"a member leaves", "u-member", "u-member", 204, "MEMBER#u-member"},
		{"a member removes another", "u-member", "u-other", 403, ""},
		{"a member removes the owner", "u-member", "u-owner", 403, ""},
		{"the owner leaves", "u-owner", "u-owner", 403, ""},
		{"an outsider removes a member", "u-outsider", "u-member", 403, ""},
		{"an outsider removes the owner", "u-outsider", "u-owner", 403, ""},
		{"the owner removes someone who isn't a member", "u-owner", "u-outsider", 204, ""},
		{"someone who isn't a member leaves", "u-outsider", "u-outsider", 204, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRemovalFixture(t)
			// Twice, as repeating it must give the same answer.
			for attempt := range 2 {
				_, written := f.table.Units()
				if got := f.remove(c.user, c.member); got != c.want {
					t.Fatalf("got %d, want %d", got, c.want)
				}
				want := slices.DeleteFunc(slices.Clone(everything), func(key string) bool { return key == c.removed })
				if got := f.keys(); !slices.Equal(got, want) {
					t.Errorf("the table has %v, want %v", got, want)
				}
				// Without a membership to end, nobody is told and nothing is
				// written, but WebSockets left over are still closed.
				ended := c.removed != "" && attempt == 0
				var told []string
				if c.want == 204 {
					told = append(told, "b1 disconnect "+c.member)
				}
				if ended {
					told = append(told, "b1 memberRemoved")
				}
				if _, now := f.table.Units(); (now > written) != ended {
					t.Errorf("used %v write units, but ended a membership: %t", now-written, ended)
				}
				if got := f.broadcasts.take(); !slices.Equal(got, told) {
					t.Errorf("told %v, want %v", got, told)
				}
			}
		})
	}
}

func TestRemovalFromAnUnknownBoardIsNotFound(t *testing.T) {
	f := newRemovalFixture(t)
	if got := f.request("u-owner", "DELETE", "/api/boards/missing/members/u-member", "").Code; got != 404 {
		t.Errorf("got %d, want 404", got)
	}
}

func TestRemovedMemberIsRefusedAtOnceUntilInvitedAgain(t *testing.T) {
	f := newRemovalFixture(t)
	if got := f.remove("u-owner", "u-member"); got != 204 {
		t.Fatalf("removal gets %d", got)
	}
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/boards/b1", ""},
		{"GET", "/api/boards/b1/presence", ""},
		{"PUT", "/api/boards/b1", `{"name":"Mine"}`},
		{"PUT", "/api/boards/b1/favorite", `{"favorite":true}`},
		{"PUT", "/api/boards/order", `{"boardIds":["b1"]}`},
		{"PUT", "/api/boards/favorites/order", `{"boardIds":["b1"]}`},
		{"POST", "/api/boards/b1/invite", `{"email":"u-member@example.com"}`},
		{"POST", "/api/boards/b1/changes", `{"type":"deleteCard","boardId":"b1","cardId":"c1"}`},
	} {
		if got := f.request("u-member", r.method, r.path, r.body).Code; got != 403 {
			t.Errorf("%s %s gets %d, want 403", r.method, r.path, got)
		}
	}
	if body := f.request("u-member", "GET", "/api/boards", "").Body.String(); strings.Contains(body, "b1") {
		t.Errorf("their list still has the board: %s", body)
	}
	if keys := f.keys(); !slices.Contains(keys, "CARD#c1") || slices.Contains(keys, "MEMBER#u-member") {
		t.Errorf("the table has %v, want the card but not the membership", keys)
	}

	before := time.Now().UnixMilli()
	if got := f.request("u-owner", "POST", "/api/boards/b1/invite", `{"email":"u-member@example.com"}`).Code; got/100 != 2 {
		t.Fatalf("inviting again gets %d", got)
	}
	if got := f.request("u-member", "GET", "/api/boards/b1", "").Code; got != 200 {
		t.Errorf("invited again, opening the board gets %d", got)
	}
	for _, stored := range f.table.Items() {
		if stored["SK"].(map[string]any)["S"] != "MEMBER#u-member" {
			continue
		}
		if stored["Favorite"] != nil || stored["FavoriteOrder"] != nil {
			t.Errorf("the new membership kept the favorite: %v", stored)
		}
		if order := stored["Order"].(map[string]any)["N"].(string); order < itoa(int(before)) {
			t.Errorf("the new membership has order %s, want one from now on", order)
		}
	}
}

// The Member index, and so the list, can lag behind.
func TestListLeavesOutABoardThatOnlyTheIndexStillNames(t *testing.T) {
	f := newRemovalFixture(t)
	f.respond = func(op string, body map[string]any) (int, any) {
		if op == "Query" && body["IndexName"] != nil {
			return 200, map[string]any{"Items": []any{item(map[string]any{"PK": "b1"})}}
		}
		return f.table.Respond(op, body)
	}
	f.remove("u-member", "u-member")
	if body := f.request("u-member", "GET", "/api/boards", "").Body.String(); strings.Contains(body, "b1") {
		t.Errorf("the list still has the board: %s", body)
	}
}

func TestRemovalIsTriedAgainWhenItMeetsAnotherWrite(t *testing.T) {
	f := newRemovalFixture(t)
	conflicts := 2
	f.respond = func(op string, body map[string]any) (int, any) {
		if op == "TransactWriteItems" && conflicts > 0 {
			conflicts--
			return 400, map[string]any{"__type": "TransactionCanceledException", "CancellationReasons": []any{
				map[string]any{"Code": "None"}, map[string]any{"Code": "TransactionConflict"},
			}}
		}
		return f.table.Respond(op, body)
	}
	if got := f.remove("u-owner", "u-member"); got != 204 || slices.Contains(f.keys(), "MEMBER#u-member") {
		t.Errorf("got %d and %v", got, f.keys())
	}
}

// The owner is read before the write, which must not go by it once the board is
// gone or someone else's.
func TestRemovalChecksTheOwnerInTheWriteItself(t *testing.T) {
	f := newRemovalFixture(t)
	f.respond = func(op string, body map[string]any) (int, any) {
		if op == "TransactWriteItems" {
			f.table.Put(item(map[string]any{"PK": "b1", "SK": "META", "ID": "b1", "Owner": "u-member", "Name": "Plans"}))
		}
		return f.table.Respond(op, body)
	}
	if got := f.remove("u-owner", "u-member"); got != 404 || !slices.Contains(f.keys(), "MEMBER#u-member") {
		t.Errorf("got %d and %v, want 404 and the new owner still a member", got, f.keys())
	}
}

// removeWithin removes as on a Lambda that has this much of its time left, and
// fails the test if the answer comes too late.
func (f *removalFixture) removeWithin(left time.Duration, user, member string) int {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), left)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "DELETE", "/api/boards/b1/members/"+member, nil)
	req.AddCookie(&http.Cookie{Name: "id_token", Value: signToken(f.t, f.key, user)})
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if ctx.Err() != nil {
		f.t.Errorf("no answer within %v", left)
	}
	return rec.Code
}

// The owner no longer sees the person, and so can't repeat the removal.
func TestRemovalTriesAgainToDisconnect(t *testing.T) {
	f := newRemovalFixture(t)
	f.broadcasts.disconnectFailures = 2
	if got := f.removeWithin(3*time.Second, "u-owner", "u-member"); got != 204 {
		t.Errorf("got %d, want 204", got)
	}
	disconnect := "b1 disconnect u-member"
	if got, want := f.broadcasts.take(), []string{disconnect, disconnect, disconnect, "b1 memberRemoved"}; !slices.Equal(got, want) {
		t.Errorf("told %v, want %v", got, want)
	}
}

func TestRemovalThatCannotDisconnectFailsInTimeAndCanBeRepeated(t *testing.T) {
	for _, left := range []time.Duration{750 * time.Millisecond, 400 * time.Millisecond} {
		f := newRemovalFixture(t)
		f.broadcasts.disconnectFailures = 1000
		if got := f.removeWithin(left, "u-owner", "u-member"); got != 500 {
			t.Errorf("with %v left, got %d, want 500", left, got)
		}
		// The repetition finds no membership, so the board is told now.
		got := f.broadcasts.take()
		if tries := len(got) - 1; tries < 1 || got[tries] != "b1 memberRemoved" || slices.Contains(got[:tries], "b1 memberRemoved") {
			t.Errorf("with %v left, told %v, want disconnections and then the broadcast", left, got)
		}
		f.broadcasts.disconnectFailures = 0
		if got := f.remove("u-owner", "u-member"); got != 204 {
			t.Errorf("repeated, got %d, want 204", got)
		}
		if got, want := f.broadcasts.take(), []string{"b1 disconnect u-member"}; !slices.Equal(got, want) {
			t.Errorf("repeated, told %v, want %v", got, want)
		}
	}
}
