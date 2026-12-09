package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Admin sessions (docs/architecture/m5-design.md §7.2, ADR-0011 revised M5): rows of
// sessions with kind = 'admin', their own cookie on the admin host, 8 hours absolute (never
// extended), and the 10-minute re-login window for destructive actions. App sessions never
// authenticate on the admin host and admin sessions never on the app host (the kind is part
// of every lookup).
const (
	AdminSessionTTL = 8 * time.Hour
	ReauthWindow    = 10 * time.Minute
)

// AdminSession is the admin session a request came in on.
type AdminSession struct {
	User      User
	CreatedAt time.Time
}

// Age is how long ago the admin logged in.
func (s AdminSession) Age(now time.Time) time.Duration { return now.Sub(s.CreatedAt) }

// Fresh reports whether the login is recent enough for a destructive action.
func (s AdminSession) Fresh(now time.Time) bool { return s.Age(now) <= ReauthWindow }

type adminCtxKey struct{}

// AdminSessionFrom returns the admin session attached by AdminSessions.Attach.
func AdminSessionFrom(ctx context.Context) (AdminSession, bool) {
	s, ok := ctx.Value(adminCtxKey{}).(AdminSession)
	return s, ok
}

// WithAdminSession attaches an admin session (and its user) to ctx; for tests.
func WithAdminSession(ctx context.Context, s AdminSession) context.Context {
	return WithUser(context.WithValue(ctx, adminCtxKey{}, s), s.User)
}

// RequireFreshAdmin answers 401 reauth_required unless the request's admin session is at
// most ReauthWindow old; it reports whether the handler may go on.
func RequireFreshAdmin(w http.ResponseWriter, r *http.Request, now time.Time) bool {
	s, ok := AdminSessionFrom(r.Context())
	if !ok {
		writeUnauthorized(w)
		return false
	}
	if !s.Fresh(now) {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeReauthRequired, "log in again to do this")
		return false
	}
	return true
}

// AdminSessions issues and checks admin session cookies. Lookups are not cached: the admin
// area is low-traffic, and a revoked role, a block or a logout must apply at once.
type AdminSessions struct {
	store  *Store
	secure bool
	now    func() time.Time
	logger *slog.Logger
}

// NewAdminSessions returns the admin session manager. now nil is time.Now.
func NewAdminSessions(store *Store, secure bool, now func() time.Time, logger *slog.Logger) *AdminSessions {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AdminSessions{store: store, secure: secure, now: now, logger: logger}
}

// CookieName is __Host-auc_admin on https, auc_admin on plain-http development.
func (s *AdminSessions) CookieName() string {
	if s.secure {
		return "__Host-auc_admin"
	}
	return "auc_admin"
}

// Now is the clock the sessions use.
func (s *AdminSessions) Now() time.Time { return s.now() }

func (s *AdminSessions) token(r *http.Request) (string, bool) {
	c, err := r.Cookie(s.CookieName())
	if err != nil || c.Value == "" || len(c.Value) > 64 {
		return "", false
	}
	return c.Value, true
}

