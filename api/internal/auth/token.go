package auth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

const (
	idTokenCookie      = "id_token"
	refreshTokenCookie = "refresh_token"
	idTokenPath        = "/api"
	// The refresh token goes to every /api/auth route, so signing out can
	// revoke it. Sessions started before it moved still hold it under
	// legacyRefreshPath until they sign in again, sign out or it expires.
	refreshPath       = "/api/auth"
	legacyRefreshPath = "/api/auth/refresh"
)

func setCookie(w http.ResponseWriter, name, value, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func cookieValue(req *http.Request, name string) (string, bool) {
	c, err := req.Cookie(name)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

type TokenVerifier struct {
	keys     jwt.Keyfunc
	issuer   string
	clientID string

	mu sync.RWMutex
	// verified are the tokens found valid, by the SHA-256 of the whole token.
	verified map[[sha256.Size]byte]verifiedToken
}

type verifiedToken struct {
	user    User
	expires time.Time
}

// maxVerified bounds the memory of verified to a few megabytes.
const maxVerified = 10_000

func NewTokenVerifier(ctx context.Context, region, poolID, clientID string) (*TokenVerifier, error) {
	issuer := fmt.Sprintf("https://cognito-idp.%s.amazonaws.com/%s", region, poolID)
	keys, err := keyfunc.NewDefaultCtx(ctx, []string{issuer + "/.well-known/jwks.json"})
	if err != nil {
		return nil, err
	}
	return NewTokenVerifierWithKeyfunc(keys.Keyfunc, issuer, clientID), nil
}

// NewTokenVerifierWithKeyfunc is NewTokenVerifier with the signing keys
// supplied directly instead of fetched from the user pool, so tests can
// verify tokens they sign themselves.
func NewTokenVerifierWithKeyfunc(keys jwt.Keyfunc, issuer, clientID string) *TokenVerifier {
	return &TokenVerifier{keys: keys, issuer: issuer, clientID: clientID, verified: map[[sha256.Size]byte]verifiedToken{}}
}

// Verify returns the user a valid token names. A browser sends the same token
// with every request until it expires, so its signature, which can't change,
// is checked once; whether it has expired is checked every time.
func (t *TokenVerifier) Verify(tokenString string) (User, error) {
	key := sha256.Sum256([]byte(tokenString))
	t.mu.RLock()
	known, ok := t.verified[key]
	t.mu.RUnlock()
	if ok && time.Now().Before(known.expires) {
		return known.user, nil
	}

	user, expires, err := t.verify(tokenString)
	if err != nil {
		return User{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.verified) >= maxVerified {
		clear(t.verified)
	}
	t.verified[key] = verifiedToken{user, expires}
	return user, nil
}

func (t *TokenVerifier) verify(tokenString string) (User, time.Time, error) {
	token, err := jwt.Parse(tokenString, t.keys,
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(t.issuer),
		jwt.WithAudience(t.clientID),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !token.Valid {
		return User{}, time.Time{}, fmt.Errorf("invalid token: %w", err)
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || claims["token_use"] != "id" {
		return User{}, time.Time{}, fmt.Errorf("invalid token claims")
	}

	id, _ := claims["sub"].(string)
	email, _ := claims["email"].(string)
	if id == "" || email == "" {
		return User{}, time.Time{}, fmt.Errorf("invalid token claims")
	}

	expires, err := claims.GetExpirationTime()
	if err != nil {
		return User{}, time.Time{}, fmt.Errorf("invalid token claims: %w", err)
	}
	return User{ID: id, Email: email}, expires.Time, nil
}

func (t *TokenVerifier) VerifyCookies(cookieHeader string) (User, error) {
	req := &http.Request{Header: http.Header{"Cookie": {cookieHeader}}}
	tokenString, ok := cookieValue(req, idTokenCookie)
	if !ok {
		return User{}, fmt.Errorf("missing token")
	}
	return t.Verify(tokenString)
}

type contextKey int

const userContextKey contextKey = iota

func ContextWithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, userContextKey, user)
}

func UserFromContext(ctx context.Context) (User, bool) {
	user, ok := ctx.Value(userContextKey).(User)
	return user, ok
}

func (t *TokenVerifier) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		tokenString, ok := cookieValue(req, idTokenCookie)
		if !ok {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}

		user, err := t.Verify(tokenString)
		if err != nil {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}

		next(w, req.WithContext(ContextWithUser(req.Context(), user)))
	}
}
