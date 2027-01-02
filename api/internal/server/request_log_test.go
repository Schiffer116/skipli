package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	smithymiddleware "github.com/aws/smithy-go/middleware"
	"github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/invitation"
	"github.com/Schiffer116/skipli/api/internal/realtime"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// Everything of a person's in this test holds the word "secret" or is one of
// the tokens, so that the log can be searched for it.
const (
	loggedBoard   = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedCard    = "1b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedTask    = "2b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedMember  = "3b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedChange  = "4b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedRequest = "5b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69"
	loggedAddress = "203.0.113.77"
)

// logLines collects the log of a test as the API writes it on a server.
type logLines struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logLines) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// take returns the lines so far with the message, or all, and forgets them all.
func (l *logLines) take(t *testing.T, message string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var found []map[string]any
	for line := range strings.Lines(l.text.String()) {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("not JSON: %s", line)
		}
		if message == "" || fields["msg"] == message {
			found = append(found, fields)
		}
	}
	l.text.Reset()
	return found
}

func collectLog(t *testing.T) *logLines {
	lines := &logLines{}
	before, flags := slog.Default(), log.Flags()
	slog.SetDefault(requestlog.New(lines, false, slog.LevelDebug))
	t.Cleanup(func() {
		slog.SetDefault(before)
		log.SetOutput(os.Stderr)
		log.SetFlags(flags)
	})
	return lines
}

// loggedAPI is the real router and the real WebSockets on a table with a board.
type loggedAPI struct {
	router http.Handler
	// sockets has the connections in the table, local in memory.
	sockets, local *realtime.Handler
	token          string
	outsider       string
	// answer, if it isn't nil, replaces what AWS answers.
	answer func(op string) (int, any)
	// panicAt is the operation of AWS whose call panics.
	panicAt string
}

func newLoggedAPI(t *testing.T) *loggedAPI {
	api := &loggedAPI{}
	table := awsfake.NewTable()
	for _, fields := range []map[string]any{
		{"SK": "META", "ID": loggedBoard, "Owner": loggedMember, "Name": "SECRET-NAME", "Description": "SECRET-TEXT"},
		{"SK": "MEMBER#" + loggedMember, "Member": loggedMember, "Email": "secret@example.com", "Order": 1},
		{"SK": "CARD#" + loggedCard, "ID": loggedCard, "Name": "SECRET-CARD", "Description": "SECRET-TEXT", "Order": 1000},
		{"SK": "TASK#" + loggedCard + "#" + loggedTask, "ID": loggedTask, "CardID": loggedCard, "Name": "SECRET-TASK", "Description": "SECRET-TEXT", "Status": "pending", "Order": 1000},
	} {
		fields["PK"] = loggedBoard
		table.Put(item(fields))
	}
	aws4 := httptest.NewServer(awsfake.Handler(func(op string, body map[string]any) (int, any) {
		if api.answer != nil {
			return api.answer(op)
		}
		user := map[string]any{"Attributes": []any{
			map[string]any{"Name": "sub", "Value": "secret-invitee"},
			map[string]any{"Name": "email", "Value": "secret-invitee@example.com"},
		}}
		switch op {
		case "AdminCreateUser":
			return 200, map[string]any{"User": user}
		case "InitiateAuth", "RespondToAuthChallenge":
			return 200, map[string]any{"Session": "SECRET-SESSION", "AuthenticationResult": map[string]any{"IdToken": "SECRET-ID-TOKEN", "RefreshToken": "SECRET-REFRESH-TOKEN"}}
		case "AdminSetUserPassword", "RevokeToken", "":
			return 200, map[string]any{}
		}
		// The table in memory doesn't know the condition of a cooldown.
		if key, _ := body["Item"].(map[string]any); key != nil && strings.Contains(fmt.Sprint(key["SK"]), "COOLDOWN") {
			return 200, map[string]any{}
		}
		return table.Respond(op, body)
	}))
	t.Cleanup(aws4.Close)
	cfg := aws.Config{
		Region: "us-east-1", BaseEndpoint: aws.String(aws4.URL), Credentials: aws.AnonymousCredentials{},
		RetryMaxAttempts: 1, APIOptions: []func(*smithymiddleware.Stack) error{requestlog.MeasureCalls, func(stack *smithymiddleware.Stack) error {
			return stack.Finalize.Add(smithymiddleware.FinalizeMiddlewareFunc("Panic", func(ctx context.Context, in smithymiddleware.FinalizeInput, next smithymiddleware.FinalizeHandler) (smithymiddleware.FinalizeOutput, smithymiddleware.Metadata, error) {
				if smithymiddleware.GetOperationName(ctx) == api.panicAt {
					panic("SECRET-TEXT")
				}
				return next.HandleFinalize(ctx, in)
			}), smithymiddleware.Before)
		}},
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, testIssuer, testClientID)
	db := dynamodb.NewFromConfig(cfg)
	api.sockets = realtime.NewHandler(cfg, db, "Skipli", aws4.URL, tokens)
	api.local = realtime.NewHandler(cfg, db, "Skipli", "", tokens)
	api.router = newRouter(db, cognitoidentityprovider.NewFromConfig(cfg), tokens, "us-east-1_test", testClientID, "Skipli",
		func(context.Context, string) bool { return true }, api.sockets, api.sockets, testDecoder, testCopies(),
		invitation.NewMailer(sesv2.NewFromConfig(cfg), db, "Skipli", "Skipli <secret-sender@example.com>", "https://skipli.test"))
	sign := func(id, email string) string {
		token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": testIssuer, "aud": testClientID, "exp": time.Now().Add(time.Hour).Unix(), "token_use": "id", "sub": id, "email": email,
		}).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	api.token, api.outsider = sign(loggedMember, "secret@example.com"), sign("6b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69", "secret-outsider@example.com")
	return api
}

