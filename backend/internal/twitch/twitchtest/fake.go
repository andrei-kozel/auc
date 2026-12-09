// Package twitchtest is a stateful fake Twitch for tests and local development
// (m3-design §10.1): OIDC login (authtest), OAuth authorize/token/validate/revoke, Helix custom
// rewards and redemptions, EventSub webhook subscriptions with signed deliveries to the
// callback, and a control page plus JSON control API to drive it (redeem, resend, cancel on
// Twitch, revoke, …). It enforces the documented Helix rules we rely on: ≤ 50 rewards per
// channel, titles ≤ 45 characters and unique (case-insensitive), only the creating client may
// change a reward or its redemptions, only UNFULFILLED redemptions change, ≤ 50 ids per call,
// and deleting a reward fulfils its UNFULFILLED redemptions.
//
// Layout under the base URL: OAuth/OIDC at the root (TWITCH_ISSUER = base), Helix under
// /helix (TWITCH_API_URL = base + "/helix"), the control page at / and the JSON control API
// under /_control/.
package twitchtest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auth/authtest"
	"auc/backend/internal/twitch/eventsub"
)

// Defaults of a new fake.
const (
	DefaultUserID    = "12345"
	DefaultUserLogin = "cool_streamer"
	DefaultUserName  = "Cool_Streamer"
	OtherUserID      = "67890"
	OtherUserLogin   = "other_channel"
	OtherUserName    = "Other_Channel"
	// ForeignClientID owns rewards created "by another app" (control API).
	ForeignClientID = "another-app"
	maxRewards      = 50
	maxTitle        = 45
)

// User is a Twitch account known to the fake.
type User struct {
	ID          string `json:"id"`
	Login       string `json:"login"`
	DisplayName string `json:"displayName"`
	Affiliate   bool   `json:"affiliate"`
}

// Reward is a custom reward in the fake.
type Reward struct {
	ID                  string `json:"id"`
	BroadcasterID       string `json:"broadcaster_id"`
	Title               string `json:"title"`
	Prompt              string `json:"prompt"`
	Cost                int64  `json:"cost"`
	BackgroundColor     string `json:"background_color"`
	IsEnabled           bool   `json:"is_enabled"`
	IsUserInputRequired bool   `json:"is_user_input_required"`
	IsPaused            bool   `json:"is_paused"`
	SkipQueue           bool   `json:"should_redemptions_skip_request_queue"`
	OwnerClientID       string `json:"owner_client_id"`
}

// Redemption is a redemption in the fake. Status is upper case (Helix).
type Redemption struct {
	ID            string    `json:"id"`
	BroadcasterID string    `json:"broadcaster_id"`
	RewardID      string    `json:"reward_id"`
	RewardTitle   string    `json:"reward_title"`
	RewardPrompt  string    `json:"reward_prompt"`
	Cost          int64     `json:"cost"`
	UserID        string    `json:"user_id"`
	UserLogin     string    `json:"user_login"`
	UserName      string    `json:"user_name"`
	UserInput     string    `json:"user_input"`
	Status        string    `json:"status"`
	RedeemedAt    time.Time `json:"redeemed_at"`
}

// Subscription is an EventSub subscription in the fake (with its secret).
type Subscription struct {
	eventsub.Subscription
	Secret string `json:"-"`
}