// Create starts an admin session for userID and sets its cookie.
func (s *AdminSessions) Create(ctx context.Context, w http.ResponseWriter, userID, userAgent string) error {
	token := randomToken()
	now := s.now()
	expires := now.Add(AdminSessionTTL)
	if _, err := s.store.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, created_at, last_seen_at, expires_at, ua_summary, kind)
		VALUES ($1, $2, $3, $3, $4, $5, 'admin')`, hashToken(token), userID, now, expires, summarizeUA(userAgent)); err != nil {
		return fmt.Errorf("auth: create admin session: %w", err)
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.CookieName(), Value: token, Path: "/",
		Expires: expires, MaxAge: int(AdminSessionTTL.Seconds()),
		// Strict: the admin host is never reached by a cross-site link that should carry it.
		Secure: s.secure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	return nil
}

// lookup resolves a token to a live admin session of a user who is still an admin and not
// blocked.
func (s *AdminSessions) lookup(ctx context.Context, token string) (AdminSession, error) {
	hash := hashToken(token)
	var as AdminSession
	err := s.store.pool.QueryRow(ctx, `
		SELECT s.user_id::text, u.role, s.created_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.kind = 'admin' AND s.expires_at > $2
		  AND u.role = 'admin' AND u.blocked_at IS NULL`, hash, s.now()).
		Scan(&as.User.ID, &as.User.Role, &as.CreatedAt)
	if db.IsNoRows(err) {
		return AdminSession{}, ErrNotFound
	}
	if err != nil {
		return AdminSession{}, fmt.Errorf("auth: load admin session: %w", err)
	}
	as.User.SessionID = fmt.Sprintf("%x", hash)
	return as, nil
}

// Attach adds the admin session's user to the request when the admin cookie is valid. An
// unknown session leaves the request anonymous (the router's admin check answers 401); a
// store failure is 503.
func (s *AdminSessions) Attach(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token, ok := s.token(r); ok {
			as, err := s.lookup(r.Context(), token)
			switch {
			case err == nil:
				r = r.WithContext(WithAdminSession(r.Context(), as))
			case errors.Is(err, ErrNotFound):
			default:
				s.logger.ErrorContext(r.Context(), "admin session lookup", "err", err, "request_id", httpx.RequestID(r.Context()))
				w.Header().Set("Retry-After", "5")
				httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Destroy ends the admin session on r (if any) and clears its cookie.
func (s *AdminSessions) Destroy(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	if token, ok := s.token(r); ok {
		if _, err := s.store.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1 AND kind = 'admin'`, hashToken(token)); err != nil {
			return fmt.Errorf("auth: delete admin session: %w", err)
		}
	}
	s.clearCookie(w)
	return nil
}

func (s *AdminSessions) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: s.CookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: s.secure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// AdminLogin serves the admin host's login (GET /admin/api/auth/login and callback) and
// logout. The provider is the same Twitch app with the admin host's redirect URL. The
// callback finds the user by an existing login (never creates one) and requires the admin
// role and no block; anything else lands on /?error=not_admin.
type AdminLogin struct {
	Logger   *slog.Logger
	Store    *Store
	Sessions *AdminSessions
	Provider IdentityProvider // nil: login unavailable
	Keyring  *crypto.Keyring
	Secure   bool
}

// Admin login error codes passed to the admin SPA as /?error=.
const (
	AdminLoginNotAdmin = "not_admin"
)

const adminLoginStateAAD = "auc/admin-login-state/v1"

func (h *AdminLogin) cookieName() string {
	if h.Secure {
		return "__Host-auc_admin_login"
	}
	return "auc_admin_login"
}

func (h *AdminLogin) aad() []byte { return []byte(adminLoginStateAAD + ":" + h.Provider.Name()) }

func adminLoginError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?error="+url.QueryEscape(code), http.StatusSeeOther)
}

// Login is GET /admin/api/auth/login?returnTo=/path.
func (h *AdminLogin) Login(w http.ResponseWriter, r *http.Request) {
	if h.Provider == nil {
		adminLoginError(w, r, loginUnavailable)
		return
	}
	st := loginState{
		State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
		ReturnTo: SafeReturnTo(r.URL.Query().Get("returnTo")),
		Exp:      h.Sessions.now().Add(loginStateTTL).Unix(),
	}
	target, err := h.Provider.AuthCodeURL(r.Context(), st.State, st.Nonce, st.Verifier)
	if err != nil {
		h.Logger.ErrorContext(r.Context(), "admin login start", "err", err)
		adminLoginError(w, r, loginUnavailable)
		return
	}
	raw, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{
		Name: h.cookieName(), Value: h.Keyring.SealString(string(raw), h.aad()),
		Path: "/", MaxAge: int(loginStateTTL.Seconds()),
		Secure: h.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode, // sent on the redirect back
	})
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusFound)
}