func (a *loggedAPI) send(method, path, body, token string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = loggedAddress + ":4711"
	req.Header.Set("X-Forwarded-For", loggedAddress)
	if token != "" {
		req.Header.Set("Cookie", "id_token="+token+"; refresh_token=SECRET-REFRESH-TOKEN; __Host-private-access=SECRET-KEY")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return rec
}

// loggedRequests has a request for each route, in an order in which all succeed.
var loggedRequests = []struct{ route, path, body string }{
	{"GET /me", "/api/me", ""},
	{"PUT /me", "/api/me", `{"name":"SECRET-NAME"}`},
	{"GET /boards", "/api/boards", ""},
	{"POST /boards", "/api/boards", `{"name":"SECRET-NAME","description":"SECRET-TEXT"}`},
	{"PUT /boards/order", "/api/boards/order", `{"boardIds":["{board}"]}`},
	{"PUT /boards/favorites/order", "/api/boards/favorites/order", `{"boardIds":["{board}"]}`},
	{"GET /boards/{id}", "/api/boards/{board}", ""},
	{"GET /boards/{id}/presence", "/api/boards/{board}/presence", ""},
	{"PUT /boards/{id}", "/api/boards/{board}", `{"name":"SECRET-NAME","description":"SECRET-TEXT"}`},
	{"PUT /boards/{id}/favorite", "/api/boards/{board}/favorite", `{"favorite":true}`},
	{"POST /boards/{id}/invite", "/api/boards/{board}/invite", `{"email":"secret-invitee@example.com"}`},
	{"POST /boards/{boardId}/changes", "/api/boards/{board}/changes", `{"type":"updateCard","boardId":"{board}","cardId":"` + loggedCard + `","name":"SECRET-CARD"}`},
	{"DELETE /boards/{id}/members/{memberId}", "/api/boards/{board}/members/6b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69", ""},
	{"DELETE /boards/{id}", "/api/boards/{board}", ""},
	{"POST /auth/send", "/api/auth/send", `{"email":"secret@example.com"}`},
	{"POST /auth/verify", "/api/auth/verify", `{"email":"secret@example.com","code":"SECRET-CODE","session":"SECRET-SESSION"}`},
	{"POST /auth/refresh", "/api/auth/refresh", ""},
	{"POST /auth/signout", "/api/auth/signout", ""},
}

func refused(op string) (int, any) {
	return 400, map[string]any{"__type": "ValidationException", "message": "SECRET-NAME of secret@example.com is not a value for " + op}
}

func checkPrivate(t *testing.T, lines *logLines, api *loggedAPI) {
	t.Helper()
	for line := range strings.Lines(lines.String()) {
		for _, private := range []string{"secret", "example.com", loggedAddress, api.token, api.outsider, "eyJ"} {
			if strings.Contains(strings.ToLower(line), strings.ToLower(private)) {
				t.Errorf("the log holds %q: %s", private, line)
				break
			}
		}
	}
}

func TestEveryRouteLogsItsRequestAndNothingPersonal(t *testing.T) {
	registration := regexp.MustCompile(`HandleFunc\(\s*"([A-Z]+ /[^"]*)"`)
	var routes []string
	err := filepath.WalkDir("..", func(path string, file fs.DirEntry, err error) error {
		if err != nil || file.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "profiling") {
			return err
		}
		source, err := os.ReadFile(path)
		for _, match := range registration.FindAllStringSubmatch(string(source), -1) {
			routes = append(routes, match[1])
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var tested []string
	for _, request := range loggedRequests {
		tested = append(tested, request.route)
	}
	slices.Sort(routes)
	slices.Sort(tested)
	if !slices.Equal(routes, tested) {
		t.Fatalf("the API has the routes\n%v, but this test sends\n%v", routes, tested)
	}

	lines := collectLog(t)
	for name, c := range map[string]struct {
		token   func(*loggedAPI) string
		board   string
		answer  func(string) (int, any)
		body    string // instead of the route's
		headers map[string]string
		succeed bool
	}{
		"success":        {token: func(a *loggedAPI) string { return a.token }, succeed: true},
		"nobody":         {token: func(*loggedAPI) string { return "" }},
		"wrong token":    {token: func(*loggedAPI) string { return "SECRET.SECRET.SECRET" }},
		"outsider":       {token: func(a *loggedAPI) string { return a.outsider }},
		"AWS refuses":    {token: func(a *loggedAPI) string { return a.token }, answer: refused},
		"no JSON":        {token: func(a *loggedAPI) string { return a.token }, body: `{"name":"SECRET-NAME"SECRET`},
		"wrong types":    {token: func(a *loggedAPI) string { return a.token }, body: `{"name":["SECRET-NAME"],"email":5,"boardIds":"SECRET","favorite":"SECRET","cardId":{"SECRET":1}}`},
		"text as an id":  {token: func(a *loggedAPI) string { return a.token }, board: "SECRET-NAME"},
		"text as header": {token: func(a *loggedAPI) string { return a.token }, headers: map[string]string{"X-Request-Id": "SECRET", "X-Change-Id": "SECRET-NAME", "X-Amz-Cf-Id": "SECRET-NAME", "X-Session-Owner": "SECRET", "If-None-Match": "SECRET"}},
	} {
		t.Run(name, func(t *testing.T) {
			api := newLoggedAPI(t)
			api.answer = c.answer
			board := loggedBoard
			if c.board != "" {
				board = c.board
			}
			for _, request := range loggedRequests {
				method, _, _ := strings.Cut(request.route, " ")
				body := strings.ReplaceAll(request.body, "{board}", board)
				if c.body != "" && body != "" {
					body = c.body
				}
				rec := api.send(method, strings.ReplaceAll(request.path, "{board}", board)+"?email=secret@example.com", body, c.token(api), c.headers)
				if c.succeed && rec.Code >= 300 {
					t.Errorf("%s answered %d: %s", request.route, rec.Code, rec.Body)
				}
				checkPrivate(t, lines, api)

				found := lines.take(t, "request")
				if len(found) != 1 {
					t.Errorf("%s logged %d lines, want 1", request.route, len(found))
					continue
				}
				line := found[0]
				if line["route"] != request.route || line["status"] != float64(rec.Code) || line["request_id"] != rec.Header().Get("X-Request-Id") {
					t.Errorf("%s answered %d with the id %q, but logged %v", request.route, rec.Code, rec.Header().Get("X-Request-Id"), line)
				}
				if level := map[bool]string{false: "INFO", true: "ERROR"}[rec.Code >= 500]; line["level"] != level {
					t.Errorf("%s answered %d at the level %v", request.route, rec.Code, line["level"])
				}
			}
		})
	}
}

func TestARequestIsLoggedWithItsIds(t *testing.T) {
	lines := collectLog(t)
	api := newLoggedAPI(t)
	edge := "TgamWjTgamWjTgamWjTgamWjTgamWjTgamWjTgamWjTgamWjTgamWg=="
	rec := api.send("PUT", "/api/boards/"+loggedBoard, `{"name":"New"}`, api.token, map[string]string{
		"X-Request-Id": loggedRequest, "X-Change-Id": loggedChange, "X-Amz-Cf-Id": edge,
	})
	if got := rec.Header().Get("X-Request-Id"); got != loggedRequest {
		t.Errorf("answered with the id %q", got)
	}
	// Boards in memory log that their store fails, where the tests make it.
	all := slices.DeleteFunc(lines.take(t, ""), func(line map[string]any) bool {
		return line["msg"] == "failed to drop a board from memory, reading the table for it"
	})
	if len(all) != 2 || all[0]["msg"] != "broadcast" || all[1]["msg"] != "request" {
		t.Fatalf("logged %v, want the broadcast and the request", all)
	}
	for _, line := range all {
		for name, want := range map[string]any{
			"request_id": loggedRequest, "change_id": loggedChange, "edge_id": edge, "user_id": loggedMember, "board_id": loggedBoard,
		} {
			if line[name] != want {
				t.Errorf("%s has %s %v, want %v", line["msg"], name, line[name], want)
			}
		}
	}
	// The membership, the update, and the board's connections.
	if line := all[1]; line["aws_calls"] != 3.0 || line["aws_retries"] != 0.0 || line["aws_ms"].(float64) > line["ms"].(float64) {
		t.Errorf("logged %v, want 3 calls that took no longer than the request", line)
	}
}

func TestAnUnknownRouteIsLoggedByTheShapeOfItsPath(t *testing.T) {
	lines := collectLog(t)
	api := newLoggedAPI(t)
	api.send("POST", "/api/boards/"+loggedBoard+"/invite/secret?email=secret@example.com", "", api.token, nil)
	checkPrivate(t, lines, api)
	line := lines.take(t, "request")[0]
	if line["route"] != "none" || line["status"] != 404.0 || line["method"] != "POST" || line["path"] != "/boards/{id}/invite/{other}" {
		t.Errorf("logged %v", line)
	}
}

func TestSocketsAreLoggedWithoutAnythingPersonal(t *testing.T) {
	lines := collectLog(t)
	api := newLoggedAPI(t)
	event := func(route, token, board string) {
		t.Helper()
		_, err := api.sockets.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
			Headers:               map[string]string{"cookie": "id_token=" + token, "X-Forwarded-For": loggedAddress},
			QueryStringParameters: map[string]string{"boardId": board},
			Body:                  `{"action":"ping","text":"SECRET"}`,
			RequestContext:        events.APIGatewayWebsocketProxyRequestContext{RouteKey: route, ConnectionID: "c1", ConnectedAt: time.Now().Add(-time.Minute).UnixMilli()},
		})
		if err != nil {
			t.Error(err)
		}
		checkPrivate(t, lines, api)
	}
	want := func(message, level string, fields map[string]any) {
		t.Helper()
		found := lines.take(t, message)
		if len(found) != 1 || found[0]["level"] != level {
			t.Fatalf("logged %v, want one %s at %s", found, message, level)
		}
		for name, value := range fields {
			if found[0][name] != value {
				t.Errorf("%s has %s %v, want %v", message, name, found[0][name], value)
			}
		}
	}

	ids := map[string]any{"connection_id": "c1", "board_id": loggedBoard, "user_id": loggedMember, "status": 200.0}
	event("$connect", api.token, loggedBoard)
	want("socket_connected", "INFO", ids)
	event("$connect", api.outsider, loggedBoard)
	want("socket_refused", "INFO", map[string]any{"status": 403.0})
	event("$connect", api.token, "SECRET-NAME")
	want("socket_refused", "INFO", map[string]any{"status": 404.0, "board_id": nil})
	event("$default", "", "")
	lines.take(t, "")
	event("$disconnect", "", "")
	want("socket_closed", "INFO", map[string]any{"connection_id": "c1", "board_id": loggedBoard, "open_s": 60.0})
	api.answer = refused
	for _, route := range []string{"$connect", "$default", "$disconnect"} {
		event(route, api.token, loggedBoard)
	}
	want("socket_refused", "ERROR", map[string]any{"status": 500.0})
	api.answer = nil

	server := httptest.NewServer(api.local.ServeLocal(realtime.GatewayLimits))
	defer server.Close()
	dial := func(token string) *websocket.Conn {
		conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http")+"?boardId="+loggedBoard,
			&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + token}}})
		if (err == nil) != (token == api.token) {
			t.Fatalf("opened: %v", err)
		}
		return conn
	}
	waitFor := func(message string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !strings.Contains(lines.String(), `"`+message+`"`); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s was not logged: %s", message, lines)
			}
		}
		checkPrivate(t, lines, api)
	}
	dial(api.outsider)
	waitFor("socket_refused")
	want("socket_refused", "INFO", map[string]any{"status": 403.0})
	conn := dial(api.token)
	waitFor("socket_connected")
	want("socket_connected", "INFO", map[string]any{"board_id": loggedBoard, "user_id": loggedMember})
	conn.Write(context.Background(), websocket.MessageText, []byte(`{"action":"join","boardId":"SECRET-NAME","id":"SECRET"}`))
	waitFor("board_refused")
	want("board_refused", "INFO", map[string]any{"status": 404.0, "user_id": loggedMember, "board_id": nil})
	conn.Write(context.Background(), websocket.MessageText, []byte(`{"action":"join","boardId":"`+loggedBoard+`"}`))
	waitFor("board_joined")
	want("board_joined", "INFO", map[string]any{"status": 200.0, "user_id": loggedMember, "board_id": loggedBoard})
	conn.Close(websocket.StatusNormalClosure, "SECRET")
	waitFor("socket_closed")
	want("socket_closed", "INFO", map[string]any{"board_id": loggedBoard, "close_code": 1000.0, "limit": "none"})
}

