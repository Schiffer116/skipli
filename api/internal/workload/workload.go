// Package workload is the traffic the API is measured with, without AWS: users
// with a token each, their boards, and the requests they send. Settings says
// how much of each there is. The small workload is that of
// benchmark/workload.js, which takes unchangedShare from the realistic one.
package workload

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	mathrand "math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

const (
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

	// Of opening a board:
	Unchanged bool // the browser holds the board as it is
	Live      bool // the app then connects a WebSocket and asks who is present
	board     int
}

// OpensBoard says whether the request is that of opening a board.
func (r Request) OpensBoard() bool {
	return r.Method == "GET" && r.Path == "/api/boards/"+boardID(r.board)
}

// Watching is what the app sends after a request that opens a board: the path
// of its WebSocket, and the request for who is present.
func Watching(opening Request) (socket string, presence Request) {
	return "/api/ws?boardId=" + boardID(opening.board), Request{
		Method: "GET", Path: opening.Path + "/presence", Status: 200, User: opening.User,
	}
}

// Workload is the users, boards and requests that follow from the settings.
// The same settings always give the same ones.
type Workload struct {
	Settings
	boards   []board
	boardsOf [][]int // by user
	words    []string
	session  int // requests in one
	stride   int
}

// board is one board; its number is also its rank by popularity.
type board struct {
	BoardSize
	members []int // the first is the owner
}

func (b board) tasks() int { return b.Cards * b.TasksPerCard }

// Kinds are the requests of the workload, as RequestShares names them.
var Kinds = []string{"Profile", "BoardList", "EditTask", "OpenBoard"}

func New(settings Settings) *Workload {
	w := &Workload{Settings: settings, boardsOf: make([][]int, settings.Users), stride: 25}
	for number := range settings.Users * settings.BoardsPerUser {
		// Multiples of these irrational numbers spread evenly over 0 to 1, so
		// boards of every popularity have all sizes and numbers of members.
		b := board{BoardSize: pick(settings.BoardSizes, fraction(number, math.Phi))}
		members := min(pick(settings.MembersPerBoard, fraction(number, math.Sqrt2)), settings.Users)
		r := random("members", number)
		for user := number % settings.Users; len(b.members) < members; user = r.IntN(settings.Users) {
			if !slices.Contains(b.members, user) {
				b.members = append(b.members, user)
				w.boardsOf[user] = append(w.boardsOf[user], number)
			}
		}
		w.boards = append(w.boards, b)
	}

	w.words = []string{"description"}
	r := random("words", 0)
	for len(w.words) < settings.Vocabulary {
		word := make([]byte, 2+r.IntN(9))
		for i := range word {
			word[i] = "etaoinshrdlucmfwypvbgk"[int(22*r.Float64()*r.Float64())]
		}
		w.words = append(w.words, string(word))
	}

	for _, share := range settings.RequestShares {
		w.session += share
	}
	// Without a common factor, so that every request of a session is reached.
	for greatestCommonDivisor(w.stride, w.session) != 1 {
		w.stride++
	}
	return w
}

