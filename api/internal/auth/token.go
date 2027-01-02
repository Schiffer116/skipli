package auth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Schiffer116/skipli/api/internal/requestlog"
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
	verified *verifiedTokens // nil unless RememberVerified was called
}

func NewTokenVerifier(ctx context.Context, region, poolID, clientID string) (*TokenVerifier, error) {
	issuer := fmt.Sprintf("https://cognito-idp.%s.amazonaws.com/%s", region, poolID)
	keys, err := fetchKeys(ctx, issuer+"/.well-known/jwks.json")
	if err != nil {
		return nil, err
	}
	return NewTokenVerifierWithKeyfunc(keys.Keyfunc, issuer, clientID), nil
}

// fetchKeys fetches the signing keys, and again each hour and for a token signed
// with an unknown one. If that fails, it goes on with the keys it has, or none.
func fetchKeys(ctx context.Context, url string) (keyfunc.Keyfunc, error) {
	var fetched atomic.Pointer[keyfunc.Keyfunc] // nil during the first attempt
	keys, err := keyfunc.NewDefaultOverrideCtx(ctx, []string{url}, keyfunc.Override{
		RefreshErrorHandlerFunc: func(string) func(context.Context, error) {
			return func(ctx context.Context, err error) {
				if keys := fetched.Load(); keys == nil || !hasKeys(ctx, *keys) {
					requestlog.Error(ctx, "no signing keys, so nobody counts as signed in", err)
					return
				}
				// A Lambda is frozen between requests, so a refresh often times out
				// on waking. The keys from before stay in use.
				requestlog.Warn(ctx, "failed to refresh the signing keys", err)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	fetched.Store(&keys)
	return keys, nil
}

func hasKeys(ctx context.Context, keys keyfunc.Keyfunc) bool {
	// The context has often expired, which is why the refresh failed.
	all, err := keys.Storage().KeyReadAll(context.WithoutCancel(ctx))
	return err == nil && len(all) > 0
}

// NewTokenVerifierWithKeyfunc is NewTokenVerifier with the signing keys
// supplied directly instead of fetched from the user pool, so tests can
// verify tokens they sign themselves.
func NewTokenVerifierWithKeyfunc(keys jwt.Keyfunc, issuer, clientID string) *TokenVerifier {
	return &TokenVerifier{keys: keys, issuer: issuer, clientID: clientID}
}

// RememberVerified has the signature of each token checked only once. Whether it
// has expired is still checked every time. A token found valid stays so until it
// expires, at most an hour, even if its signing key is withdrawn. Call it before
// the first Verify.
func (t *TokenVerifier) RememberVerified() {
	t.verified = newVerifiedTokens(verifiedTokenLimit)
}

// Verify returns the user that a valid token names.
func (t *TokenVerifier) Verify(tokenString string) (User, error) {
	if t.verified == nil {
		token, err := t.check(tokenString)
		return token.user, err
	}
	hash := tokenHash(sha256.Sum256([]byte(tokenString)))
	if user, ok := t.verified.user(hash); ok {
		return user, nil
	}
	token, err := t.check(tokenString)
	if err != nil {
		return User{}, err
	}
	t.verified.add(hash, token)
	return token.user, nil
}

// check verifies a token from its text and the signing keys alone.
func (t *TokenVerifier) check(tokenString string) (verifiedToken, error) {
	token, err := jwt.Parse(tokenString, t.keys,
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(t.issuer),
		jwt.WithAudience(t.clientID),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !token.Valid {
		return verifiedToken{}, fmt.Errorf("invalid token: %w", err)
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || claims["token_use"] != "id" {
		return verifiedToken{}, fmt.Errorf("invalid token claims")
	}

	id, _ := claims["sub"].(string)
	email, _ := claims["email"].(string)
	if id == "" || email == "" {
		return verifiedToken{}, fmt.Errorf("invalid token claims")
	}

	expires, err := claims.GetExpirationTime()
	if err != nil {
		return verifiedToken{}, fmt.Errorf("invalid token claims: %w", err)
	}

	return verifiedToken{User{ID: id, Email: email}, expires.Time}, nil
}

func (t *TokenVerifier) VerifyCookies(cookieHeader string) (User, error) {
	req := &http.Request{Header: http.Header{"Cookie": {cookieHeader}}}
	tokenString, ok := cookieValue(req, idTokenCookie)
	if !ok {
		return User{}, fmt.Errorf("missing token")
	}
	return t.Verify(tokenString)
}

// SessionOwnerHeader carries the id of the person a request is made for, if the
// app knows. Someone else may have signed in since, in another tab of the same
// browser, which shares its cookies.
const SessionOwnerHeader = "X-Session-Owner"

// Is says whether the user is the person a request names as the owner of its
// session. Older apps and skipli-cli name nobody, which any user is.
func (u User) Is(owner string) bool {
	return owner == "" || owner == u.ID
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

// RequireAuth answers 401 without a session, and 412 with one that isn't of the
// person the request is made for. An answer to that person says so in the same
// header, which tells the app that the session was checked.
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
		requestlog.SetUser(req.Context(), user.ID)

		if owner := req.Header.Get(SessionOwnerHeader); owner != "" {
			if !user.Is(owner) {
				http.Error(w, "someone else is signed in", http.StatusPreconditionFailed)
				return
			}
			w.Header().Set(SessionOwnerHeader, user.ID)
		}

		next(w, req.WithContext(ContextWithUser(req.Context(), user)))
	}
}
