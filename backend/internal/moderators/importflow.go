package moderators

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"auc/backend/internal/auth"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch"
)

// Import error codes, sent as ?import_error= (never Twitch's text; m4-design §2.3 step 6).
const (
	ImportCancelled         = "cancelled"          // the streamer declined on Twitch
	ImportExpired           = "expired"            // the import cookie is missing, another user's or older than 10 min
	ImportFailed            = "failed"             // state mismatch, bad code, our database, anything unexpected
	ImportTwitchUnavailable = "twitch_unavailable" // Twitch failed (or is not configured); try again
	ImportWrongAccount      = "wrong_account"      // consent from a Twitch account that is not one of the streamer's logins
	ImportMissingScopes     = "missing_scopes"     // moderation:read was not granted
	ImportRateLimited       = "rate_limited"       // more than 5 starts a minute
	ImportHandleRequired    = "handle_required"    // pick a handle first (no streamer yet)
)

const (
	importStateTTL        = 10 * time.Minute
	importAAD             = "auc/modimport-state/v1:"
	importCallbackPath    = "/api/v1/moderators/twitch/callback"
	defaultImportReturnTo = "/settings#moderators"
	// importModeratorsBudget bounds paging through Get Moderators (§2.3 step 3).
	importModeratorsBudget = 10 * time.Second
	importRevokeBudget     = 10 * time.Second
	importNotifyBudget     = 5 * time.Second
	importConnBudget       = 5 * time.Second // HasChannelConnection before the revoke
)

// importCallbackBudget is the callback's write deadline: the exchange and validate (up to
// 10 s each, the Twitch client's request timeout), Get Moderators, the connection lookup,
// the revoke, the store and the notifications, with some margin.
var importCallbackBudget = 2*10*time.Second + importModeratorsBudget + importConnBudget + importRevokeBudget + 5*time.Second + importNotifyBudget + 5*time.Second

type importState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	ReturnTo string `json:"r"`
	Exp      int64  `json:"e"`
}

func (h *Handler) importCookieName() string {
	if h.o.SecureCookies {
		return "__Host-auc_modimport"
	}
	return "auc_modimport"
}

func (h *Handler) importRedirectURI() string {
	base := ""
	if h.o.PublicBaseURL != nil {
		base = strings.TrimRight(h.o.PublicBaseURL.String(), "/")
	}
	return base + importCallbackPath
}

func randomState() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ImportStart handles GET /api/v1/moderators/twitch/import?returnTo= (m4-design §2.3 step 1):
// a one-shot consent for moderation:read with the M3 connect mechanics (sealed state cookie,
// PKCE, force_verify). A top-level navigation: refusals redirect back with ?import_error=.
func (h *Handler) ImportStart(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	returnTo := r.URL.Query().Get("returnTo")
	if returnTo == "" {
		returnTo = defaultImportReturnTo
	}
	returnTo = auth.SafeReturnTo(returnTo)
	if ok, _ := h.o.ImportLimit.Allow(u.ID, h.o.Now()); !ok {
		h.importRefused(w, r, returnTo, ImportRateLimited, ImportRateLimited) // a navigation: no JSON 429
		return
	}
	if code, result := h.requireStreamer(r.Context(), u.ID); code != "" {
		h.importRefused(w, r, returnTo, code, result)
		return
	}
	if h.o.Twitch == nil || h.o.Keyring == nil {
		h.importRefused(w, r, returnTo, ImportTwitchUnavailable, ImportTwitchUnavailable)
		return
	}
	st := importState{State: randomState(), Verifier: oauth2.GenerateVerifier(), ReturnTo: returnTo,
		Exp: h.o.Now().Add(importStateTTL).Unix()}
	raw, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{
		Name: h.importCookieName(), Value: h.o.Keyring.SealString(string(raw), []byte(importAAD+u.ID)),
		Path: "/", MaxAge: int(importStateTTL.Seconds()),
		Secure: h.o.SecureCookies, HttpOnly: true, SameSite: http.SameSiteLaxMode, // Lax: sent on the redirect back
	})
	q := url.Values{
		"response_type": {"code"}, "client_id": {h.o.Twitch.ClientID()}, "redirect_uri": {h.importRedirectURI()},
		"scope": {twitch.ScopeModerationRead}, "state": {st.State}, "force_verify": {"true"},
	}
	if h.o.PKCE {
		q.Set("code_challenge", oauth2.S256ChallengeFromVerifier(st.Verifier))
		q.Set("code_challenge_method", "S256")
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, h.o.Twitch.Issuer()+"/authorize?"+q.Encode(), http.StatusFound)
}