func greatestCommonDivisor(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func fraction(n int, factor float64) float64 {
	_, part := math.Modf(float64(n) * factor)
	return part
}

// random is a source of numbers that are the same on every run.
func random(purpose string, number int) *mathrand.Rand {
	var seed uint64
	for _, letter := range purpose {
		seed = seed*31 + uint64(letter)
	}
	return mathrand.New(mathrand.NewPCG(seed, uint64(number)))
}

// Present is how many users have the app open when the load starts.
func (w *Workload) Present() int { return (w.Users + 1) / 2 }

// Opening is the request with which a user opens the app.
func (w *Workload) Opening(user int) Request { return w.request("Profile", user, 0, 0, 0) }

// Nth is the nth request of a load. The requests of a session's length in a row
// hold each kind exactly by its share.
func (w *Workload) Nth(n int) Request {
	r := random("requests", n)
	user := w.sender(n, r)
	choice := n % w.session * w.stride % w.session
	for _, kind := range Kinds {
		if choice >= w.RequestShares[kind] {
			choice -= w.RequestShares[kind]
			continue
		}
		number := w.choose(user, r)
		// An edit needs a board with tasks.
		for kind == "EditTask" && w.boards[number].tasks() == 0 {
			if !slices.ContainsFunc(w.boardsOf[user], func(b int) bool { return w.boards[b].tasks() > 0 }) {
				user = (user + 1) % w.Users
			}
			number = w.choose(user, r)
		}
		request := w.request(kind, user, number, r.IntN(max(1, w.boards[number].tasks())), n)
		if kind == "OpenBoard" {
			request.Unchanged, request.Live = r.Float64() < w.UnchangedShare, r.Float64() < w.LiveShare
		}
		return request
	}
	panic("the shares do not add up to a session")
}

// sender is a user new to the server, or else one of those present. As new
// ones come, as many of the earliest leave.
func (w *Workload) sender(n int, r *mathrand.Rand) int {
	if w.ReturningShare >= 1 {
		return r.IntN(w.Users)
	}
	arrived := func(n int) int { return int(float64(n) * (1 - w.ReturningShare)) }
	latest := w.Present() + arrived(n)
	if arrived(n+1) > arrived(n) {
		return latest % w.Users
	}
	return (latest - 1 - r.IntN(w.Present())) % w.Users
}

// choose is one of the user's boards, by popularity.
func (w *Workload) choose(user int, r *mathrand.Rand) int {
	weight := func(number int) float64 { return math.Pow(float64(number+1), -w.BoardPopularity) }
	total := 0.0
	for _, number := range w.boardsOf[user] {
		total += weight(number)
	}
	point := r.Float64() * total
	for _, number := range w.boardsOf[user] {
		if point -= weight(number); point < 0 {
			return number
		}
	}
	return w.boardsOf[user][0]
}

func (w *Workload) request(kind string, user, number, task, version int) Request {
	path := "/api/boards/" + boardID(number)
	switch kind {
	case "Profile":
		return Request{Method: "GET", Path: "/api/me", Status: 200, User: user}
	case "BoardList":
		return Request{Method: "GET", Path: "/api/boards", Status: 200, User: user}
	case "EditTask":
		// The app sends an edit only when the text differs.
		for range w.boards[number].tasks() {
			if w.description(number, task, version+1) != w.description(number, task, 0) {
				break
			}
			task = (task + 1) % w.boards[number].tasks()
		}
		body, _ := json.Marshal(map[string]string{
			"type": "updateTask", "boardId": boardID(number), "cardId": w.cardOf(number, task),
			"taskId": taskID(number, task), "description": w.description(number, task, version+1),
		})
		return Request{Method: "POST", Path: path + "/changes", Body: string(body), Status: 204, User: user}
	case "OpenBoard":
		return Request{Method: "GET", Path: path, Status: 200, User: user, board: number}
	}
	panic("no such request: " + kind)
}

// Served are requests that open boards before the count requests from the first
// one on, so that ServedShare of the opens among those find a board the server
// has served.
func (w *Workload) Served(first, count int) []Request {
	served := map[int]bool{}
	var openings []Request // of boards not served yet
	opens := 0
	for n := range first + count {
		request := w.Nth(n)
		if !request.OpensBoard() {
			continue
		}
		if n >= first {
			opens++
			if !served[request.board] {
				openings = append(openings, w.request("OpenBoard", request.User, request.board, 0, 0))
			}
		}
		served[request.board] = true
	}
	missing := int(w.ServedShare*float64(opens)) - (opens - len(openings))
	random("served", 0).Shuffle(len(openings), func(i, j int) { openings[i], openings[j] = openings[j], openings[i] })
	return openings[:min(max(0, missing), len(openings))]
}

// Sample is every kind of request on a board of each size, for comparing the
// answers of two builds. An edit comes before the board is opened.
func (w *Workload) Sample() []Request {
	var requests []Request
	for _, size := range w.BoardSizes {
		number := slices.IndexFunc(w.boards, func(b board) bool { return b.BoardSize == size.Value })
		if number < 0 {
			continue
		}
		requests = append(requests, w.On(number)...)
	}
	return requests
}

// On is one request of each kind by a board's owner, except an edit where
// there are no tasks.
func (w *Workload) On(number int) []Request {
	var requests []Request
	for _, kind := range Kinds {
		if kind != "EditTask" || w.boards[number].tasks() > 0 {
			requests = append(requests, w.request(kind, w.boards[number].members[0], number, 0, 0))
		}
	}
	return requests
}

// DatabaseDelay is how long DynamoDB takes for the nth call. Calls in a row have
// each delay by its share.
func (w *Workload) DatabaseDelay(n int) time.Duration {
	return time.Duration(pick(w.DatabaseDelays, fraction(n, math.Phi)) * float64(time.Millisecond))
}

// Socket is the path of the nth WebSocket, and the user who opens it.
func (w *Workload) Socket(n int) (path string, user int) {
	user = n % w.Users
	return "/api/ws?boardId=" + boardID(w.choose(user, random("sockets", n))), user
}

func identifier(kind string, board, item int) string {
	return fmt.Sprintf("%s0000000-0000-4000-8000-%06d%06d", kind, board, item)
}

func boardID(board int) string      { return identifier("a", board, 0) }
func cardID(board, card int) string { return identifier("b", board, card) }
func taskID(board, task int) string { return identifier("c", board, task) }
func userID(user int) string        { return identifier("d", user, 0) }
func email(user int) string         { return fmt.Sprintf("user%d@benchmark.invalid", user) }

func (w *Workload) cardOf(number, task int) string {
	return cardID(number, task/max(1, w.boards[number].TasksPerCard))
}

// escaped are what people write that is not a plain letter in JSON.
var escaped = []string{"\n", "\n- ", "\"urgent\"", "R&D", "<b>", "a\\b", "tiếng Việt", "–"}

// description is a task's text. Every version of it has the same length, so
// that boards do not grow under load.
func (w *Workload) description(board, task, version int) string {
	r := random("descriptions", board<<20|task)
	length := pick(w.DescriptionLengths, r.Float64())
	r = random("descriptions", version<<40|board<<20|task)
	text := fmt.Appendf(nil, "%.16f ", r.Float64())
	for len(text) < length {
		if r.Float64() < w.EscapedShare {
			text = append(text, escaped[r.IntN(len(escaped))]...)
		} else {
			// The square makes some words far more common than others.
			text = append(text, w.words[int(float64(len(w.words))*r.Float64()*r.Float64())]...)
		}
		text = append(text, ' ')
	}
	whole := strings.ToValidUTF8(string(text[:length]), "") // the cut may split a letter
	return whole + strings.Repeat(".", length-len(whole))
}

// Seed stores the boards, as the API writes them.
func (w *Workload) Seed(table *awsfake.Table) {
	s := func(v string) any { return map[string]any{"S": v} }
	n := func(v int) any { return map[string]any{"N": fmt.Sprint(v)} }
	const created = 1767000000000
	for number, b := range w.boards {
		id := boardID(number)
		for _, member := range b.members {
			table.Put(map[string]any{
				"PK": s(id), "SK": s("MEMBER#" + userID(member)), "Member": s(userID(member)),
				"Email": s(email(member)), "Order": n(created + number),
			})
		}
		table.PutLater(id, func() []map[string]any {
			items := []map[string]any{{
				"PK": s(id), "SK": s("META"), "ID": s(id), "Owner": s(userID(b.members[0])),
				"Name": s(fmt.Sprint("Board ", number)), "Description": s("Generated for a Benchmark"),
			}}
			for card := range b.Cards {
				items = append(items, map[string]any{
					"PK": s(id), "SK": s("CARD#" + cardID(number, card)), "ID": s(cardID(number, card)),
					"Name": s(fmt.Sprint("Card ", card)), "Description": s(""),
					"CreatedAt": s("2026-01-01T00:00:00.000Z"), "Order": n((card + 1) * 1000),
				})
			}
			for task := range b.tasks() {
				card := w.cardOf(number, task)
				items = append(items, map[string]any{
					"PK": s(id), "SK": s("TASK#" + card + "#" + taskID(number, task)), "ID": s(taskID(number, task)),
					"CardID": s(card), "Name": s(fmt.Sprint("Task ", task)), "Description": s(w.description(number, task, 0)),
					"Status": s("pending"), "Order": n((task%b.TasksPerCard + 1) * 1000),
				})
			}
			return items
		})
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

// Token returns a user's identity token, with the claims Cognito gives.
func (s Signer) Token(user int) (string, error) {
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": Issuer, "aud": ClientID, "token_use": "id",
		"sub": userID(user), "email": email(user), "email_verified": true,
		"cognito:username": userID(user), "origin_jti": identifier("e", user, 1),
		"event_id": identifier("e", user, 2), "jti": identifier("e", user, 3),
		"auth_time": now.Unix(), "iat": now.Unix(), "exp": now.Add(24 * time.Hour).Unix(),
	})
	token.Header["kid"] = keyID
	return token.SignedString(s.key)
}
