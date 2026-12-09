package twitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Defaults of the real Twitch.
const (
	DefaultIssuer = "https://id.twitch.tv/oauth2"
	DefaultAPIURL = "https://api.twitch.tv/helix"
)

// Scopes the connect flow asks for (m3-design §5.2).
const (
	ScopeReadRedemptions   = "channel:read:redemptions"
	ScopeManageRedemptions = "channel:manage:redemptions"
	// ScopeModerationRead lets Get Moderators list the channel's moderators (asked by the
	// moderator import, not by the connect flow).
	ScopeModerationRead = "moderation:read"
)

// ConnectScopes are both scopes, in the order they are requested.
var ConnectScopes = []string{ScopeReadRedemptions, ScopeManageRedemptions}

const (
	requestTimeout = 10 * time.Second
	maxRateWait    = 10 * time.Second
	maxBody        = 4 << 20
)

// UserTokens supplies user access tokens per connection. The integrations token store
// implements it: refreshes are serialised per connection across instances (m3-design §5.3).
type UserTokens interface {
	// AccessToken returns a token valid for more than a few minutes and the broadcaster id
	// of the connection. ErrNeedsReauth when the connection has no usable token.
	AccessToken(ctx context.Context, connectionID string) (token, broadcasterID string, err error)
	// ForceRefresh is called after Helix answered 401 to stale; it refreshes unless another
	// caller already did and returns the current token. ErrNeedsReauth when the refresh
	// token is dead (the store marks the connection needs_reauth).
	ForceRefresh(ctx context.Context, connectionID, stale string) (string, error)
}

// Config configures a Client.
type Config struct {
	ClientID     string
	ClientSecret string
	Issuer       string // OAuth base: {Issuer}/token, /validate, /revoke, /authorize
	APIURL       string // Helix base
	HTTPClient   *http.Client
	Users        UserTokens // nil: user calls only through WithToken
	Metrics      *Metrics   // nil: unregistered collectors
	Now          func() time.Time
	// Sleep waits for a rate-limit reset; nil sleeps on a timer (tests replace it).
	Sleep func(ctx context.Context, d time.Duration) error
}

// Client talks to Twitch's OAuth endpoints and Helix. Safe for concurrent use.
type Client struct {
	cfg Config
	hc  *http.Client

	appMu    sync.Mutex
	appTok   string
	appExp   time.Time
	appFetch *appFetch // the running app-token fetch, if any

	rlMu    sync.Mutex
	buckets map[string]bucket // "app" or "user:<id>" → last seen limits
}

type bucket struct {
	remaining int
	reset     time.Time
}

// New returns a client.
func New(cfg Config) *Client {
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	if cfg.APIURL == "" {
		cfg.APIURL = DefaultAPIURL
	}
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	cfg.APIURL = strings.TrimRight(cfg.APIURL, "/")
	if cfg.Metrics == nil {
		cfg.Metrics = NewMetrics()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	// Twitch never redirects an API or OAuth call: a redirect is answered as it is (and then
	// fails as an unexpected status) instead of being followed with our headers. A copy, so a
	// caller's client is not changed.
	hc := &http.Client{Timeout: requestTimeout}
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		hc = &cp
	}
	if hc.CheckRedirect == nil {
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &Client{cfg: cfg, hc: hc, buckets: map[string]bucket{}}
}

// ClientID is the application's client id.
func (c *Client) ClientID() string { return c.cfg.ClientID }

// Issuer is the OAuth base URL.
func (c *Client) Issuer() string { return c.cfg.Issuer }

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Metrics are the Twitch client's Prometheus collectors.
type Metrics struct {
	Requests *prometheus.CounterVec // auc_twitch_requests_total{endpoint, class}
	Refresh  *prometheus.CounterVec // auc_twitch_token_refresh_total{result}
}

// NewMetrics returns unregistered collectors.
func NewMetrics() *Metrics {
	return &Metrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_twitch_requests_total",
			Help: "Requests to Twitch (Helix and OAuth) by endpoint and result class.",
		}, []string{"endpoint", "class"}),
		Refresh: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_twitch_token_refresh_total",
			Help: "User token refreshes by result (ok, revoked, error).",
		}, []string{"result"}),
	}
}

