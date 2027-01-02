package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/awslabs/aws-lambda-go-api-proxy/httpadapter"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/invitation"
)

const boardPath = "/api/boards/b1"

// boardServer is the real router on an in-memory table holding board b1, so
// that what one request writes, the next one reads.
type boardServer struct {
	table  *awsfake.Table
	router http.Handler
	fake   *awsfake.Server
	key    *rsa.PrivateKey
	t      *testing.T
	// sendEmail answers for SES, which otherwise takes every mail.
	sendEmail func() (int, any)
}

func newBoardServer(t *testing.T) *boardServer {
	table := awsfake.NewTable()
	for _, fields := range []map[string]any{
		{"SK": "META", "ID": "b1", "Owner": "u-member", "Name": "Roadmap", "Description": "plans"},
		{"SK": "MEMBER#u-member", "Member": "u-member", "Email": "u-member@example.com", "Order": 1},
		{"SK": "CARD#c1", "ID": "c1", "Name": "Backlog", "Description": strings.Repeat("long enough to compress ", 60), "Order": 1000},
		{"SK": "CARD#c2", "ID": "c2", "Name": "Doing", "Description": "", "Order": 2000},
		{"SK": "TASK#c1#t1", "ID": "t1", "CardID": "c1", "Name": "Write tests", "Description": "", "Status": "pending", "Order": 1000},
		{"SK": "TASK#c1#t2", "ID": "t2", "CardID": "c1", "Name": "Ship", "Description": "", "Status": "done", "Order": 2000},
	} {
		fields["PK"] = "b1"
		table.Put(item(fields))
	}
	s := &boardServer{table: table, t: t}
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if op == "SendEmail" {
			if s.sendEmail != nil {
				return s.sendEmail()
			}
			return 200, map[string]any{"MessageId": "m1"}
		}
		if op == "AdminSetUserPassword" {
			return 200, map[string]any{}
		}
		if op == "AdminCreateUser" {
			email := body["Username"].(string)
			name, _, _ := strings.Cut(email, "@")
			return 200, map[string]any{"User": map[string]any{"Attributes": []any{
				map[string]any{"Name": "sub", "Value": "u-" + name},
				map[string]any{"Name": "email", "Value": email},
			}}}
		}
		return table.Respond(op, body)
	})
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, testIssuer, testClientID)
	broadcasts := &recordedBroadcasts{}
	router := newRouter(fake.DynamoDB(), fake.Cognito(), tokens, "us-east-1_test", testClientID, "Skipli",
		func(context.Context, string) bool { return true }, broadcasts, broadcasts, testDecoder, testCopies(),
		invitation.NewMailer(fake.SES(), fake.DynamoDB(), "Skipli", "Skipli <no-reply@skipli.test>", "https://skipli.test"))
	s.router, s.fake, s.key = router, fake, key
	return s
}

func (s *boardServer) send(user, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "id_token", Value: signToken(s.t, s.key, user)})
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

// open gets the board as a member whose browser holds the copy named tag.
func (s *boardServer) open(tag string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.send("u-member", "GET", boardPath, "", map[string]string{"If-None-Match": tag, "Accept-Encoding": "gzip"})
}

func (s *boardServer) tag() string {
	s.t.Helper()
	rec := s.open("")
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || !strings.HasPrefix(tag, `W/"`) {
		s.t.Fatalf("got %d with ETag %q, want 200 with a weak one", rec.Code, tag)
	}
	return tag
}

func TestUnchangedBoardIsNotSentAgain(t *testing.T) {
	s := newBoardServer(t)
	first := s.open("")
	tag := s.tag()
	if got := first.Header().Get("ETag"); got != tag {
		t.Errorf("two reads of one board gave %s and %s", got, tag)
	}
	if first.Header().Get("Content-Encoding") != "gzip" {
		t.Error("the whole board was not compressed")
	}
	if plain := s.send("u-member", "GET", boardPath, "", nil); plain.Header().Get("ETag") != tag || plain.Header().Get("Content-Encoding") != "" {
		t.Errorf("plain body has %v, want the same ETag", plain.Header())
	}

	for name, held := range map[string]string{
		"weak":               tag,
		"strong":             strings.TrimPrefix(tag, "W/"),
		"in a list":          `"other", ` + tag + `, W/"another"`,
		"list, no spaces":    `"other",` + tag,
		"any representation": "*",
	} {
		t.Run(name, func(t *testing.T) {
			rec := s.open(held)
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
				t.Fatalf("got %d with %d bytes, want 304 with none", rec.Code, rec.Body.Len())
			}
			for header, want := range map[string]string{
				"ETag": tag, "Cache-Control": "private, no-cache", "Vary": "Accept-Encoding", "Content-Encoding": "", "Content-Type": "",
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s is %q, want %q", header, got, want)
				}
			}
		})
	}
	for _, held := range []string{"", `W/"other"`, `"other", W/"another"`, strings.Trim(tag, `W/"`)} {
		if rec := s.open(held); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("If-None-Match %q: got %d with %v, want the board", held, rec.Code, rec.Header())
		}
	}
}

