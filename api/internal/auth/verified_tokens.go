package auth

import (
	"crypto/sha256"
	"sync"
	"time"
)

// verifiedTokens remembers the tokens found valid, so that the signature of each
// is checked once. A browser sends the same token with every request until it
// expires, and nothing that Verify checks but the expiry can change meanwhile.
//
// It knows a token only by the SHA-256 of all of it, signature included, so an
// altered one is unknown, and a copy of the memory holds no token.
type verifiedTokens struct {
	limit int // of each of the two maps

	mu sync.Mutex
	// Once recent is full it becomes older, whose tokens are forgotten. One that
	// is still in use moves to recent first.
	recent, older map[tokenHash]verifiedToken
}

type tokenHash [sha256.Size]byte

type verifiedToken struct {
	user    User
	expires time.Time
}

// verifiedTokenLimit allows some 40,000 tokens in both maps, in about 10 MB.
const verifiedTokenLimit = 20_000

func newVerifiedTokens(limit int) *verifiedTokens {
	return &verifiedTokens{limit: limit, recent: map[tokenHash]verifiedToken{}}
}

// user is whose token it is, if it is remembered and has not expired.
func (v *verifiedTokens) user(hash tokenHash) (User, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	token, ok := v.recent[hash]
	if !ok {
		if token, ok = v.older[hash]; ok {
			v.put(hash, token)
		}
	}
	if !ok || !time.Now().Before(token.expires) {
		return User{}, false
	}
	return token.user, true
}

func (v *verifiedTokens) add(hash tokenHash, token verifiedToken) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.put(hash, token)
}

func (v *verifiedTokens) put(hash tokenHash, token verifiedToken) {
	if len(v.recent) >= v.limit {
		v.recent, v.older = map[tokenHash]verifiedToken{}, v.recent
	}
	v.recent[hash] = token
}