// Collectors lists the collectors for registration.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.Requests, m.Refresh}
}

// apiError carries a typed kind (one of the Err* sentinels) and Twitch's message.
type apiError struct {
	kind    error
	status  int
	message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%v (%d): %s", e.kind, e.status, e.message)
}
func (e *apiError) Unwrap() error { return e.kind }

// Message returns Twitch's error message of err, if it came from a Twitch response.
func Message(err error) string {
	var a *apiError
	if errors.As(err, &a) {
		return a.message
	}
	var r *Rejected
	if errors.As(err, &r) {
		return r.Message
	}
	return ""
}

// errorBody is Helix's and OAuth's error JSON.
type errorBody struct {
	Error   string `json:"error"`
	Status  int    `json:"status"`
	Message string `json:"message"`
}

func readError(resp *http.Response, body []byte) string {
	var e errorBody
	if json.Unmarshal(body, &e) == nil && (e.Message != "" || e.Error != "") {
		if e.Message != "" {
			return e.Message
		}
		return e.Error
	}
	s := strings.ToValidUTF8(strings.TrimSpace(string(body)), "\uFFFD")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	if s == "" {
		s = resp.Status
	}
	return s
}

// classify maps an unsuccessful status to an error. forbidden is the kind used for 403.
func classify(status int, msg string, forbidden error, reset time.Time) error {
	switch {
	case status == http.StatusUnauthorized:
		return &apiError{kind: ErrNeedsReauth, status: status, message: msg}
	case status == http.StatusForbidden:
		if forbidden == nil {
			forbidden = ErrNotManageable
			if l := strings.ToLower(msg); strings.Contains(l, "affiliate") || strings.Contains(l, "partner") {
				forbidden = ErrNotAffiliate
			}
		}
		return &apiError{kind: forbidden, status: status, message: msg}
	case status == http.StatusNotFound:
		return &apiError{kind: ErrNotFound, status: status, message: msg}
	case status == http.StatusConflict:
		return &apiError{kind: ErrConflict, status: status, message: msg}
	case status == http.StatusTooManyRequests:
		return &RateLimited{Reset: reset}
	case status >= 500:
		return &apiError{kind: ErrUnavailable, status: status, message: msg}
	default:
		return &Rejected{Status: status, Message: msg}
	}
}

func statusClass(status int, err error) string {
	switch {
	case err != nil && status == 0:
		return "error"
	case status == http.StatusTooManyRequests:
		return "429"
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	default:
		return "2xx"
	}
}

// send performs one HTTP request and reads the whole body. A network error or timeout is
// ErrUnavailable.
func (c *Client) send(ctx context.Context, endpoint string, req *http.Request) (*http.Response, []byte, error) {
	if c.hc.Timeout <= 0 {
		// A caller's client without a timeout: still never wait on Twitch forever (the app
		// token fetch runs on a context without a deadline).
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, requestTimeout)
		defer cancel()
	}
	resp, err := c.hc.Do(req.WithContext(ctx))
	if err != nil {
		c.cfg.Metrics.Requests.WithLabelValues(endpoint, "error").Inc()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, fmt.Errorf("%w: %s %s: %v", ErrUnavailable, req.Method, endpoint, redactURLError(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		c.cfg.Metrics.Requests.WithLabelValues(endpoint, "error").Inc()
		return nil, nil, fmt.Errorf("%w: read %s: %v", ErrUnavailable, endpoint, err)
	}
	c.cfg.Metrics.Requests.WithLabelValues(endpoint, statusClass(resp.StatusCode, nil)).Inc()
	return resp, body, nil
}

// redactURLError drops the URL (which may carry ids or, for OAuth, nothing secret but still
// noisy) from a *url.Error.
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// ---------------------------------------------------------------------------------------
// OAuth

// Token is an OAuth token response.
type Token struct {
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token"`
	ExpiresIn    int64    `json:"expires_in"`
	Scope        []string `json:"scope"`
	TokenType    string   `json:"token_type"`
}

// Validation is the response of {issuer}/validate.
type Validation struct {
	ClientID  string   `json:"client_id"`
	Login     string   `json:"login"`
	Scopes    []string `json:"scopes"`
	UserID    string   `json:"user_id"`
	ExpiresIn int64    `json:"expires_in"`
}

func (c *Client) postForm(ctx context.Context, endpoint, path string, form url.Values) (*http.Response, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, c.cfg.Issuer+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return c.send(ctx, endpoint, req)
}

func (c *Client) tokenRequest(ctx context.Context, form url.Values) (Token, error) {
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret) // client_secret_post: Twitch's only method
	resp, body, err := c.postForm(ctx, "oauth_token", "/token", form)
	if err != nil {
		return Token{}, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := readError(resp, body)
		if deadGrant(form.Get("grant_type"), resp.StatusCode, body) {
			return Token{}, &apiError{kind: ErrNeedsReauth, status: resp.StatusCode, message: msg}
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			// Anything else is ours (bad client id or secret, a malformed request): never
			// a reason to drop a streamer's grant. Callers retry; the message is logged.
			return Token{}, &apiError{kind: ErrUnavailable, status: resp.StatusCode, message: msg}
		}
		return Token{}, classify(resp.StatusCode, msg, nil, c.resetOf(resp.Header))
	}
	var t Token
	if err := json.Unmarshal(body, &t); err != nil || t.AccessToken == "" {
		return Token{}, fmt.Errorf("%w: bad token response", ErrUnavailable)
	}
	return t, nil
}

