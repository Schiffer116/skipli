package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyChecksASignatureOnceAndTheExpiryEveryTime(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		signatures := 0
		tokens := NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { signatures++; return &key.PublicKey, nil }, "issuer", "client")
		sign := func(user string) string {
			token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
				"iss": "issuer", "aud": "client", "token_use": "id", "sub": user, "email": user + "@example.com",
				"exp": time.Now().Add(time.Hour).Unix(),
			}).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		ann, bea := sign("ann"), sign("bea")

		for range 3 {
			for token, want := range map[string]string{ann: "ann", bea: "bea"} {
				if user, err := tokens.Verify(token); err != nil || user != (User{ID: want, Email: want + "@example.com"}) {
					t.Errorf("got %v, %v, want %s", user, err, want)
				}
			}
		}
		if signatures != 2 {
			t.Errorf("checked %d signatures of 2 tokens", signatures)
		}

		// Bea's claims with Ann's signature, after both were found valid.
		forged := bea[:strings.LastIndex(bea, ".")] + ann[strings.LastIndex(ann, "."):]
		if user, err := tokens.Verify(forged); err == nil {
			t.Errorf("a forged token gave %v", user)
		}

		time.Sleep(time.Hour - time.Second)
		if _, err := tokens.Verify(ann); err != nil {
			t.Errorf("a second before it expires: %v", err)
		}
		time.Sleep(time.Second)
		if user, err := tokens.Verify(ann); err == nil {
			t.Errorf("an expired token gave %v", user)
		}
	})
}

func TestVerifiedTokensAreBounded(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, "issuer", "client")
	for n := range maxVerified {
		tokens.verified[[32]byte{byte(n), byte(n >> 8)}] = verifiedToken{}
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "issuer", "aud": "client", "token_use": "id", "sub": "ann", "email": "ann@example.com",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Verify(token); err != nil {
		t.Fatal(err)
	}
	if got := len(tokens.verified); got != 1 {
		t.Errorf("keeps %d tokens, want the full map cleared for the new one", got)
	}
}