// Every way to change what a board shows makes the copy held before it old.
func TestEveryWriteIsSeenByTheNextOpen(t *testing.T) {
	const newID = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	change := func(fields string) [3]string {
		return [3]string{"POST", boardPath + "/changes", `{"boardId":"b1",` + fields + `}`}
	}
	writes := map[string][3]string{
		"create card":       change(`"type":"createCard","cardId":"` + newID + `","name":"New","createdAt":""`),
		"update card":       change(`"type":"updateCard","cardId":"c1","name":"Later"`),
		"delete card":       change(`"type":"deleteCard","cardId":"c1"`),
		"move card":         change(`"type":"moveCard","cardId":"c1","beforeId":"c2","afterId":null`),
		"create task":       change(`"type":"createTask","cardId":"c1","taskId":"` + newID + `","name":"New"`),
		"update task":       change(`"type":"updateTask","cardId":"c1","taskId":"t1","status":"done"`),
		"delete task":       change(`"type":"deleteTask","cardId":"c1","taskId":"t1"`),
		"move task":         change(`"type":"moveTask","cardId":"c1","taskId":"t1","newCardId":"c2","beforeId":null,"afterId":null`),
		"clean up":          change(`"type":"cleanUp","taskIds":["t2"]`),
		"rename board":      {"PUT", boardPath, `{"name":"Plans"}`},
		"board description": {"PUT", boardPath, `{"description":"Q4"}`},
		"invite":            {"POST", boardPath + "/invite", `{"email":"invitee@example.com"}`},
		"profile rename":    {"PUT", "/api/me", `{"name":"Ann"}`},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			s := newBoardServer(t)
			held := s.tag()
			if rec := s.send("u-member", write[0], write[1], write[2], nil); rec.Code >= 300 {
				t.Fatalf("write answered %d %s", rec.Code, rec.Body)
			}
			rec := s.open(held)
			if rec.Code != http.StatusOK || rec.Header().Get("ETag") == held {
				t.Fatalf("got %d with ETag %s, want 200 with a new one", rec.Code, rec.Header().Get("ETag"))
			}
			if again := s.open(rec.Header().Get("ETag")); again.Code != http.StatusNotModified {
				t.Errorf("the new copy got %d, want 304", again.Code)
			}
		})
	}

	// Favorites are the caller's own and not part of the board.
	t.Run("favorite", func(t *testing.T) {
		s := newBoardServer(t)
		held := s.tag()
		if rec := s.send("u-member", "PUT", boardPath+"/favorite", `{"favorite":true}`, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("write answered %d %s", rec.Code, rec.Body)
		}
		if rec := s.open(held); rec.Code != http.StatusNotModified {
			t.Errorf("got %d, want 304", rec.Code)
		}
	})
}

func TestHoldingABoardGrantsNoAccess(t *testing.T) {
	s := newBoardServer(t)
	for _, held := range []string{s.tag(), "*"} {
		rec := s.send("u-outsider", "GET", boardPath, "", map[string]string{"If-None-Match": held})
		if rec.Code != http.StatusForbidden || rec.Header().Get("ETag") != "" {
			t.Errorf("outsider holding %s got %d with %v, want 403", held, rec.Code, rec.Header())
		}
	}

	held := s.tag()
	if rec := s.send("u-member", "DELETE", boardPath, "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete answered %d %s", rec.Code, rec.Body)
	}
	for _, tag := range []string{held, "*"} {
		if rec := s.open(tag); rec.Code != http.StatusNotFound {
			t.Errorf("deleted board held as %s got %d, want 404", tag, rec.Code)
		}
	}
}

// API Gateway hands header names over in lower case, and the adapter splits a
// list at its commas into several values.
func TestUnchangedBoardThroughLambda(t *testing.T) {
	s := newBoardServer(t)
	tag := s.tag()
	request := events.APIGatewayV2HTTPRequest{
		RawPath: boardPath,
		Cookies: []string{"id_token=" + signToken(t, s.key, "u-member")},
		Headers: map[string]string{"accept-encoding": "gzip", "if-none-match": `"other", ` + tag},
	}
	request.RequestContext.HTTP.Method = http.MethodGet
	response, err := httpadapter.NewV2(s.router).ProxyWithContext(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotModified || response.Body != "" {
		t.Errorf("answered %d with %q, want 304 with no body", response.StatusCode, response.Body)
	}
	for header, want := range map[string]string{"Etag": tag, "Cache-Control": "private, no-cache", "Vary": "Accept-Encoding"} {
		if got := response.Headers[header]; got != want {
			t.Errorf("%s is %q, want %q", header, got, want)
		}
	}
}
