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
	if ok, _ := s.connectLimit.Allow(u.ID, time.Now()); !ok {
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

// Callback handles GET /api/v1/integrations/twitch/callback (m3-design §5.2). Codes, tokens
// and the query string are never logged.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	s := h.svc
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: "", Path: "/", MaxAge: -1,
		Secure: s.opts.SecureCookies, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	st, stErr := s.readConnectState(r, u.ID)
	returnTo := defaultReturnTo
	if stErr == nil {
		returnTo = st.ReturnTo
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		code := ConnectFailed
		if e == "access_denied" {
			code = ConnectCancelled
		}
		redirectResult(w, r, returnTo, code)
		return
	}
	if stErr != nil {
		redirectResult(w, r, returnTo, ConnectExpired)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 || q.Get("code") == "" {
		s.opts.Logger.WarnContext(r.Context(), "twitch connect: state mismatch or no code", "user_id", u.ID)
		redirectResult(w, r, returnTo, ConnectFailed)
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
// the token is revoked (m3-design §5.2, §11 items 1 and 10).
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
	refuse := func(code string) string {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.client.Revoke(rctx, tok.RefreshToken); err != nil {
			s.opts.Logger.WarnContext(ctx, "twitch connect: revoke refused grant", "err", err)
		}
		if err := s.client.Revoke(rctx, tok.AccessToken); err != nil {
			s.opts.Logger.WarnContext(ctx, "twitch connect: revoke refused grant", "err", err)
		}
		s.opts.Logger.InfoContext(ctx, "twitch connect refused", "user_id", userID, "code", code)
		return code
	}
	v, err := s.client.Validate(ctx, tok.AccessToken)
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "twitch connect: validate", "err", err)
		return refuse(ConnectUnavailable)
	}
	loginID, err := s.twitchLoginID(ctx, userID)
	if err != nil {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: login id", "err", err)
		return refuse(ConnectUnavailable)
	}
	switch {
	case v.UserID == "" || v.UserID != loginID:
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
	old, err := s.storeConnection(ctx, userID, v, tok)
	if err != nil {
		s.opts.Logger.ErrorContext(ctx, "twitch connect: store", "err", err)
		return refuse(ConnectUnavailable)
	}
	// The grant we replaced is no longer used.
	if old.refresh != "" {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.client.Revoke(rctx, old.refresh)
	}
	return ""
}

// twitchLoginID is the Twitch user id the user logs in with ("" when none).
func (s *Service) twitchLoginID(ctx context.Context, userID string) (string, error) {
	var id string
	err := s.opts.Pool.QueryRow(ctx, `SELECT provider_user_id FROM user_logins
		WHERE user_id = $1 AND provider = 'twitch' ORDER BY last_login_at DESC LIMIT 1`, userID).Scan(&id)
	if db.IsNoRows(err) {
		return "", nil
	}
	return id, err
}

type replacedGrant struct{ refresh string }

// storeConnection upserts the connection with sealed tokens, status reconnecting, the
// default reward set on first connect, and enqueues twitch.setup in the same transaction.
func (s *Service) storeConnection(ctx context.Context, userID string, v twitch.Validation, tok twitch.Token) (replacedGrant, error) {
	var old replacedGrant
	var connID string
	var version int
	err := db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		prev, err := scanConn(tx.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections
			WHERE streamer_id = $1 AND provider = 'twitch' FOR UPDATE`, userID))
		fresh := errors.Is(err, errNoConnection)
		if err != nil && !fresh {
			return err
		}
		connID = prev.ID
		if fresh {
			connID = s.opts.NewID()
		} else if prev.RefreshToken != nil {
			if rt, err := s.opts.Keyring.Open(prev.RefreshToken, tokenAAD(connID, "refresh")); err == nil {
				old.refresh = string(rt)
			}
		}
		access := s.opts.Keyring.Seal([]byte(tok.AccessToken), tokenAAD(connID, "access"))
		refresh := s.opts.Keyring.Seal([]byte(tok.RefreshToken), tokenAAD(connID, "refresh"))
		expires := s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		scopes := scopesOr(v.Scopes, tok.Scope)
		if fresh {
			cfg, _ := json.Marshal(defaultConfig)
			err = tx.QueryRow(ctx, `INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id,
				provider_login, scopes, access_token, refresh_token, access_expires_at, validated_at, status, config)
				VALUES ($1, $2, 'twitch', $3, $4, $5, $6, $7, $8, now(), 'reconnecting', $9) RETURNING version`,
				connID, userID, v.UserID, v.Login, scopes, access, refresh, expires, cfg).Scan(&version)
			if err != nil {
				return err
			}
			for pos, cost := range defaultCosts {
				if _, err := tx.Exec(ctx, `INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, state)
					VALUES ($1, $2, $3, $4, $5, $6, 'pending')`, s.opts.NewID(), connID, cost, defaultColor,
					rewardTitle(defaultConfig.Prefix, cost), pos); err != nil {
					return err
				}
			}
		} else {
			err = tx.QueryRow(ctx, `UPDATE integration_connections SET provider_user_id = $2, provider_login = $3,
				scopes = $4, access_token = $5, refresh_token = $6, access_expires_at = $7, validated_at = now(),
				status = 'reconnecting', error_code = NULL, status_since = now(), version = version + 1, updated_at = now()
				WHERE id = $1 RETURNING version`, connID, v.UserID, v.Login, scopes, access, refresh, expires).Scan(&version)
			if err != nil {
				return err
			}
			if prev.BroadcasterID != v.UserID {
				// Another channel (the login account changed): the old rewards and
				// subscriptions belong to it.
				if _, err := tx.Exec(ctx, `UPDATE twitch_rewards SET twitch_reward_id = NULL, state = 'pending',
					error_code = NULL, is_enabled = NULL, is_paused = NULL WHERE connection_id = $1`, connID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM twitch_rewards WHERE connection_id = $1 AND state = 'retiring'`, connID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM twitch_subscriptions WHERE connection_id = $1`, connID); err != nil {
					return err
				}
			}
		}
		return s.enqueueSetup(ctx, tx, connID, !fresh)
	})
	if err != nil {
		return replacedGrant{}, fmt.Errorf("integrations: store connection: %w", err)
	}
	s.tokens.forget(connID)
	s.forgetBroadcaster(v.UserID)
	s.notify(userID, version)
	return old, nil
}
