package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/httpx"
)

// Handler serves login, logout, the current user and handle selection.
type Handler struct {
	Logger   *slog.Logger
	Store    *Store
	Sessions *Sessions
	Provider IdentityProvider // nil when Twitch is not configured (development)
	Keyring  *crypto.Keyring  // seals the pre-login cookie
	Secure   bool
	// OnSessionEnd runs after one session ends (logout, or replaced by a new login), e.g.
	// to close that session's sockets with 4401. Other devices are not affected.
	OnSessionEnd func(sessionID string)
	// OnUserLogout runs after all of a user's sessions end (logout everywhere).
	OnUserLogout func(userID string)
	// OnLogin runs after every successful login, once the new session exists and before the
	// redirect, with the provider's subject (e.g. to activate imported moderators, m4-design
	// §2.3). It cannot fail the login: it handles and logs its own errors.
	OnLogin func(ctx context.Context, userID, provider, subject string)
	// Now is the clock of the login state's expiry; nil is time.Now.
	Now func() time.Time
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

const (
	loginStateTTL = 10 * time.Minute
	loginStateAAD = "auc/login-state/v1"
)

// loginStateAAD binds the sealed login state to the provider it was issued for, so a state
// from one provider's flow cannot be replayed into another's callback.
func (h *Handler) loginStateAAD() []byte {
	return []byte(loginStateAAD + ":" + h.Provider.Name())
}

// Login error codes passed to /login?error=.
const (
	loginFailed      = "login_failed"
	loginCancelled   = "login_cancelled"
	loginExpired     = "login_expired"
	loginUnavailable = "login_unavailable"
)

type loginState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	ReturnTo string `json:"r"`
	Exp      int64  `json:"e"`
}

func (h *Handler) loginCookieName() string {
	if h.Secure {
		return "__Host-auc_login"
	}
	return "auc_login"
}

// LoginStart handles GET /api/v1/auth/{provider}/login?returnTo=/path.
func (h *Handler) LoginStart(w http.ResponseWriter, r *http.Request) {
	if h.Provider == nil || r.PathValue("provider") != h.Provider.Name() {
		h.Logger.WarnContext(r.Context(), "login requested but the provider is not configured", "provider", r.PathValue("provider"))
		redirectLoginError(w, r, loginUnavailable)
		return
	}
	st := loginState{
		State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
		ReturnTo: SafeReturnTo(r.URL.Query().Get("returnTo")),
		Exp:      h.now().Add(loginStateTTL).Unix(),
	}
	target, err := h.Provider.AuthCodeURL(r.Context(), st.State, st.Nonce, st.Verifier)
	if err != nil {
		h.Logger.ErrorContext(r.Context(), "start login", "err", err)
		redirectLoginError(w, r, loginUnavailable)
		return
	}
	raw, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: h.Keyring.SealString(string(raw), h.loginStateAAD()),
		Path: "/", MaxAge: int(loginStateTTL.Seconds()),
		Secure: h.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode, // Lax: sent on the top-level redirect back
	})
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusFound)
}

