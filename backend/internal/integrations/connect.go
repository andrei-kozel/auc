package integrations

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"auc/backend/internal/auth"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/twitch"
)

// Connect error codes, sent as ?twitch_error= (never Twitch's text).
const (
	ConnectCancelled      = "cancelled"       // the streamer declined on Twitch
	ConnectExpired        = "expired"         // the connect cookie is missing or older than 10 min
	ConnectFailed         = "failed"          // state mismatch, bad code, anything unexpected
	ConnectUnavailable    = "unavailable"     // Twitch or our database failed; try again
	ConnectWrongAccount   = "wrong_account"   // authorised a channel other than the login account
	ConnectMissingScopes  = "missing_scopes"  // a scope was not granted
	ConnectNotAffiliate   = "not_affiliate"   // channel points need Affiliate or Partner
	ConnectHandleRequired = "handle_required" // pick a handle first (no streamer yet)
	ConnectNotConfigured  = "not_configured"  // Twitch credentials are not set on the server
	ConnectRateLimited    = "rate_limited"    // more than 5 connects a minute
)

const (
	connectStateTTL = 10 * time.Minute
	connectAAD      = "auc/connect-state/v1:twitch:"
	callbackPath    = "/api/v1/integrations/twitch/callback"
	defaultReturnTo = "/settings#twitch"
)

type connectState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	ReturnTo string `json:"r"`
	Exp      int64  `json:"e"`
}

func (s *Service) cookieName() string {
	if s.opts.SecureCookies {
		return "__Host-auc_connect"
	}
	return "auc_connect"
}

func (s *Service) redirectURI() string { return s.opts.PublicBaseURL + callbackPath }

func randomState() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Connect handles GET /api/v1/integrations/twitch/connect?returnTo= (m3-design §5.2).
func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	s := h.svc
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	returnTo := r.URL.Query().Get("returnTo")
	if returnTo == "" {
		returnTo = defaultReturnTo
	}
	returnTo = auth.SafeReturnTo(returnTo)
	if ok, _ := s.connectLimit.Allow(u.ID, s.now()); !ok {
		redirectResult(w, r, returnTo, ConnectRateLimited) // a top-level navigation: no JSON 429
		return
	}
	if !s.Configured() {
		redirectResult(w, r, returnTo, ConnectNotConfigured)
		return
	}
	st := connectState{State: randomState(), Verifier: oauth2.GenerateVerifier(), ReturnTo: returnTo,
		Exp: s.now().Add(connectStateTTL).Unix()}
	raw, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: s.opts.Keyring.SealString(string(raw), []byte(connectAAD+u.ID)),
		Path: "/", MaxAge: int(connectStateTTL.Seconds()),
		Secure: s.opts.SecureCookies, HttpOnly: true, SameSite: http.SameSiteLaxMode, // Lax: sent on the redirect back
	})
	q := url.Values{
		"response_type": {"code"}, "client_id": {s.opts.ClientID}, "redirect_uri": {s.redirectURI()},
		"scope": {strings.Join(twitch.ConnectScopes, " ")}, "state": {st.State}, "force_verify": {"true"},
	}
	if s.opts.PKCE {
		q.Set("code_challenge", oauth2.S256ChallengeFromVerifier(st.Verifier))
		q.Set("code_challenge_method", "S256")
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, s.client.Issuer()+"/authorize?"+q.Encode(), http.StatusFound)
}

