// Package workload is the request mix and test data of
// benchmark/workload.js, for measuring the API without AWS.
package workload

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	mathrand "math/rand/v2"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

const (
	userCount         = 50
	boardsPerUser     = 2
	cardsPerBoard     = 5
	tasksPerCard      = 10
	descriptionLength = 120

	boardCount    = userCount * boardsPerUser
	tasksPerBoard = cardsPerBoard * tasksPerCard

	// PoolID and ClientID name the user pool the tokens claim to come from.
	PoolID   = "us-east-1_measurement"
	ClientID = "measurement-client"
	Issuer   = "https://cognito-idp.us-east-1.amazonaws.com/" + PoolID
	keyID    = "measurement-key"
)

// Request is one request of the workload, sent by the numbered user.
type Request struct {
	Method string
	Path   string
	Body   string
	Status int // of a successful answer
	User   int
}

// Kinds are the requests of the workload. Shares are out of the 63 requests
// of a session.
var Kinds = []struct {
	Name  string
	Share int
	New   func(board, task int) Request
}{
	{"Profile", 1, func(board, _ int) Request {
		return Request{Method: "GET", Path: "/api/me", Status: 200, User: board % userCount}
	}},
	{"BoardList", 1, func(board, _ int) Request {
		return Request{Method: "GET", Path: "/api/boards", Status: 200, User: board % userCount}
	}},
	{"EditTask", 12, func(board, task int) Request {
		body := fmt.Sprintf(`{"type":"updateTask","boardId":%q,"cardId":%q,"taskId":%q,"description":%q}`,
			boardID(board), cardID(board, task/tasksPerCard), taskID(board, task), description(mathrand.Float64()))
		return Request{Method: "POST", Path: "/api/boards/" + boardID(board) + "/changes", Body: body, Status: 204, User: board % userCount}
	}},
	{"OpenBoard", 49, func(board, _ int) Request {
		return Request{Method: "GET", Path: "/api/boards/" + boardID(board), Status: 200, User: board % userCount}
	}},
}

// Nth is the nth request of a load: a random board and task, but every 63
// requests in a row hold each kind exactly by its share, so that two
// measurements do not differ in what they asked for.
func Nth(n int) Request {
	const session, stride = 63, 25 // without a common factor, so all are reached
	choice := n % session * stride % session
	for _, kind := range Kinds {
		if choice < kind.Share {
			return kind.New(mathrand.IntN(boardCount), mathrand.IntN(tasksPerBoard))
		}
		choice -= kind.Share
	}
	panic("the shares do not add up to a session")
}

func identifier(kind string, board, item int) string {
	return fmt.Sprintf("%s0000000-0000-4000-8000-%06d%06d", kind, board, item)
}

func boardID(board int) string      { return identifier("a", board, 0) }
func cardID(board, card int) string { return identifier("b", board, card) }
func taskID(board, task int) string { return identifier("c", board, task) }
func userID(user int) string        { return identifier("d", user, 0) }
func email(user int) string         { return fmt.Sprintf("user%d@benchmark.invalid", user) }

// description varies its start, as in workload.js.
func description(start float64) string {
	text := fmt.Sprint(start, " ")
	return (text + strings.Repeat("description ", descriptionLength/12+1))[:descriptionLength]
}

// AllUsers is how many users the workload has.
const AllUsers = userCount

// Seed stores the boards of the first users, as the API writes them.
func Seed(table *awsfake.Table, users int) {
	s := func(v string) any { return map[string]any{"S": v} }
	n := func(v int) any { return map[string]any{"N": fmt.Sprint(v)} }
	const created = 1767000000000
	for board := range boardCount {
		id, owner := boardID(board), board%userCount
		if owner >= users {
			continue
		}
		table.Put(map[string]any{
			"PK": s(id), "SK": s("META"), "ID": s(id), "Owner": s(userID(owner)),
			"Name": s(fmt.Sprint("Board ", board)), "Description": s("Generated for a Benchmark"),
		})
		table.Put(map[string]any{
			"PK": s(id), "SK": s("MEMBER#" + userID(owner)), "Member": s(userID(owner)),
			"Email": s(email(owner)), "Order": n(created + board),
		})
		for card := range cardsPerBoard {
			table.Put(map[string]any{
				"PK": s(id), "SK": s("CARD#" + cardID(board, card)), "ID": s(cardID(board, card)),
				"Name": s(fmt.Sprint("Card ", card)), "Description": s(""),
				"CreatedAt": s("2026-01-01T00:00:00.000Z"), "Order": n((card + 1) * 1000),
			})
		}
		for task := range tasksPerBoard {
			card := cardID(board, task/tasksPerCard)
			table.Put(map[string]any{
				"PK": s(id), "SK": s("TASK#" + card + "#" + taskID(board, task)), "ID": s(taskID(board, task)),
				"CardID": s(card), "Name": s(fmt.Sprint("Task ", task)), "Description": s(description(1 / float64(board*tasksPerBoard+task+3))),
				"Status": s("pending"), "Order": n((task%tasksPerCard + 1) * 1000),
			})
		}
	}
}

// Signer signs identity tokens as the user pool would.
type Signer struct{ key *rsa.PrivateKey }

func NewSigner() (Signer, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	return Signer{key}, err
}

func (s Signer) PublicKey() *rsa.PublicKey { return &s.key.PublicKey }

// KeySet is the user pool's jwks.json.
func (s Signer) KeySet() []byte {
	encode := base64.RawURLEncoding.EncodeToString
	out, _ := json.Marshal(map[string]any{"keys": []any{map[string]string{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": keyID,
		"n": encode(s.key.N.Bytes()), "e": encode(big.NewInt(int64(s.key.E)).Bytes()),
	}}})
	return out
}

// Tokens returns each user's identity token, with the claims Cognito gives.
func (s Signer) Tokens() ([]string, error) {
	tokens := make([]string, userCount)
	now := time.Now()
	for user := range tokens {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": Issuer, "aud": ClientID, "token_use": "id",
			"sub": userID(user), "email": email(user), "email_verified": true,
			"cognito:username": userID(user), "origin_jti": identifier("e", user, 1),
			"event_id": identifier("e", user, 2), "jti": identifier("e", user, 3),
			"auth_time": now.Unix(), "iat": now.Unix(), "exp": now.Add(24 * time.Hour).Unix(),
		})
		token.Header["kid"] = keyID
		signed, err := token.SignedString(s.key)
		if err != nil {
			return nil, err
		}
		tokens[user] = signed
	}
	return tokens, nil
}