// Callback handles GET /api/v1/auth/{provider}/callback.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h.clearLoginCookie(w)
	if h.Provider == nil || r.PathValue("provider") != h.Provider.Name() {
		redirectLoginError(w, r, loginUnavailable)
		return
	}
	if e := q.Get("error"); e != "" {
		code := loginFailed
		if e == "access_denied" {
			code = loginCancelled
		}
		redirectLoginError(w, r, code)
		return
	}

	st, err := h.readLoginState(r)
	if err != nil {
		redirectLoginError(w, r, loginExpired)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 {
		h.Logger.WarnContext(r.Context(), "login state mismatch")
		redirectLoginError(w, r, loginFailed)
		return
	}
	code := q.Get("code")
	if code == "" {
		h.Logger.WarnContext(r.Context(), "login callback without a code")
		redirectLoginError(w, r, loginFailed)
		return
	}
	id, err := h.Provider.Exchange(r.Context(), code, st.Nonce, st.Verifier)
	if err != nil {
		h.Logger.WarnContext(r.Context(), "login exchange failed", "provider", h.Provider.Name(), "err", err)
		redirectLoginError(w, r, loginFailed)
		return
	}
	userID, created, err := h.Store.UpsertLogin(r.Context(), id)
	if err != nil {
		h.Logger.ErrorContext(r.Context(), "login: upsert user", "err", err)
		redirectLoginError(w, r, loginFailed)
		return
	}
	// A fresh session on every login; any session the browser had is ended (fixation).
	// Revoke writes no cookie, so the response sets the session cookie exactly once.
	prevSession := h.Sessions.SessionID(r)
	revoked := false
	if prevSession != "" {
		if err := h.Sessions.Revoke(r.Context(), r); err != nil {
			// The new cookie replaces the old one in this browser either way; the old row
			// expires on its own.
			h.Logger.WarnContext(r.Context(), "login: end previous session", "err", err)
		} else {
			revoked = true
		}
	}
	endPrevious := func() {
		if prevSession != "" && h.OnSessionEnd != nil {
			h.OnSessionEnd(prevSession)
		}
	}
	if err := h.Sessions.Create(r.Context(), w, userID, r.UserAgent()); err != nil {
		h.Logger.ErrorContext(r.Context(), "login: create session", "err", err)
		if revoked {
			// The previous session is gone: drop its cookie and its sockets. If the revoke
			// failed too, the browser keeps a session that still works (M1 review L3).
			h.Sessions.clearCookie(w)
			endPrevious()
		}
		redirectLoginError(w, r, loginFailed)
		return
	}
	// The browser now holds the new session: the old one's sockets close even if its row
	// could not be revoked (they reconnect with the new cookie).
	endPrevious()
	h.Logger.InfoContext(r.Context(), "login", "user_id", userID, "provider", id.Provider, "new_user", created)
	if h.OnLogin != nil {
		h.OnLogin(r.Context(), userID, id.Provider, id.Subject)
	}
	http.Redirect(w, r, st.ReturnTo, http.StatusSeeOther)
}

func (h *Handler) readLoginState(r *http.Request) (loginState, error) {
	c, err := r.Cookie(h.loginCookieName())
	if err != nil {
		return loginState{}, errBadState
	}
	raw, err := h.Keyring.OpenString(c.Value, h.loginStateAAD())
	if err != nil {
		return loginState{}, errBadState
	}
	var st loginState
	if err := json.Unmarshal([]byte(raw), &st); err != nil || h.now().Unix() > st.Exp {
		return loginState{}, errBadState
	}
	return st, nil
}