// redirectResult sends the browser back to returnTo with ?twitch=connected or
// ?twitch_error=code, keeping a #fragment after the query.
func redirectResult(w http.ResponseWriter, r *http.Request, returnTo, errCode string) {
	path, frag, hasFrag := strings.Cut(returnTo, "#")
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	if errCode == "" {
		path += sep + "twitch=connected"
	} else {
		path += sep + "twitch_error=" + url.QueryEscape(errCode)
	}
	if hasFrag {
		path += "#" + frag
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// callbackBudget is the callback's write deadline: three Twitch calls of up to 10 s, the
// lock wait (5 s), disconnectBudget, the store (5 s) and a revoke (10 s), with some margin.
var callbackBudget = 3*10*time.Second + 5*time.Second + disconnectBudget + 5*time.Second + 10*time.Second + 5*time.Second

// Callback handles GET /api/v1/integrations/twitch/callback (m3-design §5.2). Codes, tokens
// and the query string are never logged.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	s := h.svc
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	// Up to three Twitch calls, then for a channel switch the lock wait, the bounded cleanup
	// of the old channel and the store, or the revoke of a refused grant: well past the
	// server's write timeout, and the redirect must still reach the browser.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(callbackBudget))
	st, stErr := s.readConnectState(r, u.ID)
	returnTo := defaultReturnTo
	if stErr == nil {
		returnTo = st.ReturnTo
	}
	q := r.URL.Query()
	// The state is checked first, also for ?error=: a link from elsewhere must neither show
	// "cancelled" nor end a connect in progress (its cookie is kept).
	if stErr != nil {
		redirectResult(w, r, returnTo, ConnectExpired)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 {
		s.opts.Logger.WarnContext(r.Context(), "twitch connect: state mismatch", "user_id", u.ID)
		redirectResult(w, r, returnTo, ConnectFailed)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: s.opts.SecureCookies, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	if e := q.Get("error"); e != "" || q.Get("code") == "" {
		code := ConnectFailed
		if e == "access_denied" {
			code = ConnectCancelled
		}
		redirectResult(w, r, returnTo, code)
		return
	}
	code := s.completeConnect(r.Context(), u.ID, q.Get("code"), st.Verifier)
	if code == "" {
		s.opts.Logger.InfoContext(r.Context(), "twitch connected", "user_id", u.ID)
	}
	redirectResult(w, r, returnTo, code)
}

func (s *Service) readConnectState(r *http.Request, userID string) (connectState, error) {
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return connectState{}, err
	}
	raw, err := s.opts.Keyring.OpenString(c.Value, []byte(connectAAD+userID))
	if err != nil {
		return connectState{}, err
	}
	var st connectState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return connectState{}, err
	}
	if s.now().Unix() > st.Exp {
		return connectState{}, errors.New("expired")
	}
	return st, nil
}

// completeConnect exchanges the code, checks the grant and stores the connection. It
// returns "" on success or a connect error code. On any failed check nothing is stored and
// the new grant is revoked (m3-design §5.2, §11 items 1 and 10) — unless the streamer
// already has a connection to that channel: whether Twitch's revoke can reach the user's
// other grant of our client is not documented, so a working connection is never risked.
func (s *Service) completeConnect(ctx context.Context, userID, code, verifier string) string {
	if !s.opts.PKCE {
		verifier = ""
	}
	tok, err := s.client.ExchangeCode(ctx, code, s.redirectURI(), verifier)
	if err != nil {
		if errors.Is(err, twitch.ErrNeedsReauth) {
			s.opts.Logger.WarnContext(ctx, "twitch connect: code refused", "user_id", userID)
			return ConnectFailed
		}
		s.opts.Logger.WarnContext(ctx, "twitch connect: exchange", "user_id", userID, "err", err)
		return ConnectUnavailable
	}
	var v twitch.Validation
	refuse := func(code string) string {
		s.opts.Logger.InfoContext(ctx, "twitch connect refused", "user_id", userID, "code", code)
		prev, err := s.connByStreamer(ctx, s.opts.Pool, userID)
		if err == nil && prev.holdsGrantFor(v.UserID) {
			return code // keep the working connection's channel untouched
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		for _, t := range []string{tok.RefreshToken, tok.AccessToken} {
			if err := s.client.Revoke(rctx, t); err != nil {
				s.opts.Logger.WarnContext(ctx, "twitch connect: revoke refused grant", "err", err)
			}
		}
		return code
	}
	v, err = s.client.Validate(ctx, tok.AccessToken)
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "twitch connect: validate", "err", err)
		return refuse(ConnectUnavailable)
	}
	isLogin, err := s.isTwitchLogin(ctx, userID, v.UserID)
	if err != nil {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: login id", "err", err)
		return refuse(ConnectUnavailable)
	}
	switch {
	case !isLogin:
		return refuse(ConnectWrongAccount)
	case !hasScopes(v.Scopes):
		return refuse(ConnectMissingScopes)
	}
	var isStreamer bool
	if err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, userID).Scan(&isStreamer); err != nil {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: streamer", "err", err)
		return refuse(ConnectUnavailable)
	}
	if !isStreamer {
		return refuse(ConnectHandleRequired)
	}
	if _, err := s.client.WithToken(tok.AccessToken, v.UserID).GetCustomRewards(ctx, false); err != nil {
		if errors.Is(err, twitch.ErrNotAffiliate) {
			return refuse(ConnectNotAffiliate)
		}
		s.opts.Logger.WarnContext(ctx, "twitch connect: affiliate check", "err", err)
		return refuse(ConnectUnavailable)
	}
	// Another channel than the connected one (a user with several Twitch logins): clean
	// the old channel up on Twitch first, as a disconnect would (rewards hidden or deleted,
	// subscriptions deleted, old grant revoked).
	if prev, err := s.connByStreamer(ctx, s.opts.Pool, userID); err == nil && prev.BroadcasterID != v.UserID {
		// The new channel is stored under the same lock as the old one's cleanup, so no job
		// runs against the half-switched connection (review M8).
		var storeErr error
		ok, err := s.withConnLock(ctx, prev.ID, 5*time.Second, func() error {
			cur, err := s.connByID(ctx, s.opts.Pool, prev.ID)
			var left []string
			cleaned := false
			switch {
			case errors.Is(err, errNoConnection): // disconnected meanwhile: a first connect
			case err != nil:
				return err
			default:
				tw, cancel := context.WithTimeout(context.WithoutCancel(ctx), disconnectBudget)
				left = s.disconnectTwitch(tw, cur)
				cancel()
				cleaned = cur.hasTokens()
			}
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			storeErr = s.storeConnection(sctx, userID, v, tok, left)
			if storeErr != nil && cleaned {
				s.dropRevokedGrant(context.WithoutCancel(ctx), prev.ID)
			}
			return nil
		})
		if err == nil && !ok {
			err = errBusy
		}
		if err == nil {
			err = storeErr
		}
		if err != nil {
			s.opts.Logger.ErrorContext(ctx, "twitch connect: switch channel", "err", err)
			return refuse(ConnectUnavailable)
		}
		return ""
	}
	if err := s.storeConnection(ctx, userID, v, tok, nil); err != nil {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: store", "err", err)
		return refuse(ConnectUnavailable)
	}
	// The grant this one replaced is not revoked (see above); it expires unused.
	return ""
}

