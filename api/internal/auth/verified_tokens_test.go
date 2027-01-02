package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"maps"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// tokenPool signs tokens and counts how often a signature is checked.
type tokenPool struct {
	key    *rsa.PrivateKey
	mu     sync.Mutex
	checks int
}

func newTokenPool(t *testing.T) *tokenPool {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &tokenPool{key: key}
}

func (p *tokenPool) verifier(remember bool) *TokenVerifier {
	tokens := NewTokenVerifierWithKeyfunc(func(*jwt.Token) (any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.checks++
		return &p.key.PublicKey, nil
	}, "pool", "client")
	if remember {
		tokens.RememberVerified()
	}
	return tokens
}

// sign makes a token of a user that is valid for an hour, but for the changes.
func (p *tokenPool) sign(t *testing.T, user string, changes jwt.MapClaims) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": "pool", "aud": "client", "token_use": "id", "sub": user, "email": user + "@example.com",
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	maps.Copy(claims, changes)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestRememberedTokensAreCheckedOnceAndExpire(t *testing.T) {
	pool := newTokenPool(t)
	synctest.Test(t, func(t *testing.T) {
		tokens := pool.verifier(true)
		ann, bea := pool.sign(t, "ann", nil), pool.sign(t, "bea", nil)
		for range 3 {
			for token, name := range map[string]string{ann: "ann", bea: "bea"} {
				if user, err := tokens.Verify(token); err != nil || user != (User{ID: name, Email: name + "@example.com"}) {
					t.Errorf("got %v, %v, want %s", user, err, name)
				}
			}
		}
		if pool.checks != 2 {
			t.Errorf("checked %d signatures of 2 tokens", pool.checks)
		}

		time.Sleep(time.Hour - time.Second)
		if _, err := tokens.Verify(ann); err != nil {
			t.Errorf("a second before it expires: %v", err)
		}
		if pool.checks != 2 {
			t.Error("the token was forgotten, so its remembered expiry is not what is tested")
		}
		time.Sleep(time.Second)
		if user, err := tokens.Verify(ann); err == nil {
			t.Errorf("an expired token gave %v", user)
		}
	})
}

// Each bad token is refused with the same error whether or not tokens are
// remembered, also right after the good ones it is made from, and when repeated.
func TestRememberingTokensAcceptsNoOthers(t *testing.T) {
	pool, stranger := newTokenPool(t), newTokenPool(t)
	ann, bea := pool.sign(t, "ann", nil), pool.sign(t, "bea", nil)
	part := func(token string, n int) string { return strings.Split(token, ".")[n] }
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"iss": "pool", "aud": "client", "token_use": "id", "sub": "ann", "email": "ann@example.com",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}

	// Of the same length, and different only near the end of the signature.
	end := len(ann) - 10
	altered := ann[:end] + "A" + ann[end+1:]
	if altered == ann {
		altered = ann[:end] + "B" + ann[end+1:]
	}

	bad := map[string]string{
		"expired":                 pool.sign(t, "ann", jwt.MapClaims{"exp": time.Now().Add(-time.Second).Unix()}),
		"without expiry":          pool.sign(t, "ann", jwt.MapClaims{"exp": nil}),
		"another client":          pool.sign(t, "ann", jwt.MapClaims{"aud": "other"}),
		"another pool":            pool.sign(t, "ann", jwt.MapClaims{"iss": "other"}),
		"an access token":         pool.sign(t, "ann", jwt.MapClaims{"token_use": "access"}),
		"another key":             stranger.sign(t, "ann", nil),
		"another's claims":        part(ann, 0) + "." + part(bea, 1) + "." + part(ann, 2),
		"no signature":            part(ann, 0) + "." + part(ann, 1) + ".",
		"unsigned":                unsigned,
		"altered signature":       altered,
		"one character too many":  ann + "A",
		"one character too short": ann[:len(ann)-1],
		"empty":                   "",
	}
	plain, remembering := pool.verifier(false), pool.verifier(true)
	for _, token := range []string{ann, bea} {
		for _, tokens := range []*TokenVerifier{plain, remembering} {
			if _, err := tokens.Verify(token); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, token := range bad {
		_, want := plain.Verify(token)
		if want == nil {
			t.Fatalf("%s: accepted without remembering", name)
		}
		for range 2 {
			if user, err := remembering.Verify(token); err == nil || err.Error() != want.Error() || user != (User{}) {
				t.Errorf("%s: got %v, %v, want %v", name, user, err, want)
			}
		}
	}
	if got := len(remembering.verified.recent); got != 2 {
		t.Errorf("remembers %d tokens, want the 2 valid ones", got)
	}
}

func TestRememberedTokensAreBounded(t *testing.T) {
	const limit = 10
	v := newVerifiedTokens(limit)
	hash := func(n int) tokenHash { return sha256.Sum256([]byte{byte(n), byte(n >> 8)}) }
	token := verifiedToken{User{ID: "ann"}, time.Now().Add(time.Hour)}
	v.add(hash(0), token)
	for n := 1; n <= 20*limit; n++ {
		v.add(hash(n), token)
		if got := len(v.recent) + len(v.older); got > 2*limit {
			t.Fatalf("remembers %d tokens after %d, want at most %d", got, n, 2*limit)
		}
		if _, ok := v.user(hash(n)); !ok {
			t.Fatalf("token %d was forgotten at once", n)
		}
		// Used all the time, so never forgotten.
		if _, ok := v.user(hash(0)); !ok {
			t.Fatalf("forgot the token in use after %d others", n)
		}
	}
	if _, ok := v.user(hash(1)); ok {
		t.Error("still remembers a token that was not used for long")
	}
}

func TestTokensAreRememberedForManyAtOnce(t *testing.T) {
	pool := newTokenPool(t)
	tokens := pool.verifier(true)
	tokens.verified = newVerifiedTokens(2) // so that they are forgotten all the time
	signed := map[string]string{}
	for _, name := range []string{"ann", "bea", "cem", "dana", "eve", "finn"} {
		signed[name] = pool.sign(t, name, nil)
	}
	var people sync.WaitGroup
	for range 4 {
		for name, token := range signed {
			people.Go(func() {
				for range 20 {
					if user, err := tokens.Verify(token); err != nil || user.ID != name {
						t.Errorf("got %v, %v, want %s", user, err, name)
					}
				}
			})
		}
	}
	people.Wait()
}