func (h *Handler) clearLoginCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: h.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// Logout handles POST /api/v1/auth/logout.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	if err := h.Sessions.Destroy(r.Context(), w, r); err != nil {
		h.Logger.ErrorContext(r.Context(), "logout", "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
		return
	}
	if ok && h.OnSessionEnd != nil {
		h.OnSessionEnd(u.SessionID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// LogoutAll handles POST /api/v1/auth/logout-all.
func (h *Handler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	if !ok {
		writeUnauthorized(w)
		return
	}
	if err := h.Sessions.DestroyAll(r.Context(), w, u.ID); err != nil {
		h.Logger.ErrorContext(r.Context(), "logout all", "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
		return
	}
	if h.OnUserLogout != nil {
		h.OnUserLogout(u.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// Me handles GET /api/v1/me.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	if !ok {
		writeUnauthorized(w)
		return
	}
	me, err := h.me(r, u.ID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, me)
}

func (h *Handler) me(r *http.Request, userID string) (dto.Me, error) {
	a, err := h.Store.Account(r.Context(), userID)
	if err != nil {
		return dto.Me{}, err
	}
	me := dto.Me{User: dto.User{ID: a.UserID, DisplayName: a.DisplayName, Role: a.Role}}
	if a.Handle != "" {
		me.Streamer = &dto.Streamer{Handle: a.Handle}
		return me, nil
	}
	if s := SuggestHandle(a.DisplayName); s != "" {
		if taken, err := h.Store.HandleTaken(r.Context(), s); err == nil && !taken {
			me.SuggestedHandle = s
		}
	}
	return me, nil
}

// HandleAvailability handles GET /api/v1/handles/{handle}.
func (h *Handler) HandleAvailability(w http.ResponseWriter, r *http.Request) {
	handle := NormalizeHandle(r.PathValue("handle"))
	out := dto.HandleAvailability{Handle: handle, Available: true}
	if p := CheckHandle(handle); p != HandleOK {
		out.Available, out.Reason = false, string(p)
		if p == HandleInvalid {
			out.Handle = truncateRunes(handle, maxHandleEcho) // do not echo an unbounded path
		}
	} else {
		taken, err := h.Store.HandleTaken(r.Context(), handle)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		if taken {
			out.Available, out.Reason = false, dto.CodeHandleTaken
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// maxHandleEcho bounds the handle echoed back for an invalid one (valid ones are ≤ 25).
const maxHandleEcho = 32

// ClaimHandle handles POST /api/v1/me/handle.
func (h *Handler) ClaimHandle(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	if !ok {
		writeUnauthorized(w)
		return
	}
	var req dto.ClaimHandleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	handle := NormalizeHandle(req.Handle)
	if p := CheckHandle(handle); p != HandleOK {
		httpx.WriteError(w, http.StatusBadRequest, string(p), "handle cannot be used")
		return
	}
	switch err := h.Store.ClaimHandle(r.Context(), u.ID, handle); {
	case errors.Is(err, ErrHandleTaken):
		httpx.WriteError(w, http.StatusConflict, dto.CodeHandleTaken, "handle is taken")
		return
	case errors.Is(err, ErrHasHandle):
		httpx.WriteError(w, http.StatusConflict, dto.CodeHasHandle, "you already have a handle")
		return
	case err != nil:
		h.writeStoreError(w, r, err)
		return
	}
	me, err := h.me(r, u.ID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, me)
}

// PublicStreamer handles GET /api/public/s/{handle}: cacheable at Cloudflare, no cookies.
// Only the canonical spelling (lower-case, no "@", no spaces) is answered, so case or
// whitespace variants cannot be used to bypass the CDN cache.
func (h *Handler) PublicStreamer(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("handle")
	handle := NormalizeHandle(raw)
	// Reserved handles cannot belong to anyone: answered without a query (M0 L3).
	if raw != handle || CheckHandle(handle) != HandleOK {
		publicCache(w, 30)
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return
	}
	a, err := h.Store.PublicStreamer(r.Context(), handle)
	if errors.Is(err, ErrNotFound) {
		publicCache(w, 30)
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return
	}
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	publicCache(w, 60)
	httpx.WriteJSON(w, http.StatusOK, dto.PublicStreamer{Handle: a.Handle, DisplayName: a.DisplayName})
}

// publicCache sets the browser and Cloudflare cache headers for public JSON (ADR-0005).
func publicCache(w http.ResponseWriter, seconds int) {
	v := "public, max-age=" + strconv.Itoa(seconds)
	w.Header().Set("Cache-Control", v)
	w.Header().Set("Cloudflare-CDN-Cache-Control", v+", stale-while-revalidate=600, stale-if-error=86400")
}

func (h *Handler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "not found")
		return
	}
	h.Logger.ErrorContext(r.Context(), "auth store", "err", err, "request_id", httpx.RequestID(r.Context()))
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
}

func writeUnauthorized(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
}

func redirectLoginError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?error="+url.QueryEscape(code), http.StatusSeeOther)
}

// SafeReturnTo accepts only a same-site relative path ("/x"), never "//host", "/\host" or an
// absolute URL, so the login flow cannot be used as an open redirect. http.Redirect cleans
// the path (path.Clean) before writing Location, so the cleaned form is checked as well.
func SafeReturnTo(s string) string {
	if s == "" || len(s) > 512 || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	// Browsers treat "\" like "/" and drop tabs and newlines, so "/\host" or "/<TAB>/host"
	// would become "//host". Refuse backslashes and every control character.
	if strings.ContainsFunc(s, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f }) {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.Opaque != "" {
		return "/"
	}
	// What http.Redirect will write: the part before "?", cleaned.
	p, _, _ := strings.Cut(s, "?")
	for _, c := range []string{path.Clean(u.Path), path.Clean(p)} {
		if !strings.HasPrefix(c, "/") || strings.HasPrefix(c, "//") {
			return "/"
		}
	}
	return s
}