// Call is one logged Helix or OAuth request.
type Call struct {
	At     time.Time `json:"at"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Query  string    `json:"query"`
	Body   string    `json:"body,omitempty"`
	Status int       `json:"status"`
}

// Delivery is one logged webhook delivery.
type Delivery struct {
	At        time.Time `json:"at"`
	MessageID string    `json:"messageId"`
	Type      string    `json:"type"`    // message type
	SubType   string    `json:"subType"` // subscription type
	Status    int       `json:"status"`  // callback's answer; 0 = network error
	Error     string    `json:"error,omitempty"`
}

type tokenInfo struct {
	userID  string // "" = app token
	scopes  []string
	expires time.Time
	refresh string // the refresh token issued with it
}

type grant struct {
	userID, redirect, challenge, method string
	scopes                              []string
}

type sentMessage struct {
	sub       Subscription
	messageID string
	body      []byte
}

type failure struct {
	status int
	count  int
}

// Fake is the fake Twitch. Create it with New (tests) or NewFake (cmd/devtwitch).
type Fake struct {
	Server       *httptest.Server // set by New
	ClientID     string
	ClientSecret string

	base string
	oidc *authtest.Provider
	hc   *http.Client

	mu          sync.Mutex
	users       map[string]*User
	moderators  map[string][]User // broadcaster id → moderators, in Twitch order
	userOrder   []string
	loginUser   string
	channelUser string   // authorised on connect; "" = loginUser
	grantScopes []string // nil = as requested
	denyNext    bool
	autoVerify  bool
	tokenTTL    time.Duration
	codes       map[string]grant
	tokens      map[string]*tokenInfo // access token → info
	refresh     map[string]*tokenInfo // refresh token → info (scopes, user)
	rewards     map[string]*Reward
	rewardOrder []string
	redemptions map[string]*Redemption
	redOrder    []string
	subs        map[string]*Subscription
	subOrder    []string
	lastMsg     map[string]sentMessage // redemption id → last redemption.add message
	calls       []Call
	deliveries  []Delivery
	fail        map[string]*failure // "METHOD /path" → injected failure
	wg          sync.WaitGroup
}

// Options tune a fake.
type Options struct {
	// AutoVerify marks new subscriptions enabled without sending the challenge (tests that
	// have no webhook receiver).
	AutoVerify bool
	// TokenTTL is the lifetime of user and app access tokens (default 4 h).
	TokenTTL time.Duration
}

// New starts a fake on a test server; it stops when the test ends.
func New(t testing.TB, opts Options) *Fake {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	f, err := NewFake("http://"+srv.Listener.Addr().String(), opts)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = f.Handler()
	srv.Start()
	f.Server = srv
	t.Cleanup(func() {
		srv.Close()
		f.wg.Wait()
	})
	return f
}

// NewFake returns a fake that will be reachable at base; serve Handler there.
func NewFake(base string, opts Options) (*Fake, error) {
	p, err := authtest.NewProvider(base)
	if err != nil {
		return nil, err
	}
	if opts.TokenTTL <= 0 {
		opts.TokenTTL = 4 * time.Hour
	}
	f := &Fake{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret, base: base, oidc: p,
		hc:    &http.Client{Timeout: 10 * time.Second},
		users: map[string]*User{}, moderators: map[string][]User{}, codes: map[string]grant{}, tokens: map[string]*tokenInfo{},
		refresh: map[string]*tokenInfo{}, rewards: map[string]*Reward{}, redemptions: map[string]*Redemption{},
		subs: map[string]*Subscription{}, lastMsg: map[string]sentMessage{}, fail: map[string]*failure{},
		autoVerify: opts.AutoVerify, tokenTTL: opts.TokenTTL,
	}
	f.addUser(User{ID: DefaultUserID, Login: DefaultUserLogin, DisplayName: DefaultUserName, Affiliate: true})
	f.addUser(User{ID: OtherUserID, Login: OtherUserLogin, DisplayName: OtherUserName, Affiliate: true})
	f.SetLoginUser(DefaultUserID)
	return f, nil
}

// Issuer is TWITCH_ISSUER for the backend.
func (f *Fake) Issuer() string { return f.base }

// APIURL is TWITCH_API_URL for the backend.
func (f *Fake) APIURL() string { return f.base + "/helix" }

// OIDC returns the embedded login provider.
func (f *Fake) OIDC() *authtest.Provider { return f.oidc }

// Wait waits for asynchronous webhook deliveries in flight.
func (f *Fake) Wait() { f.wg.Wait() }

// Handler serves everything.
func (f *Fake) Handler() http.Handler {
	mux := http.NewServeMux()
	login := f.oidc.Handler()
	mux.Handle("GET /.well-known/openid-configuration", login)
	mux.Handle("GET /keys", login)
	mux.HandleFunc("GET /authorize", f.authorize)
	mux.HandleFunc("POST /token", f.token)
	mux.HandleFunc("GET /validate", f.validate)
	mux.HandleFunc("POST /revoke", f.revoke)
	mux.HandleFunc("/helix/", f.helix)
	f.controlRoutes(mux)
	return mux
}

func (f *Fake) addUser(u User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[u.ID]; !ok {
		f.userOrder = append(f.userOrder, u.ID)
	}
	f.users[u.ID] = &u
}

// AddUser adds or replaces a Twitch account.
func (f *Fake) AddUser(u User) { f.addUser(u) }

// SetModerators sets a channel's moderators, in the order Get Moderators lists them.
func (f *Fake) SetModerators(broadcasterID string, mods []User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moderators[broadcasterID] = slices.Clone(mods)
}

// SetLoginUser sets the account that logs in (OIDC sub = id) and, unless SetChannelUser
// says otherwise, authorises the connect flow.
func (f *Fake) SetLoginUser(id string) {
	f.mu.Lock()
	u := f.users[id]
	f.loginUser = id
	f.mu.Unlock()
	if u != nil {
		f.oidc.SetUser(u.ID, u.DisplayName)
	}
}

// SetChannelUser sets the account authorised by the next connect flows ("" = the login
// account), to simulate connecting a different channel.
func (f *Fake) SetChannelUser(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channelUser = id
}

// SetAffiliate sets whether a channel is Affiliate/Partner (channel points available).
func (f *Fake) SetAffiliate(id string, affiliate bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.users[id]; u != nil {
		u.Affiliate = affiliate
	}
}

// SetGrantScopes makes connect grant exactly these scopes (nil = what was asked).
func (f *Fake) SetGrantScopes(scopes []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grantScopes = scopes
}

// DenyNext makes the next connect authorisation fail with error=access_denied.
func (f *Fake) DenyNext() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.denyNext = true
}

// SetAutoVerify switches challenge-less verification of new subscriptions.
func (f *Fake) SetAutoVerify(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autoVerify = on
}

// ExpireAccessTokens invalidates every user access token (refresh tokens stay valid), so the
// next Helix call answers 401 and the client must refresh.
func (f *Fake) ExpireAccessTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, t := range f.tokens {
		if t.userID != "" {
			delete(f.tokens, k)
		}
	}
}

// FailNext makes the next n requests to "METHOD /path" (e.g. "PATCH
// /helix/channel_points/custom_rewards") answer status. For the token endpoint the path
// includes the grant type: FailNext("POST", "/token refresh_token", 400, 1).
func (f *Fake) FailNext(method, path string, status, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[method+" "+path] = &failure{status: status, count: n}
}

// Calls returns the logged requests (Helix and OAuth token/validate/revoke).
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// CountCalls counts logged calls with method and path.
func (f *Fake) CountCalls(method, path string) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Method == method && c.Path == path {
			n++
		}
	}
	return n
}

// Deliveries returns the logged webhook deliveries.
func (f *Fake) Deliveries() []Delivery {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deliveries)
}

// Rewards returns a channel's rewards in creation order.
func (f *Fake) Rewards(broadcasterID string) []Reward {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Reward
	for _, id := range f.rewardOrder {
		if r := f.rewards[id]; r != nil && r.BroadcasterID == broadcasterID {
			out = append(out, *r)
		}
	}
	return out
}

// Redemption returns one redemption.
func (f *Fake) Redemption(id string) (Redemption, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.redemptions[id]
	if !ok {
		return Redemption{}, false
	}
	return *r, true
}

// Subscriptions returns every subscription in creation order.
func (f *Fake) Subscriptions() []Subscription {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Subscription
	for _, id := range f.subOrder {
		if s := f.subs[id]; s != nil {
			out = append(out, *s)
		}
	}
	return out
}

// UserTokens returns the live access tokens of a user (for tests: is anything left after a
// revoke?).
func (f *Fake) UserTokens(userID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, t := range f.tokens {
		if t.userID == userID {
			n++
		}
	}
	for _, t := range f.refresh {
		if t.userID == userID {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------------------
// OAuth

func (f *Fake) logCall(r *http.Request, body string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{At: time.Now(), Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body, Status: status})
	if len(f.calls) > 5000 {
		f.calls = slices.Clone(f.calls[len(f.calls)-4000:])
	}
}

func (f *Fake) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scopes := strings.Fields(q.Get("scope"))
	if slices.Contains(scopes, "openid") {
		f.mu.Lock()
		u := f.users[f.loginUser]
		f.mu.Unlock()
		if u != nil {
			f.oidc.SetUser(u.ID, u.DisplayName)
		}
		f.oidc.Handler().ServeHTTP(w, r)
		return
	}
	if q.Get("client_id") != f.ClientID || q.Get("response_type") != "code" || q.Get("redirect_uri") == "" {
		http.Error(w, "bad client_id, response_type or redirect_uri", http.StatusBadRequest)
		return
	}
	back, err := parseURL(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	bq := back.Query()
	bq.Set("state", q.Get("state"))
	f.mu.Lock()
	deny := f.denyNext
	f.denyNext = false
	user := f.channelUser
	if user == "" {
		user = f.loginUser
	}
	granted := scopes
	if f.grantScopes != nil {
		granted = slices.Clone(f.grantScopes)
	}
	code := randHex()
	if !deny {
		f.codes[code] = grant{userID: user, scopes: granted, redirect: q.Get("redirect_uri"),
			challenge: q.Get("code_challenge"), method: q.Get("code_challenge_method")}
	}
	f.mu.Unlock()
	if deny {
		bq.Set("error", "access_denied")
		bq.Set("error_description", "The user denied you access")
	} else {
		bq.Set("code", code)
		bq.Set("scope", strings.Join(granted, " "))
	}
	back.RawQuery = bq.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (f *Fake) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	form := r.PostForm
	gt := form.Get("grant_type")
	if gt == "authorization_code" {
		f.mu.Lock()
		_, mine := f.codes[form.Get("code")]
		f.mu.Unlock()
		if !mine {
			f.oidc.Handler().ServeHTTP(w, r) // a login code
			return
		}
	}
	f.mu.Lock()
	fl := f.fail["POST /token "+gt]
	if fl != nil && fl.count > 0 {
		fl.count--
		f.mu.Unlock()
		f.logCall(r, "grant_type="+gt, fl.status)
		writeJSON(w, fl.status, apiErr(fl.status, "injected failure"))
		return
	}
	f.mu.Unlock()
	status, body := f.tokenGrant(form.Get("grant_type"), form)
	f.logCall(r, "grant_type="+gt, status)
	writeJSON(w, status, body)
}

func (f *Fake) tokenGrant(gt string, form map[string][]string) (int, any) {
	get := func(k string) string {
		if v := form[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if get("client_id") != f.ClientID || get("client_secret") != f.ClientSecret {
		return http.StatusForbidden, apiErr(http.StatusForbidden, "invalid client secret")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch gt {
	case "authorization_code":
		g, ok := f.codes[get("code")]
		delete(f.codes, get("code"))
		if !ok || get("redirect_uri") != g.redirect {
			return http.StatusBadRequest, apiErr(http.StatusBadRequest, "Invalid authorization code")
		}
		if g.challenge != "" && !pkceOK(g.method, g.challenge, get("code_verifier")) {
			return http.StatusBadRequest, apiErr(http.StatusBadRequest, "Invalid code verifier")
		}
		return http.StatusOK, f.issueLocked(g.userID, g.scopes)
	case "refresh_token":
		old, ok := f.refresh[get("refresh_token")]
		if !ok {
			return http.StatusBadRequest, apiErr(http.StatusBadRequest, "Invalid refresh token")
		}
		// Rotate: the old refresh token and its access token die.
		delete(f.refresh, get("refresh_token"))
		for k, t := range f.tokens {
			if t.refresh == get("refresh_token") {
				delete(f.tokens, k)
			}
		}
		return http.StatusOK, f.issueLocked(old.userID, old.scopes)
	case "client_credentials":
		tok := "app-" + randHex()
		f.tokens[tok] = &tokenInfo{expires: time.Now().Add(f.tokenTTL)}
		return http.StatusOK, map[string]any{"access_token": tok, "expires_in": int(f.tokenTTL.Seconds()), "token_type": "bearer"}
	default:
		return http.StatusBadRequest, apiErr(http.StatusBadRequest, "unsupported grant_type")
	}
}

func (f *Fake) issueLocked(userID string, scopes []string) map[string]any {
	access, refresh := "user-"+randHex(), "refresh-"+randHex()
	info := &tokenInfo{userID: userID, scopes: slices.Clone(scopes), expires: time.Now().Add(f.tokenTTL), refresh: refresh}
	f.tokens[access] = info
	f.refresh[refresh] = &tokenInfo{userID: userID, scopes: slices.Clone(scopes)}
	return map[string]any{
		"access_token": access, "refresh_token": refresh, "expires_in": int(f.tokenTTL.Seconds()),
		"scope": scopes, "token_type": "bearer",
	}
}

func (f *Fake) validate(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "OAuth ")
	f.mu.Lock()
	info := f.tokens[tok]
	var u *User
	if info != nil {
		u = f.users[info.userID]
	}
	f.mu.Unlock()
	if !ok || info == nil || time.Now().After(info.expires) {
		f.logCall(r, "", http.StatusUnauthorized)
		writeJSON(w, http.StatusUnauthorized, apiErr(http.StatusUnauthorized, "invalid access token"))
		return
	}
	f.logCall(r, "", http.StatusOK)
	out := map[string]any{"client_id": f.ClientID, "scopes": info.scopes, "expires_in": int(time.Until(info.expires).Seconds())}
	if info.scopes == nil {
		out["scopes"] = []string{}
	}
	if u != nil {
		out["login"], out["user_id"] = u.Login, u.ID
	}
	writeJSON(w, http.StatusOK, out)
}

func (f *Fake) revoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	tok := r.PostForm.Get("token")
	if r.PostForm.Get("client_id") != f.ClientID {
		f.logCall(r, "", http.StatusBadRequest)
		writeJSON(w, http.StatusBadRequest, apiErr(http.StatusBadRequest, "invalid client"))
		return
	}
	f.mu.Lock()
	_, isAccess := f.tokens[tok]
	_, isRefresh := f.refresh[tok]
	if isAccess {
		delete(f.tokens, tok)
	}
	if isRefresh {
		// Revoking a refresh token kills the grant (its access tokens too).
		delete(f.refresh, tok)
		for k, t := range f.tokens {
			if t.refresh == tok {
				delete(f.tokens, k)
			}
		}
	}
	f.mu.Unlock()
	kind := "access"
	if isRefresh {
		kind = "refresh"
	}
	if !isAccess && !isRefresh {
		f.logCall(r, "token=unknown", http.StatusBadRequest)
		writeJSON(w, http.StatusBadRequest, apiErr(http.StatusBadRequest, "Invalid token"))
		return
	}
	f.logCall(r, "token="+kind, http.StatusOK)
	w.WriteHeader(http.StatusOK)
}

// ---------------------------------------------------------------------------------------
// helpers

func apiErr(status int, msg string) map[string]any {
	return map[string]any{"error": http.StatusText(status), "status": status, "message": msg}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randHex() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
