package server

import (
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/board"
)

// testDecoder is what BOARD_DECODER names: `make test` runs these tests with
// each decoder.
var testDecoder = func() board.Decoder {
	decoder, err := board.ParseDecoder(os.Getenv("BOARD_DECODER"))
	if err != nil {
		panic(err)
	}
	return decoder
}()

// Switching the decoder changes nothing a browser can see, so the copies it
// holds stay valid too.
func TestDecodersGiveTheSameAnswer(t *testing.T) {
	texts := []string{"", "plain", `a "quote", a \ and a /`, "ends in \\", "line\nbreak\ttab \x00\x1f", "Zoë 🎉 \u2028 <b>&amp;</b>", `{"S":"x"}`, strings.Repeat("long ", 1400)}
	orders := []string{"1000", "-7", "0.5", "1000.0000001", "1E+3", "99999999999999999999", "1000"}
	table := awsfake.NewTable()
	put := func(sk string, attributes map[string]any) {
		stored := map[string]any{"PK": map[string]any{"S": "b1"}, "SK": map[string]any{"S": sk}}
		for name, value := range attributes {
			if name == "Order" {
				stored[name] = map[string]any{"N": value}
			} else {
				stored[name] = map[string]any{"S": value}
			}
		}
		table.Put(stored)
	}
	put("META", map[string]any{"ID": "b1", "Owner": "u-member", "Name": texts[5], "Description": texts[4]})
	put("MEMBER#u-member", map[string]any{"Member": "u-member", "Email": "u-member@example.com", "Order": "1"})
	put("MEMBER#u-second", map[string]any{"Member": "u-second", "Email": "second@example.com"})
	put("CARD#empty", map[string]any{"ID": "empty", "Name": "No description or order"})
	for card := range 4 {
		id := fmt.Sprint("c", card)
		put("CARD#"+id, map[string]any{"ID": id, "Name": texts[card], "Description": texts[card+4], "Order": orders[card]})
		for number := range 400 {
			task := fmt.Sprint("t", number)
			put("TASK#"+id+"#"+task, map[string]any{"ID": task, "CardID": id, "Name": texts[number%7], "Description": texts[number%8],
				"Status": "pending", "Order": orders[number%7], "Unknown": "an attribute that no decoder knows"})
		}
	}
	put("TASK#gone#t", map[string]any{"ID": "t", "CardID": "gone", "Name": "of a deleted card"})

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	verifier := auth.NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, testIssuer, testClientID)
	answers := map[board.Decoder]*httptest.ResponseRecorder{}
	for _, decoder := range []board.Decoder{board.DirectDecoder, board.SDKDecoder} {
		fake := awsfake.New(t, table.Respond)
		router := newRouter(fake.DynamoDB(), nil, verifier, "us-east-1_test", testClientID, "Skipli", nil, noBroadcast{}, noBroadcast{}, decoder, testCopies(), nil)
		req := httptest.NewRequest("GET", boardPath, nil)
		req.AddCookie(&http.Cookie{Name: "id_token", Value: signToken(t, key, "u-member")})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("ETag") == "" {
			t.Fatalf("%s: got %d %v", decoder, rec.Code, rec.Header())
		}
		if queries := len(fake.Calls("Query")); queries < 2 {
			t.Fatalf("%s: read %d page, want several", decoder, queries)
		}
		answers[decoder] = rec
	}
	direct, sdk := answers[board.DirectDecoder], answers[board.SDKDecoder]
	if direct.Body.String() != sdk.Body.String() {
		t.Error("the bodies differ")
	}
	if got, want := direct.Header().Get("ETag"), sdk.Header().Get("ETag"); got != want {
		t.Errorf("entity tag %s, but %s from the SDK's decoder", got, want)
	}
}