// deadGrant reports whether a /token error means the code or refresh token itself is
// invalid: for a refresh, 400 with Twitch's documented "Invalid refresh token" or the OAuth
// error "invalid_grant"; for a code exchange, any 400 (nothing stored is at stake).
func deadGrant(grantType string, status int, body []byte) bool {
	if status != http.StatusBadRequest {
		return false
	}
	var e errorBody
	_ = json.Unmarshal(body, &e)
	m := strings.ToLower(e.Message)
	switch {
	case strings.EqualFold(e.Error, "invalid_grant"):
		return true
	case grantType == "refresh_token":
		return strings.Contains(m, "invalid refresh token")
	case grantType == "authorization_code":
		return true
	}
	return false
}

// ExchangeCode trades an authorization code (connect flow) for a user token pair.
func (c *Client) ExchangeCode(ctx context.Context, code, redirectURI, verifier string) (Token, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI}}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	return c.tokenRequest(ctx, form)
}

// Refresh trades a refresh token for a new pair (the refresh token may rotate).
// ErrNeedsReauth when Twitch refuses it.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Token, error) {
	t, err := c.tokenRequest(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
	switch {
	case err == nil:
		c.cfg.Metrics.Refresh.WithLabelValues("ok").Inc()
		if t.RefreshToken == "" {
			t.RefreshToken = refreshToken
		}
	case errors.Is(err, ErrNeedsReauth):
		c.cfg.Metrics.Refresh.WithLabelValues("revoked").Inc()
	default:
		c.cfg.Metrics.Refresh.WithLabelValues("error").Inc()
	}
	return t, err
}

// Validate calls {issuer}/validate. ErrNeedsReauth when the token is invalid (401).
func (c *Client) Validate(ctx context.Context, accessToken string) (Validation, error) {
	req, err := http.NewRequest(http.MethodGet, c.cfg.Issuer+"/validate", nil)
	if err != nil {
		return Validation{}, err
	}
	req.Header.Set("Authorization", "OAuth "+accessToken)
	resp, body, err := c.send(ctx, "oauth_validate", req)
	if err != nil {
		return Validation{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Validation{}, classify(resp.StatusCode, readError(resp, body), nil, c.resetOf(resp.Header))
	}
	var v Validation
	if err := json.Unmarshal(body, &v); err != nil {
		return Validation{}, fmt.Errorf("%w: bad validate response", ErrUnavailable)
	}
	return v, nil
}

// Revoke revokes a token (access or refresh) at {issuer}/revoke. Best effort for callers:
// an already invalid token answers 400, which is reported as nil.
func (c *Client) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	resp, body, err := c.postForm(ctx, "oauth_revoke", "/revoke", url.Values{"client_id": {c.cfg.ClientID}, "token": {token}})
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusBadRequest {
		return nil
	}
	return classify(resp.StatusCode, readError(resp, body), nil, c.resetOf(resp.Header))
}