// BatchGetItem is called before a local WebSocket is accepted, GetItem after.
func TestAPanicInASocketIsAnErrorWithItsStackAndIds(t *testing.T) {
	for _, operation := range []string{"BatchGetItem", "GetItem"} {
		for _, place := range []string{"Lambda", "server"} {
			t.Run(operation+" on a "+place, func(t *testing.T) {
				if copies := testCopies(); operation == "GetItem" && copies.store != nil && !copies.check {
					t.Skip("the membership is in memory")
				}
				lines := collectLog(t)
				api := newLoggedAPI(t)
				api.panicAt = operation
				if place == "Lambda" {
					func() {
						defer func() {
							if failure := recover(); failure != http.ErrAbortHandler {
								t.Errorf("ended with %v", failure)
							}
						}()
						api.sockets.Handle(context.Background(), events.APIGatewayWebsocketProxyRequest{
							Headers:               map[string]string{"cookie": "id_token=" + api.token},
							QueryStringParameters: map[string]string{"boardId": loggedBoard},
							RequestContext:        events.APIGatewayWebsocketProxyRequestContext{RouteKey: "$connect", ConnectionID: "c1"},
						})
					}()
				} else {
					server := httptest.NewUnstartedServer(api.local.ServeLocal(realtime.GatewayLimits))
					server.Config.ErrorLog = log.New(requestlog.ServerErrors{}, "", 0)
					server.Start()
					conn, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http")+"?boardId="+loggedBoard,
						&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"id_token=" + api.token}}})
					if err == nil {
						conn.Read(t.Context()) // until the server ends it
						conn.CloseNow()
					}
					for end := time.Now().Add(5 * time.Second); !strings.Contains(lines.String(), `"socket_refused"`) && time.Now().Before(end); {
						time.Sleep(5 * time.Millisecond)
					}
					server.Close()
				}
				checkPrivate(t, lines, api)
				found := slices.DeleteFunc(lines.take(t, ""), func(line map[string]any) bool { return line["level"] == "DEBUG" })
				if len(found) != 2 || found[0]["msg"] != "panic" || found[1]["msg"] != "socket_refused" || found[1]["status"] != 500.0 {
					t.Fatalf("logged %v, want the panic and the refusal", found)
				}
				for _, line := range found {
					if line["level"] != "ERROR" || line["user_id"] != loggedMember || line["board_id"] != loggedBoard || line["connection_id"] == nil || line["request_id"] == nil {
						t.Errorf("logged %v, want an error with its ids", line)
					}
				}
				if stack, _ := found[0]["stack"].(string); !strings.Contains(stack, "request_log_test.go") {
					t.Errorf("the stack doesn't show where it happened: %s", stack)
				}
			})
		}
	}
}
