package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"auc/backend/internal/platform/httpx"
)

// User is the authenticated user attached to a request.
type User struct {
	ID   string
	Role string
}

// IsAdmin reports whether the user holds the admin role.
func (u User) IsAdmin() bool { return u.Role == "admin" }

type ctxKey struct{}

// UserFrom returns the user attached by Sessions.Attach.
func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

// WithUser attaches a user to ctx (used by tests of handlers further up).
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// SessionOptions tune Sessions.
type SessionOptions struct {
	Secure     bool          // Secure cookies and the __Host- prefix (any https deployment)
	TTL        time.Duration // sliding lifetime; default 30 days
	TouchEvery time.Duration // how often a used session is extended; default 1 hour
	CacheTTL   time.Duration // in-process cache of lookups; default 30 s (ADR-0011)
}

// Sessions issues and checks opaque session cookies. Only the SHA-256 of a token is stored,
// with no IP address (ADR-0011).
type Sessions struct {
	store *Store
	opts  SessionOptions
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	user      User
	lastSeen  time.Time
	expiresAt time.Time
	fetched   time.Time
}

const maxCacheEntries = 50_000

// NewSessions returns a session manager.
func NewSessions(store *Store, opts SessionOptions) *Sessions {
	if opts.TTL <= 0 {
		opts.TTL = 30 * 24 * time.Hour
	}
	if opts.TouchEvery <= 0 {
		opts.TouchEvery = time.Hour
	}
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = 30 * time.Second
	}
	return &Sessions{store: store, opts: opts, now: time.Now, cache: map[string]cacheEntry{}}
}

// CookieName is __Host-auc_session on https, auc_session on plain-http development.
func (s *Sessions) CookieName() string {
	if s.opts.Secure {
		return "__Host-auc_session"
	}
	return "auc_session"
}

// Create starts a session for userID and sets its cookie.
func (s *Sessions) Create(ctx context.Context, w http.ResponseWriter, userID, userAgent string) error {
	token := randomToken()
	expires := s.now().Add(s.opts.TTL)
	if err := s.store.createSession(ctx, hashToken(token), userID, summarizeUA(userAgent), expires); err != nil {
		return err
	}
	s.setCookie(w, token, expires)
	return nil
}

// Lookup resolves the session cookie on r. It returns ErrNotFound when there is none or it
// has expired.
func (s *Sessions) Lookup(r *http.Request) (User, error) {
	c, err := r.Cookie(s.CookieName())
	if err != nil || c.Value == "" || len(c.Value) > 64 {
		return User{}, ErrNotFound
	}
	u, _, err := s.lookupToken(r.Context(), c.Value, nil)
	return u, err
}

// lookupToken checks a token and, if w is non-nil, extends a session that is due.
func (s *Sessions) lookupToken(ctx context.Context, token string, w http.ResponseWriter) (User, bool, error) {
	hash := hashToken(token)
	key := string(hash)
	now := s.now()

	s.mu.Lock()
	e, ok := s.cache[key]
	s.mu.Unlock()
	if !ok || now.Sub(e.fetched) > s.opts.CacheTTL {
		ss, err := s.store.session(ctx, hash)
		if err != nil {
			s.forget(key)
			return User{}, false, err
		}
		e = cacheEntry{user: User{ID: ss.UserID, Role: ss.Role}, lastSeen: ss.LastSeenAt, expiresAt: ss.ExpiresAt, fetched: now}
		s.mu.Lock()
		if len(s.cache) >= maxCacheEntries {
			clear(s.cache)
		}
		s.cache[key] = e
		s.mu.Unlock()
	}
	if !now.Before(e.expiresAt) {
		s.forget(key)
		return User{}, false, ErrNotFound
	}

	touched := false
	if w != nil && now.Sub(e.lastSeen) > s.opts.TouchEvery {
		expires := now.Add(s.opts.TTL)
		if err := s.store.touchSession(ctx, hash, expires); err == nil {
			s.setCookie(w, token, expires)
			e.lastSeen, e.expiresAt = now, expires
			s.mu.Lock()
			s.cache[key] = e
			s.mu.Unlock()
			touched = true
		}
	}
	return e.user, touched, nil
}

// Attach is middleware that adds the session's user to the request context when the
// cookie is valid, and extends sessions that are due. It never rejects a request.
func (s *Sessions) Attach(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(s.CookieName()); err == nil && c.Value != "" && len(c.Value) <= 64 {
			if u, _, err := s.lookupToken(r.Context(), c.Value, w); err == nil {
				r = r.WithContext(WithUser(r.Context(), u))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireUser rejects requests without a session with 401.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFrom(r.Context()); !ok {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "log in first")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Destroy ends the session on r and clears the cookie.
func (s *Sessions) Destroy(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	s.clearCookie(w)
	c, err := r.Cookie(s.CookieName())
	if err != nil || c.Value == "" {
		return nil
	}
	hash := hashToken(c.Value)
	s.forget(string(hash))
	return s.store.deleteSession(ctx, hash)
}

// DestroyAll ends every session of a user ("log out everywhere"). Other instances may keep
// serving cached lookups for up to CacheTTL (accepted in ADR-0011).
func (s *Sessions) DestroyAll(ctx context.Context, w http.ResponseWriter, userID string) error {
	s.clearCookie(w)
	s.mu.Lock()
	for k, e := range s.cache {
		if e.user.ID == userID {
			delete(s.cache, k)
		}
	}
	s.mu.Unlock()
	return s.store.deleteUserSessions(ctx, userID)
}

func (s *Sessions) forget(key string) {
	s.mu.Lock()
	delete(s.cache, key)
	s.mu.Unlock()
}

func (s *Sessions) setCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: s.CookieName(), Value: token, Path: "/",
		Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
		Secure: s.opts.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Sessions) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: s.CookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: s.opts.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// randomToken returns 256 random bits, URL-safe.
func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// summarizeUA keeps only a coarse "browser on OS" description (ADR-0011): enough to tell
// sessions apart in a "where am I logged in" list, not enough to fingerprint.
func summarizeUA(ua string) string {
	browser := "Browser"
	for _, b := range []struct{ needle, name string }{
		{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	} {
		if strings.Contains(ua, b.needle) {
			browser = b.name
			break
		}
	}
	os := "unknown OS"
	for _, o := range []struct{ needle, name string }{
		{"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iPadOS"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, o.needle) {
			os = o.name
			break
		}
	}
	return browser + " on " + os
}

var errBadState = errors.New("auth: bad login state")