// requireStreamer returns "" for a streamer, else the import error code and metric result.
func (h *Handler) requireStreamer(ctx context.Context, userID string) (code, result string) {
	err := h.o.Store.RequireStreamer(ctx, userID)
	switch {
	case err == nil:
		return "", ""
	case errors.Is(err, ErrNotStreamer):
		return ImportHandleRequired, resultNotStreamer
	default:
		h.o.Logger.ErrorContext(ctx, "moderator import: streamer", "user_id", userID, "err", err)
		return ImportFailed, ImportFailed
	}
}

// importRefused counts result and redirects back with ?import_error=code.
func (h *Handler) importRefused(w http.ResponseWriter, r *http.Request, returnTo, code, result string) {
	h.o.Metrics.imported(result)
	redirectImport(w, r, returnTo, "import_error="+url.QueryEscape(code))
}

// redirectImport sends the browser back to returnTo with params added to its query, keeping
// a #fragment after the query.
func redirectImport(w http.ResponseWriter, r *http.Request, returnTo, params string) {
	path, frag, hasFrag := strings.Cut(returnTo, "#")
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	path += sep + params
	if hasFrag {
		path += "#" + frag
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// ImportCallback handles GET /api/v1/moderators/twitch/callback (m4-design §2.3 steps 2–6).
// The state and session are checked first; the token is revoked on every path after the
// exchange. Codes, tokens and the query string are never logged.
func (h *Handler) ImportCallback(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	// The exchange, the validation, the paging, the revoke and the store can run past the
	// server's write timeout, and the redirect must still reach the browser.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(importCallbackBudget))
	st, stErr := h.readImportState(r, u.ID)
	returnTo := defaultImportReturnTo
	if stErr == nil {
		returnTo = st.ReturnTo
	}
	q := r.URL.Query()
	// The state is checked first, also for ?error=: a link from elsewhere must neither show
	// "cancelled" nor end an import in progress (its cookie is kept).
	if stErr != nil {
		h.importRefused(w, r, returnTo, ImportExpired, ImportExpired)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 {
		h.o.Logger.WarnContext(r.Context(), "moderator import: state mismatch", "user_id", u.ID)
		h.importRefused(w, r, returnTo, ImportFailed, ImportFailed)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: h.importCookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: h.o.SecureCookies, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	if e := q.Get("error"); e != "" || q.Get("code") == "" {
		code := ImportFailed
		if e == "access_denied" {
			code = ImportCancelled
		}
		h.importRefused(w, r, returnTo, code, code)
		return
	}
	if code, result := h.requireStreamer(r.Context(), u.ID); code != "" {
		h.importRefused(w, r, returnTo, code, result)
		return
	}
	if h.o.Twitch == nil {
		h.importRefused(w, r, returnTo, ImportTwitchUnavailable, ImportTwitchUnavailable)
		return
	}
	res, truncated, code, result := h.completeImport(r.Context(), u.ID, q.Get("code"), st.Verifier)
	if code != "" {
		h.importRefused(w, r, returnTo, code, result)
		return
	}
	h.o.Metrics.imported(resultOK)
	h.o.Logger.InfoContext(r.Context(), "moderators imported from twitch", "user_id", u.ID,
		"active", res.Active, "pending", res.Pending, "limited", res.Limited, "skipped", res.Skipped,
		"truncated", truncated, "gone", len(res.NotModerators))
	params := "imported=" + strconv.Itoa(res.Active) + "&pending=" + strconv.Itoa(res.Pending) + "&skipped=" + strconv.Itoa(res.Skipped)
	if res.Limited > 0 { // people who use auc whom the moderator limit blocked
		params += "&limited=" + strconv.Itoa(res.Limited)
	}
	if truncated {
		params += "&truncated=1"
	}
	// A truncated list misses everyone past MaxImport, so earlier Twitch-sourced grants of
	// people there would wrongly count as no longer moderators: no gone then.
	if n := len(res.NotModerators); n > 0 && !truncated {
		params += "&gone=" + strconv.Itoa(n)
	}
	redirectImport(w, r, returnTo, params)
}

func (h *Handler) readImportState(r *http.Request, userID string) (importState, error) {
	if h.o.Keyring == nil {
		return importState{}, errors.New("no keyring")
	}
	c, err := r.Cookie(h.importCookieName())
	if err != nil {
		return importState{}, err
	}
	raw, err := h.o.Keyring.OpenString(c.Value, []byte(importAAD+userID))
	if err != nil {
		return importState{}, err
	}
	var st importState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return importState{}, err
	}
	if h.o.Now().Unix() > st.Exp {
		return importState{}, errors.New("expired")
	}
	return st, nil
}

// completeImport reads the channel's moderators from Twitch (the grant is revoked before
// anything is stored), stores the import, then tells the engine and the newly active
// moderators. On failure it returns the import error code and the metric result.
func (h *Handler) completeImport(ctx context.Context, userID, code, verifier string) (res ImportResult, truncated bool, errCode, result string) {
	fail := func(code string) (ImportResult, bool, string, string) { return ImportResult{}, false, code, code }
	mods, truncated, refusal := h.twitchModerators(ctx, userID, code, verifier)
	if refusal != "" {
		return fail(refusal)
	}
	in := make([]TwitchModerator, 0, len(mods))
	for _, m := range mods {
		in = append(in, TwitchModerator{UserID: m.UserID, Login: m.Login, Name: m.Name})
	}
	res, err := h.o.Store.Import(ctx, userID, in, h.o.MaxModerators)
	switch {
	case errors.Is(err, ErrNotStreamer):
		return ImportResult{}, false, ImportHandleRequired, resultNotStreamer
	case err != nil:
		h.o.Logger.ErrorContext(ctx, "moderator import: store", "user_id", userID, "err", err)
		return fail(ImportFailed)
	}
	h.notifyImported(ctx, userID, res)
	return res, truncated, "", ""
}

// twitchModerators exchanges the code and fetches the moderators; refusal is "" on success.
// Once the exchange succeeded the grant is revoked on every path, a panic included, before
// this returns: nothing is kept about it (PD-10) — unless the streamer's channel-points
// connection holds a grant for that channel (see revokeUnlessConnected).
func (h *Handler) twitchModerators(ctx context.Context, userID, code, verifier string) (mods []twitch.Moderator, truncated bool, refusal string) {
	if !h.o.PKCE {
		verifier = ""
	}
	tok, err := h.o.Twitch.ExchangeCode(ctx, code, h.importRedirectURI(), verifier)
	if err != nil {
		if errors.Is(err, twitch.ErrNeedsReauth) {
			h.o.Logger.WarnContext(ctx, "moderator import: code refused", "user_id", userID)
			return nil, false, ImportFailed
		}
		h.o.Logger.WarnContext(ctx, "moderator import: exchange", "user_id", userID, "err", err)
		return nil, false, ImportTwitchUnavailable
	}
	channel := "" // the validated Twitch user; "" while unknown
	defer func() { h.revokeUnlessConnected(ctx, userID, channel, tok) }()
	mods, truncated, channel, refusal = h.fetchModerators(ctx, userID, tok)
	if refusal != "" {
		h.o.Logger.InfoContext(ctx, "moderator import refused", "user_id", userID, "code", refusal)
	}
	return mods, truncated, refusal
}

// fetchModerators validates the token (one of the streamer's Twitch logins, moderation:read)
// and pages through Get Moderators, at most MaxImport of them; code is "" on success.
// channel is the Twitch user the token belongs to, "" if validation failed.
func (h *Handler) fetchModerators(ctx context.Context, userID string, tok twitch.Token) (mods []twitch.Moderator, truncated bool, channel, code string) {
	v, err := h.o.Twitch.Validate(ctx, tok.AccessToken)
	if err != nil {
		h.o.Logger.WarnContext(ctx, "moderator import: validate", "user_id", userID, "err", err)
		return nil, false, "", ImportTwitchUnavailable
	}
	isLogin, err := h.o.Store.HasTwitchLogin(ctx, userID, v.UserID)
	switch {
	case err != nil:
		h.o.Logger.ErrorContext(ctx, "moderator import: login", "user_id", userID, "err", err)
		return nil, false, v.UserID, ImportFailed
	case !isLogin:
		return nil, false, v.UserID, ImportWrongAccount
	case !slices.Contains(v.Scopes, twitch.ScopeModerationRead):
		return nil, false, v.UserID, ImportMissingScopes
	}
	mctx, cancel := context.WithTimeout(ctx, importModeratorsBudget)
	defer cancel()
	mods, truncated, err = h.o.Twitch.WithToken(tok.AccessToken, v.UserID).GetModerators(mctx, MaxImport)
	if err != nil {
		h.o.Logger.WarnContext(ctx, "moderator import: get moderators", "user_id", userID, "err", err)
		return nil, false, v.UserID, ImportTwitchUnavailable
	}
	return mods, truncated, v.UserID, ""
}

// revokeUnlessConnected revokes the grant at Twitch unless the streamer has a channel-points
// connection with tokens for channel ("" = unknown: any connection), as M3's connect does
// (m3-design §5.2 step 3): whether Twitch's revoke reaches the connection's grant of the same
// client is undocumented, so a working connection is never risked. A failed lookup counts as
// connected. The grant kept then expires unused.
func (h *Handler) revokeUnlessConnected(ctx context.Context, userID, channel string, tok twitch.Token) {
	if h.o.HasChannelConnection != nil {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importConnBudget)
		connected, err := h.o.HasChannelConnection(lctx, userID, channel)
		cancel()
		if err != nil {
			h.o.Logger.ErrorContext(ctx, "moderator import: channel connection", "user_id", userID, "err", err)
			connected = true
		}
		if connected {
			h.o.Logger.InfoContext(ctx, "moderator import: revoke skipped, the channel is connected", "user_id", userID)
			return
		}
	}
	h.revoke(ctx, tok)
}

// revoke revokes the grant at Twitch, best effort: a failure is logged, not shown.
func (h *Handler) revoke(ctx context.Context, tok twitch.Token) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importRevokeBudget)
	defer cancel()
	for _, t := range []string{tok.RefreshToken, tok.AccessToken} {
		if t == "" {
			continue
		}
		if err := h.o.Twitch.Revoke(rctx, t); err != nil {
			h.o.Logger.WarnContext(ctx, "moderator import: revoke", "err", err)
		}
	}
}

// notifyImported tells the engine the streamer's grants changed, sends the streamer's
// connections a moderators message (§7.3) and each newly active moderator an access message
// with the stored grant (m4-design §6.2). A grant removed
// meanwhile gets none (Remove sent role none); a failed lookup is logged.
func (h *Handler) notifyImported(ctx context.Context, streamerID string, res ImportResult) {
	if res.Active == 0 && res.Pending == 0 && res.Limited == 0 {
		if res.Renewed > 0 {
			listChanged(h.o.PublishUser, streamerID)
		}
		return
	}
	h.o.Notifier.GrantsChanged(streamerID)
	listChanged(h.o.PublishUser, streamerID)
	if len(res.Activated) == 0 {
		return
	}
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importNotifyBudget)
	defer cancel()
	for _, userID := range res.Activated {
		m, err := h.o.Store.GrantOf(nctx, streamerID, userID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			h.o.Logger.ErrorContext(ctx, "moderator import: access message", "user_id", userID, "err", err)
			continue
		}
		h.o.PublishUser(userID, realtime.ServerMessage{
			Type: realtime.MsgAccess, StreamerID: streamerID, Role: realtime.AccessRoleModerator,
			Permissions: m.Permissions.Names(), Preset: string(m.Preset),
		})
	}
}
