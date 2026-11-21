package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// User is the authenticated user attached to a request.
type User struct {
	ID   string
	Role string
	// SessionID identifies the session the request came in on (hex SHA-256 of the
	// token). It is never the token itself. Sockets are bound to it so a single-device
	// logout closes only that device's sockets.
	SessionID string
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
	Logger     *slog.Logger  // logs session-store failures; default slog.Default()
}

// Sessions issues and checks opaque session cookies. Only the SHA-256 of a token is stored,
// with no IP address (ADR-0011).
type Sessions struct {
	store *Store
	opts  SessionOptions
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
	// revocations counts sessions ended on this instance. A lookup that started before a
	// revocation does not write its (possibly stale) database result back into the cache.
	revocations uint64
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
	if opts.Logger == nil {
		opts.Logger = slog.Default()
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
// has expired, and another error when the session store cannot answer.
func (s *Sessions) Lookup(r *http.Request) (User, error) {
	token, ok := s.token(r)
	if !ok {
		return User{}, ErrNotFound
	}
	u, _, err := s.lookupToken(r.Context(), token, nil)
	return u, err
}

// lookupToken checks a token and, if w is non-nil, extends a session that is due.
//
// ErrNotFound means there is no such live session. Any other error means the store could
// not answer; a still-valid cached entry is then served instead of failing the request.
func (s *Sessions) lookupToken(ctx context.Context, token string, w http.ResponseWriter) (User, bool, error) {
	hash := hashToken(token)
	key := string(hash)
	now := s.now()

	s.mu.Lock()
	e, cached := s.cache[key]
	gen := s.revocations
	s.mu.Unlock()
	if !cached || now.Sub(e.fetched) > s.opts.CacheTTL {
		ss, err := s.store.session(ctx, hash)
		switch {
		case errors.Is(err, ErrNotFound):
			s.forget(key)
			return User{}, false, ErrNotFound
		case err != nil:
			if cached && now.Before(e.expiresAt) {
				// A transient store failure must not log out a user we already know.
				return e.user, false, nil
			}
			return User{}, false, err
		}
		e = cacheEntry{user: User{ID: ss.UserID, Role: ss.Role, SessionID: hex.EncodeToString(hash)}, lastSeen: ss.LastSeenAt, expiresAt: ss.ExpiresAt, fetched: now}
		s.put(key, e, gen)
	}
	if !now.Before(e.expiresAt) {
		s.forget(key)
		return User{}, false, ErrNotFound
	}

	touched := false
	if w != nil && now.Sub(e.lastSeen) > s.opts.TouchEvery {
		expires := now.Add(s.opts.TTL)
		switch err := s.store.touchSession(ctx, hash, expires); {
		case err == nil:
			s.setCookie(w, token, expires)
			e.lastSeen, e.expiresAt = now, expires
			s.put(key, e, gen)
			touched = true
		case errors.Is(err, ErrNotFound):
			// Deleted or expired since it was cached (e.g. logged out on another instance).
			s.forget(key)
			return User{}, false, ErrNotFound
		default:
			// Not extended this time; the session is still valid, so serve the request.
			s.opts.Logger.WarnContext(ctx, "session: extend", "err", err)
		}
	}
	return e.user, touched, nil
}

// put caches e unless a session was revoked since the lookup that produced it started
// (gen), so a lookup racing a logout cannot resurrect the session in the cache.
func (s *Sessions) put(key string, e cacheEntry, gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revocations != gen {
		return
	}
	if len(s.cache) >= maxCacheEntries {
		clear(s.cache)
	}
	s.cache[key] = e
}

// Attach is middleware that adds the session's user to the request context when the
// cookie is valid, and extends sessions that are due. A missing, unknown or expired
// session leaves the request anonymous; when the session store cannot answer, the request
// is refused with 503 rather than silently treated as logged out.
func (s *Sessions) Attach(next http.Handler) http.Handler { return s.attach(next, true) }

// AttachNoTouch is Attach without the sliding extension. The auth lifecycle endpoints
// (callback, logout, logout-all) use it, so they never refresh a session they are about to
// replace or end, and their responses carry at most one session Set-Cookie.
func (s *Sessions) AttachNoTouch(next http.Handler) http.Handler { return s.attach(next, false) }

func (s *Sessions) attach(next http.Handler, touch bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token, ok := s.token(r); ok {
			var tw http.ResponseWriter
			if touch {
				tw = w
			}
			u, _, err := s.lookupToken(r.Context(), token, tw)
			switch {
			case err == nil:
				r = r.WithContext(WithUser(r.Context(), u))
			case errors.Is(err, ErrNotFound):
				// anonymous
			default:
				s.opts.Logger.ErrorContext(r.Context(), "session lookup", "err", err, "request_id", httpx.RequestID(r.Context()))
				w.Header().Set("Retry-After", "5")
				httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireUser rejects requests without a session with 401.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFrom(r.Context()); !ok {
			httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Destroy ends the session on r and then clears the cookie. When the database delete
// fails the cookie is kept, so the client can retry the logout.
func (s *Sessions) Destroy(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	if err := s.Revoke(ctx, r); err != nil {
		return err
	}
	s.clearCookie(w)
	return nil
}

// Revoke ends the session on r without touching the response. Callback uses it so the
// response carries only the new session's cookie.
func (s *Sessions) Revoke(ctx context.Context, r *http.Request) error {
	token, ok := s.token(r)
	if !ok {
		return nil
	}
	hash := hashToken(token)
	if err := s.store.deleteSession(ctx, hash); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.cache, string(hash))
	s.revocations++
	s.mu.Unlock()
	return nil
}

// DestroyAll ends every session of a user ("log out everywhere") and then clears the
// cookie. Other instances may keep serving cached lookups for up to CacheTTL (accepted in
// ADR-0011).
func (s *Sessions) DestroyAll(ctx context.Context, w http.ResponseWriter, userID string) error {
	if err := s.store.deleteUserSessions(ctx, userID); err != nil {
		return err
	}
	s.mu.Lock()
	for k, e := range s.cache {
		if e.user.ID == userID {
			delete(s.cache, k)
		}
	}
	s.revocations++
	s.mu.Unlock()
	s.clearCookie(w)
	return nil
}

// token returns the session token from r's cookie, if it has a plausible one.
func (s *Sessions) token(r *http.Request) (string, bool) {
	c, err := r.Cookie(s.CookieName())
	if err != nil || c.Value == "" || len(c.Value) > 64 {
		return "", false
	}
	return c.Value, true
}

func (s *Sessions) forget(key string) {
	s.mu.Lock()
	delete(s.cache, key)
	s.mu.Unlock()
}

func (s *Sessions) setCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: s.CookieName(), Value: token, Path: "/",
		Expires: expires, MaxAge: int(expires.Sub(s.now()).Seconds()),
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

// SessionID returns the session id (see User.SessionID) of the cookie on r, or "" when
// there is none. It does not check that the session exists.
func (s *Sessions) SessionID(r *http.Request) string {
	token, ok := s.token(r)
	if !ok {
		return ""
	}
	return hex.EncodeToString(hashToken(token))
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