// Callback is GET /admin/api/auth/callback.
func (h *AdminLogin) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	http.SetCookie(w, &http.Cookie{Name: h.cookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: h.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	if h.Provider == nil {
		adminLoginError(w, r, loginUnavailable)
		return
	}
	if e := q.Get("error"); e != "" {
		code := loginFailed
		if e == "access_denied" {
			code = loginCancelled
		}
		adminLoginError(w, r, code)
		return
	}
	c, err := r.Cookie(h.cookieName())
	var st loginState
	if err == nil {
		var raw string
		raw, err = h.Keyring.OpenString(c.Value, h.aad())
		if err == nil {
			err = json.Unmarshal([]byte(raw), &st)
		}
	}
	if err != nil || h.Sessions.now().Unix() > st.Exp {
		adminLoginError(w, r, loginExpired)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 || q.Get("code") == "" {
		h.Logger.WarnContext(r.Context(), "admin login: state mismatch or no code")
		adminLoginError(w, r, loginFailed)
		return
	}
	id, err := h.Provider.Exchange(r.Context(), q.Get("code"), st.Nonce, st.Verifier)
	if err != nil {
		h.Logger.WarnContext(r.Context(), "admin login exchange failed", "err", err)
		adminLoginError(w, r, loginFailed)
		return
	}
	var userID, role string
	var blocked *time.Time
	err = h.Store.pool.QueryRow(r.Context(), `
		SELECT u.id::text, u.role, u.blocked_at FROM user_logins l JOIN users u ON u.id = l.user_id
		WHERE l.provider = $1 AND l.provider_user_id = $2`, id.Provider, id.Subject).Scan(&userID, &role, &blocked)
	switch {
	case db.IsNoRows(err):
		h.Logger.WarnContext(r.Context(), "admin login refused: unknown account", "provider", id.Provider)
		adminLoginError(w, r, AdminLoginNotAdmin)
		return
	case err != nil:
		h.Logger.ErrorContext(r.Context(), "admin login: find user", "err", err)
		adminLoginError(w, r, loginFailed)
		return
	case role != "admin" || blocked != nil:
		h.Logger.WarnContext(r.Context(), "admin login refused", "user_id", userID, "role", role, "blocked", blocked != nil)
		adminLoginError(w, r, AdminLoginNotAdmin)
		return
	}
	// A fresh admin session on every login; the browser's previous one ends (fixation).
	if err := h.Sessions.Destroy(r.Context(), w, r); err != nil {
		h.Logger.WarnContext(r.Context(), "admin login: end previous session", "err", err)
	}
	if err := h.Sessions.Create(r.Context(), w, userID, r.UserAgent()); err != nil {
		h.Logger.ErrorContext(r.Context(), "admin login: create session", "err", err)
		adminLoginError(w, r, loginFailed)
		return
	}
	h.Logger.InfoContext(r.Context(), "admin login", "user_id", userID)
	http.Redirect(w, r, st.ReturnTo, http.StatusSeeOther)
}

// Logout is POST /admin/api/auth/logout (204).
func (h *AdminLogin) Logout(w http.ResponseWriter, r *http.Request) {
	if err := h.Sessions.Destroy(r.Context(), w, r); err != nil {
		h.Logger.ErrorContext(r.Context(), "admin logout", "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Blocked reports whether an admin blocked the user (m5-design §7.5).
func (s *Store) Blocked(ctx context.Context, userID string) (bool, error) {
	var blocked bool
	err := s.pool.QueryRow(ctx, `SELECT blocked_at IS NOT NULL FROM users WHERE id = $1`, userID).Scan(&blocked)
	if db.IsNoRows(err) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("auth: check block: %w", err)
	}
	return blocked, nil
}

// ForgetUser drops the cached lookups of a user's sessions on this instance, after their
// rows were deleted (blocking, m5-design §7.5). Other instances follow within CacheTTL; the
// session query also refuses blocked users.
func (s *Sessions) ForgetUser(userID string) {
	s.mu.Lock()
	for k, e := range s.cache {
		if e.user.ID == userID {
			delete(s.cache, k)
		}
	}
	s.revocations++
	s.mu.Unlock()
}

// SetAdmin gives (admin = true) or takes away the admin role of a user found by user id or
// @handle, and writes an admin_audit row (admin_id NULL: the server CLI) in the same
// transaction. Taking the role away also ends the user's admin sessions. Only the server CLI
// calls this; no API can (ADR-0011).
func (s *Store) SetAdmin(ctx context.Context, who string, admin bool) (string, error) {
	userID, err := s.resolveUser(ctx, who)
	if err != nil {
		return "", err
	}
	role, action := "user", audit.AdminRevoke
	if admin {
		role, action = "admin", audit.AdminGrant
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var before string
		if err := tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $2 WHERE id = $1`, userID, role); err != nil {
			return err
		}
		if !admin {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND kind = 'admin'`, userID); err != nil {
				return err
			}
		}
		return audit.Write(ctx, tx, audit.Entry{Action: action, TargetKind: audit.TargetUser, TargetID: userID,
			Summary: map[string]string{"before": before, "after": role, "actor": "cli"}})
	})
	if db.IsNoRows(err) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("auth: set admin: %w", err)
	}
	return userID, nil
}