// dropRevokedGrant marks a connection needs_reauth after a channel switch cleaned its old
// channel up on Twitch (grant revoked, rewards hidden, subscriptions deleted) but could not
// store the new one: the row must not go on showing the revoked grant as working (review
// follow-up 12). The rows of what Twitch kept stay, so the next switch or disconnect retries
// them.
func (s *Service) dropRevokedGrant(ctx context.Context, connID string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cur, err := s.connByID(ctx, s.opts.Pool, connID)
	if err == nil {
		// Guarded by the pair disconnectTwitch revoked (it re-read it at the end).
		err = s.needsReauthIf(ctx, connID, codeTokenRevoked, cur.RefreshToken)
	}
	if err != nil && !errors.Is(err, errNoConnection) {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: mark the old channel needs_reauth", "err", err)
	}
}

// holdsGrantFor reports whether the connection has tokens for Twitch channel twitchID
// ("" = the channel is unknown: any).
func (c conn) holdsGrantFor(twitchID string) bool {
	return c.hasTokens() && (twitchID == "" || twitchID == c.BroadcasterID)
}

// HasChannelConnection reports whether the streamer has a connection with tokens for Twitch
// channel twitchID ("" = unknown: any channel). The moderator import (M4) then keeps its own
// grant rather than revoke it, the rule completeConnect follows for a refused grant.
func (s *Service) HasChannelConnection(ctx context.Context, streamerID, twitchID string) (bool, error) {
	c, err := s.connByStreamer(ctx, s.opts.Pool, streamerID)
	if errors.Is(err, errNoConnection) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return c.holdsGrantFor(twitchID), nil
}