// resetOf is when a rate-limited OAuth call may be retried: Ratelimit-Reset (unix seconds) or
// Retry-After (seconds), else in a second.
func (c *Client) resetOf(h http.Header) time.Time {
	now := c.cfg.Now()
	if v, err := strconv.ParseInt(h.Get("Ratelimit-Reset"), 10, 64); err == nil && v > 0 {
		return time.Unix(v, 0)
	}
	if v, err := strconv.Atoi(h.Get("Retry-After")); err == nil && v > 0 {
		return now.Add(time.Duration(v) * time.Second)
	}
	return now.Add(time.Second)
}

// appToken returns the app access token, fetching it once for concurrent callers. The fetch
// runs on its own (it serves every waiter, so no caller's cancellation stops it, and it is
// bounded by the request timeout); each caller waits only as long as its own context allows.
func (c *Client) appToken(ctx context.Context) (string, error) {
	c.appMu.Lock()
	if c.appTok != "" && c.cfg.Now().Before(c.appExp) {
		t := c.appTok
		c.appMu.Unlock()
		return t, nil
	}
	f := c.appFetch
	if f == nil {
		f = &appFetch{done: make(chan struct{})}
		c.appFetch = f
		go c.fetchAppToken(context.WithoutCancel(ctx), f)
	}
	c.appMu.Unlock()
	select {
	case <-f.done:
		return f.tok, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// appFetch is one app-token fetch; tok and err are set before done is closed.
type appFetch struct {
	done chan struct{}
	tok  string
	err  error
}

func (c *Client) fetchAppToken(ctx context.Context, f *appFetch) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	t, err := c.tokenRequest(ctx, url.Values{"grant_type": {"client_credentials"}})
	if errors.Is(err, ErrNeedsReauth) {
		// Bad client credentials: not a user problem.
		err = fmt.Errorf("%w: app token refused: %s", ErrUnavailable, Message(err))
	}
	c.appMu.Lock()
	if err == nil {
		life := time.Duration(t.ExpiresIn) * time.Second
		// Renew well before expiry (at 80 %, and at least a minute early).
		c.appTok, c.appExp = t.AccessToken, c.cfg.Now().Add(appTokenTTL(life))
		f.tok = t.AccessToken
	}
	f.err = err
	c.appFetch = nil
	c.appMu.Unlock()
	close(f.done)
}

// appTokenTTL is how long an app token is used: 80 % of its life and at least a minute
// before expiry, but never less than 10 s (a tiny or zero expires_in must not make every
// call fetch a new token).
func appTokenTTL(life time.Duration) time.Duration {
	return max(10*time.Second, min(life*8/10, life-time.Minute))
}

// dropAppToken forgets stale so the next call fetches a new one (after a 401).
func (c *Client) dropAppToken(stale string) {
	c.appMu.Lock()
	if c.appTok == stale {
		c.appTok = ""
	}
	c.appMu.Unlock()
}

// ValidateApp validates the app token (hourly, m3-design §5.3); an invalid one is dropped
// and fetched again.
func (c *Client) ValidateApp(ctx context.Context) error {
	tok, err := c.appToken(ctx)
	if err != nil {
		return err
	}
	if _, err := c.Validate(ctx, tok); err != nil {
		if errors.Is(err, ErrNeedsReauth) {
			c.dropAppToken(tok)
			_, err = c.appToken(ctx)
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------------------
// Helix

// auth says which token a Helix call uses.
type auth struct {
	app    bool
	connID string // user token from UserTokens
	token  string // fixed user token (connect flow, before anything is stored)
}

func (a auth) bucketKey() string {
	switch {
	case a.app:
		return "app"
	case a.connID != "":
		return "user:" + a.connID
	default:
		return "user:token"
	}
}

type helixReq struct {
	endpoint  string // metrics label
	method    string
	path      string
	query     url.Values
	body      any
	forbidden error // kind for 403; nil = by message
}

// helix performs a Helix call with rate-limit handling and one token refresh on 401, and
// decodes a 2xx JSON body into out (if not nil).
func (c *Client) helix(ctx context.Context, a auth, r helixReq, out any) (int, error) {
	var payload []byte
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return 0, err
		}
		payload = b
	}
	refreshed := false
	for attempt := 0; ; attempt++ {
		if err := c.waitBucket(ctx, a.bucketKey()); err != nil {
			return 0, err
		}
		token, err := c.tokenFor(ctx, a)
		if err != nil {
			return 0, err
		}
		u := c.cfg.APIURL + r.path
		if len(r.query) > 0 {
			u += "?" + r.query.Encode()
		}
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequest(r.method, u, rd)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Client-Id", c.cfg.ClientID)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, body, err := c.send(ctx, r.endpoint, req)
		if err != nil {
			return 0, err
		}
		reset := c.noteBucket(a.bucketKey(), resp.Header)
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			if out != nil && len(body) > 0 {
				if err := json.Unmarshal(body, out); err != nil {
					return resp.StatusCode, fmt.Errorf("%w: decode %s: %v", ErrUnavailable, r.endpoint, err)
				}
			}
			return resp.StatusCode, nil
		case resp.StatusCode == http.StatusUnauthorized && !refreshed:
			refreshed = true
			if a.app {
				c.dropAppToken(token)
				continue
			}
			if a.connID != "" && c.cfg.Users != nil {
				if _, err := c.cfg.Users.ForceRefresh(ctx, a.connID, token); err != nil {
					return resp.StatusCode, err
				}
				continue
			}
		case resp.StatusCode == http.StatusTooManyRequests && attempt < 3:
			wait := reset.Sub(c.cfg.Now())
			if wait <= maxRateWait {
				if err := c.cfg.Sleep(ctx, max(wait, 100*time.Millisecond)); err != nil {
					return 0, err
				}
				continue
			}
		}
		return resp.StatusCode, classify(resp.StatusCode, readError(resp, body), r.forbidden, reset)
	}
}

func (c *Client) tokenFor(ctx context.Context, a auth) (string, error) {
	switch {
	case a.app:
		return c.appToken(ctx)
	case a.token != "":
		return a.token, nil
	case a.connID != "" && c.cfg.Users != nil:
		t, _, err := c.cfg.Users.AccessToken(ctx, a.connID)
		return t, err
	default:
		return "", errors.New("twitch: no token source")
	}
}

// noteBucket records Ratelimit-Remaining/Reset and returns the reset time (now + 1 s when
// the header is absent).
func (c *Client) noteBucket(key string, h http.Header) time.Time {
	now := c.cfg.Now()
	reset := now.Add(time.Second)
	if v, err := strconv.ParseInt(h.Get("Ratelimit-Reset"), 10, 64); err == nil && v > 0 {
		reset = time.Unix(v, 0)
	}
	rem, err := strconv.Atoi(h.Get("Ratelimit-Remaining"))
	if err != nil {
		return reset
	}
	c.rlMu.Lock()
	defer c.rlMu.Unlock()
	if rem > 0 {
		delete(c.buckets, key)
	} else {
		c.buckets[key] = bucket{remaining: rem, reset: reset}
	}
	if len(c.buckets) > 10000 { // bounded: drop everything rather than grow
		clear(c.buckets)
	}
	return reset
}

// waitBucket waits for a known-empty bucket to refill when that takes ≤ 10 s, else returns
// *RateLimited without calling Twitch.
func (c *Client) waitBucket(ctx context.Context, key string) error {
	c.rlMu.Lock()
	b, ok := c.buckets[key]
	c.rlMu.Unlock()
	if !ok {
		return nil
	}
	wait := b.reset.Sub(c.cfg.Now())
	if wait <= 0 {
		c.rlMu.Lock()
		delete(c.buckets, key)
		c.rlMu.Unlock()
		return nil
	}
	if wait > maxRateWait {
		return &RateLimited{Reset: b.reset}
	}
	return c.cfg.Sleep(ctx, wait)
}