// isTwitchLogin reports whether twitchID is one of the Twitch accounts the user logs in
// with (m3-design §11 item 10).
func (s *Service) isTwitchLogin(ctx context.Context, userID, twitchID string) (bool, error) {
	if twitchID == "" {
		return false, nil
	}
	var ok bool
	err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_logins
		WHERE user_id = $1 AND provider = 'twitch' AND provider_user_id = $2)`, userID, twitchID).Scan(&ok)
	return ok, err
}

// storeConnection upserts the connection with sealed tokens, status reconnecting, the
// default reward set on first connect, and enqueues twitch.setup (with backfill: rewards
// left on Twitch by an earlier connection are adopted, and their open redemptions must come
// in) in the same transaction. Two concurrent first connects end in one row: the INSERT
// does nothing on conflict and the second one updates. left are subscriptions of a replaced
// channel the caller could not delete (twitch.cleanup, same transaction).
func (s *Service) storeConnection(ctx context.Context, userID string, v twitch.Validation, tok twitch.Token, left []string) error {
	var connID, oldBroadcaster string
	var version int
	err := db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		expires := s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		scopes := scopesOr(v.Scopes, tok.Scope)
		seal := func(id string) (a, r []byte) {
			return s.opts.Keyring.Seal([]byte(tok.AccessToken), tokenAAD(id, "access")),
				s.opts.Keyring.Seal([]byte(tok.RefreshToken), tokenAAD(id, "refresh"))
		}
		newID := s.opts.NewID()
		access, refresh := seal(newID)
		cfg, _ := json.Marshal(defaultConfig)
		err := tx.QueryRow(ctx, `INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id,
			provider_login, scopes, access_token, refresh_token, access_expires_at, validated_at, status, config)
			VALUES ($1, $2, 'twitch', $3, $4, $5, $6, $7, $8, now(), 'reconnecting', $9)
			ON CONFLICT DO NOTHING RETURNING version`,
			newID, userID, v.UserID, v.Login, scopes, access, refresh, expires, cfg).Scan(&version)
		if err == nil {
			connID = newID
			for pos, cost := range defaultCosts {
				if _, err := tx.Exec(ctx, `INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, state)
					VALUES ($1, $2, $3, $4, $5, $6, 'pending')`, s.opts.NewID(), connID, cost, defaultColor,
					rewardTitle(defaultConfig.Prefix, cost), pos); err != nil {
					return err
				}
			}
			return s.enqueueSetupNow(ctx, tx, connID, true)
		}
		if !db.IsNoRows(err) {
			return err
		}
		prev, err := scanConn(tx.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections
			WHERE streamer_id = $1 AND provider = 'twitch' FOR UPDATE`, userID))
		if err != nil {
			return err // errNoConnection: the channel is another streamer's
		}
		connID, oldBroadcaster = prev.ID, prev.BroadcasterID
		access, refresh = seal(connID)
		err = tx.QueryRow(ctx, `UPDATE integration_connections SET provider_user_id = $2, provider_login = $3,
			scopes = $4, access_token = $5, refresh_token = $6, access_expires_at = $7, validated_at = now(),
			status = 'reconnecting', error_code = NULL, status_since = now(), version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING version`, connID, v.UserID, v.Login, scopes, access, refresh, expires).Scan(&version)
		if err != nil {
			return err
		}
		if prev.BroadcasterID != v.UserID {
			// The old channel was cleaned up on Twitch by the caller; its rows go. Retiring
			// rewards were removed from the set and are not recreated on the new channel: they
			// are deleted before the rest becomes pending (review M8).
			if _, err := tx.Exec(ctx, `DELETE FROM twitch_rewards WHERE connection_id = $1 AND state = 'retiring'`, connID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE twitch_rewards SET twitch_reward_id = NULL, state = 'pending',
				error_code = NULL, is_enabled = NULL, is_paused = NULL WHERE connection_id = $1`, connID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM twitch_subscriptions WHERE connection_id = $1`, connID); err != nil {
				return err
			}
			if err := s.enqueueCleanup(ctx, tx, left); err != nil {
				return err
			}
		}
		return s.enqueueSetupNow(ctx, tx, connID, true)
	})
	if err != nil {
		return fmt.Errorf("integrations: store connection: %w", err)
	}
	s.tokens.forget(connID)
	s.forgetBroadcaster(v.UserID)
	if oldBroadcaster != "" && oldBroadcaster != v.UserID {
		s.forgetBroadcaster(oldBroadcaster) // its webhooks must no longer resolve to this connection
	}
	s.repeatOpen(userID)
	s.notify(userID, version)
	return nil
}
