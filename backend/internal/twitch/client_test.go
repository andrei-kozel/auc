package twitch_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

const redirectURI = "http://app.test/api/v1/integrations/twitch/callback"

// authorize runs the connect consent against the fake and returns the code.
func authorize(t *testing.T, f *twitchtest.Fake, scopes ...string) string {
	t.Helper()
	if len(scopes) == 0 {
		scopes = twitch.ConnectScopes
	}
	q := url.Values{"response_type": {"code"}, "client_id": {f.ClientID}, "redirect_uri": {redirectURI},
		"scope": {strings.Join(scopes, " ")}, "state": {"st"}}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(f.Issuer() + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Query().Get("state") != "st" {
		t.Fatalf("authorize redirect = %q", resp.Header.Get("Location"))
	}
	return loc.Query().Get("code")
}

// memTokens is a UserTokens over one connection, refreshing through the client.
type memTokens struct {
	mu        sync.Mutex
	c         *twitch.Client
	access    string
	refresh   string
	user      string
	refreshes int
}

func (m *memTokens) AccessToken(context.Context, string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.access == "" {
		return "", "", twitch.ErrNeedsReauth
	}
	return m.access, m.user, nil
}

func (m *memTokens) ForceRefresh(ctx context.Context, _ string, stale string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.access != stale {
		return m.access, nil
	}
	t, err := m.c.Refresh(ctx, m.refresh)
	if err != nil {
		m.access = ""
		return "", err
	}
	m.refreshes++
	m.access, m.refresh = t.AccessToken, t.RefreshToken
	return m.access, nil
}

func newClient(t *testing.T, f *twitchtest.Fake, users twitch.UserTokens) *twitch.Client {
	t.Helper()
	return twitch.New(twitch.Config{ClientID: f.ClientID, ClientSecret: f.ClientSecret, Issuer: f.Issuer(),
		APIURL: f.APIURL(), Users: users, Sleep: func(context.Context, time.Duration) error { return nil }})
}

func connected(t *testing.T, f *twitchtest.Fake) (*twitch.Client, *memTokens) {
	t.Helper()
	m := &memTokens{user: twitchtest.DefaultUserID}
	c := newClient(t, f, m)
	m.c = c
	tok, err := c.ExchangeCode(context.Background(), authorize(t, f), redirectURI, "")
	if err != nil {
		t.Fatal(err)
	}
	m.access, m.refresh = tok.AccessToken, tok.RefreshToken
	return c, m
}

func TestOAuthFlow(t *testing.T) {
	f := twitchtest.New(t, twitchtest.Options{AutoVerify: true})
	c := newClient(t, f, nil)
	ctx := context.Background()

	tok, err := c.ExchangeCode(ctx, authorize(t, f), redirectURI, "")
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.ExpiresIn <= 0 {
		t.Fatalf("token = %+v", tok)
	}
	if _, err := c.ExchangeCode(ctx, "used-or-bad", redirectURI, ""); !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("bad code: %v", err)
	}
	v, err := c.Validate(ctx, tok.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if v.UserID != twitchtest.DefaultUserID || v.Login != twitchtest.DefaultUserLogin || len(v.Scopes) != 2 || v.ClientID != f.ClientID {
		t.Fatalf("validate = %+v", v)
	}

	// Refresh rotates: the old refresh token dies.
	nt, err := c.Refresh(ctx, tok.RefreshToken)
	if err != nil || nt.RefreshToken == tok.RefreshToken {
		t.Fatalf("refresh = %+v, %v", nt, err)
	}
	if _, err := c.Refresh(ctx, tok.RefreshToken); !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("old refresh token: %v", err)
	}
	if _, err := c.Validate(ctx, tok.AccessToken); !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("old access token still valid: %v", err)
	}

	if err := c.Revoke(ctx, nt.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if err := c.Revoke(ctx, nt.RefreshToken); err != nil { // already revoked: 400 → nil
		t.Fatal(err)
	}
	if n := f.UserTokens(twitchtest.DefaultUserID); n != 0 {
		t.Fatalf("%d tokens left after revoke", n)
	}

	// Denied consent.
	f.DenyNext()
	if code := authorize(t, f); code != "" {
		t.Fatalf("denied consent returned code %q", code)
	}
}

func TestRewardsAndErrors(t *testing.T) {
	f := twitchtest.New(t, twitchtest.Options{AutoVerify: true})
	c, m := connected(t, f)
	ctx := context.Background()
	u := c.ForConnection("conn-1")

	r, err := u.CreateCustomReward(ctx, twitch.RewardFields{Title: twitch.Ptr("Auction 100"), Cost: twitch.Ptr[int64](100),
		BackgroundColor: twitch.Ptr("#9147FF"), IsUserInputRequired: twitch.Ptr(true), Prompt: twitch.Ptr("Write the lot name"),
		ShouldRedemptionsSkipRequestQueue: twitch.Ptr(false), IsPaused: twitch.Ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if r.ID == "" || r.Cost != 100 || !r.IsPaused || !r.IsUserInputRequired {
		t.Fatalf("reward = %+v", r)
	}
	// Duplicate title (case-insensitive) → Rejected with Twitch's message.
	_, err = u.CreateCustomReward(ctx, twitch.RewardFields{Title: twitch.Ptr("AUCTION 100"), Cost: twitch.Ptr[int64](5)})
	var rej *twitch.Rejected
	if !errors.As(err, &rej) || !strings.Contains(rej.Message, "DUPLICATE") {
		t.Fatalf("duplicate: %v", err)
	}
	// PATCH with false values (pointers to false are sent).
	r, err = u.UpdateCustomReward(ctx, r.ID, twitch.RewardFields{IsPaused: twitch.Ptr(false), IsEnabled: twitch.Ptr(false)})
	if err != nil || r.IsPaused || r.IsEnabled {
		t.Fatalf("update = %+v, %v", r, err)
	}
	// Another app's reward: listed, but not manageable.
	foreign, err := f.CreateForeignReward(twitchtest.DefaultUserID, "Hydrate", 50)
	if err != nil {
		t.Fatal(err)
	}
	all, err := u.GetCustomRewards(ctx, false)
	if err != nil || len(all) != 2 {
		t.Fatalf("all rewards = %v, %v", all, err)
	}
	own, err := u.GetCustomRewards(ctx, true)
	if err != nil || len(own) != 1 || own[0].ID != r.ID {
		t.Fatalf("own rewards = %v, %v", own, err)
	}
	if _, err := u.UpdateCustomReward(ctx, foreign, twitch.RewardFields{IsPaused: twitch.Ptr(true)}); !errors.Is(err, twitch.ErrNotManageable) {
		t.Fatalf("foreign update: %v", err)
	}
	if err := u.DeleteCustomReward(ctx, "00000000-0000-4000-8000-000000000000"); !errors.Is(err, twitch.ErrNotFound) {
		t.Fatalf("missing delete: %v", err)
	}

	// 401 → one refresh → retry succeeds.
	f.ExpireAccessTokens()
	if _, err := u.GetCustomRewards(ctx, true); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if m.refreshes != 1 {
		t.Fatalf("refreshes = %d", m.refreshes)
	}
	// 5xx → ErrUnavailable; 429 with a near reset waits and retries.
	f.FailNext(http.MethodGet, "/helix/channel_points/custom_rewards", http.StatusServiceUnavailable, 1)
	if _, err := u.GetCustomRewards(ctx, true); !errors.Is(err, twitch.ErrUnavailable) {
		t.Fatalf("503: %v", err)
	}
	f.FailNext(http.MethodGet, "/helix/channel_points/custom_rewards", http.StatusTooManyRequests, 1)
	if _, err := u.GetCustomRewards(ctx, true); err != nil {
		t.Fatalf("429 then ok: %v", err)
	}
	// Refresh token dead → ErrNeedsReauth.
	f.RevokeAuthorization(twitchtest.DefaultUserID)
	if _, err := u.GetCustomRewards(ctx, true); !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("revoked: %v", err)
	}

	if err := u.DeleteCustomReward(ctx, r.ID); !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("delete after revoke: %v", err)
	}
}

func TestNotAffiliate(t *testing.T) {
	f := twitchtest.New(t, twitchtest.Options{})
	f.SetAffiliate(twitchtest.DefaultUserID, false)
	c := newClient(t, f, nil)
	tok, err := c.ExchangeCode(context.Background(), authorize(t, f), redirectURI, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.WithToken(tok.AccessToken, twitchtest.DefaultUserID).GetCustomRewards(context.Background(), false)
	if !errors.Is(err, twitch.ErrNotAffiliate) {
		t.Fatalf("err = %v", err)
	}
}

func TestRateLimitedLongWait(t *testing.T) {
	srv := http.NewServeMux()
	var hits atomic.Int32
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/helix/") {
			hits.Add(1)
		}
		srv.ServeHTTP(w, r)
	})
	reset := time.Now().Add(time.Minute)
	srv.HandleFunc("/helix/eventsub/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Ratelimit-Remaining", "0")
		w.Header().Set("Ratelimit-Reset", itoa(reset.Unix()))
		w.WriteHeader(http.StatusTooManyRequests)
	})
	srv.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"app","expires_in":3600,"token_type":"bearer"}`))
	})
	ts := newServer(t, counted)
	calls := 0
	c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix",
		Sleep: func(context.Context, time.Duration) error { calls++; return nil }})
	_, err := c.ListSubscriptions(context.Background(), twitch.SubscriptionFilter{})
	var rl *twitch.RateLimited
	if !errors.As(err, &rl) || rl.Reset.Unix() != reset.Unix() || calls != 0 || hits.Load() != 1 {
		t.Fatalf("err = %v, sleeps = %d, hits = %d", err, calls, hits.Load())
	}
	// The bucket is known empty: the next call does not reach Twitch.
	_, err = c.ListSubscriptions(context.Background(), twitch.SubscriptionFilter{})
	if !errors.As(err, &rl) || hits.Load() != 1 {
		t.Fatalf("second call: %v, hits = %d", err, hits.Load())
	}
}

// A rate-limited OAuth call carries Twitch's reset time (Retry-After here), not "now".
func TestOAuthRateLimitedKeepsReset(t *testing.T) {
	srv := http.NewServeMux()
	srv.HandleFunc("/validate", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ts := newServer(t, srv)
	now := time.Now()
	c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix",
		Now: func() time.Time { return now }})
	_, err := c.Validate(context.Background(), "tok")
	var rl *twitch.RateLimited
	if !errors.As(err, &rl) || !rl.Reset.Equal(now.Add(30*time.Second)) {
		t.Fatalf("err = %v", err)
	}
}

// Redirects are not followed (the Authorization header must not travel), also with a
// caller's own client, which is not changed; a client without a timeout still gets one.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed atomic.Int32
	srv := http.NewServeMux()
	srv.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) { followed.Add(1) })
	srv.HandleFunc("/helix/eventsub/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	srv.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"app","expires_in":3600,"token_type":"bearer"}`))
	})
	ts := newServer(t, srv)
	own := &http.Client{}
	for _, hc := range []*http.Client{nil, own} {
		c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix", HTTPClient: hc})
		_, err := c.ListSubscriptions(context.Background(), twitch.SubscriptionFilter{})
		var rej *twitch.Rejected
		if !errors.As(err, &rej) || rej.Status != http.StatusFound {
			t.Fatalf("err = %v", err)
		}
	}
	if followed.Load() != 0 || own.CheckRedirect != nil {
		t.Fatalf("followed %d, caller's client changed", followed.Load())
	}
}

// readError keeps at most 200 runes of a non-JSON body and never splits one.
func TestErrorMessageIsValidUTF8(t *testing.T) {
	srv := http.NewServeMux()
	srv.HandleFunc("/validate", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("a" + strings.Repeat("é", 300)))
	})
	ts := newServer(t, srv)
	c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix"})
	_, err := c.Validate(context.Background(), "tok")
	m := twitch.Message(err)
	if !utf8.ValidString(m) || utf8.RuneCountInString(m) != 200 {
		t.Fatalf("message %q (%d runes)", m, utf8.RuneCountInString(m))
	}
}

// A 409 whose message holds no id is resolved by listing: a failed or revoked subscription
// with the same condition and callback (Twitch keeps them listed) is not the duplicate.
func TestCreateConflictSkipsDeadSubscriptions(t *testing.T) {
	const cb = "https://app.test/webhooks/twitch/k"
	srv := http.NewServeMux()
	srv.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"app","expires_in":3600,"token_type":"bearer"}`))
	})
	srv.HandleFunc("/helix/eventsub/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"Conflict","status":409,"message":"subscription already exists"}`))
			return
		}
		sub := func(id, status, version string) string {
			return `{"id":"` + id + `","status":"` + status + `","type":"channel.channel_points_custom_reward_redemption.add","version":"` +
				version + `","condition":{"broadcaster_user_id":"42"},"transport":{"method":"webhook","callback":"` + cb + `"}}`
		}
		_, _ = w.Write([]byte(`{"data":[` + sub("failed", eventsub.StatusVerificationFailed, "1") + `,` +
			sub("revoked", eventsub.StatusAuthorizationRevoked, "1") + `,` + sub("v2", eventsub.StatusEnabled, "2") + `,` +
			sub("live", eventsub.StatusEnabled, "1") + `]}`))
	})
	ts := newServer(t, srv)
	c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix"})
	got, err := c.CreateSubscription(context.Background(), eventsub.TypeRedemptionAdd, eventsub.Version1,
		eventsub.Condition{BroadcasterUserID: "42"}, cb, "secret")
	if !errors.Is(err, twitch.ErrConflict) || got.ID != "live" {
		t.Fatalf("got %q, err %v", got.ID, err)
	}
}

func TestRedemptions(t *testing.T) {
	f := twitchtest.New(t, twitchtest.Options{AutoVerify: true})
	c, _ := connected(t, f)
	ctx := context.Background()
	u := c.ForConnection("conn-1")
	r, err := u.CreateCustomReward(ctx, twitch.RewardFields{Title: twitch.Ptr("Auction 500"), Cost: twitch.Ptr[int64](500)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 3 {
		id, err := f.Redeem(twitchtest.RedeemRequest{RewardID: r.ID, UserName: "Viewer", UserInput: "Silksong"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := f.SetRedemptionStatus(ids[2], twitch.StatusFulfilled); err != nil {
		t.Fatal(err)
	}
	changed, err := u.UpdateRedemptionStatus(ctx, r.ID, ids, twitch.StatusCanceled)
	if err != nil || len(changed) != 2 {
		t.Fatalf("changed = %v, %v", changed, err)
	}
	got, err := u.GetRedemptions(ctx, r.ID, ids)
	if err != nil || len(got) != 3 {
		t.Fatalf("get = %v, %v", got, err)
	}
	st := map[string]string{}
	for _, g := range got {
		st[g.ID] = g.Status
	}
	if st[ids[0]] != "CANCELED" || st[ids[2]] != "FULFILLED" {
		t.Fatalf("statuses = %v", st)
	}
	if _, err := u.UpdateRedemptionStatus(ctx, r.ID, make([]string, 51), twitch.StatusCanceled); err == nil {
		t.Fatal("51 ids accepted")
	}

	// Backfill listing: pages of 50, oldest first.
	more, err := f.Burst(r.ID, 60, "x")
	if err != nil {
		t.Fatal(err)
	}
	var listed []twitch.Redemption
	after := ""
	for {
		page, cursor, err := u.ListRedemptions(ctx, r.ID, twitch.StatusUnfulfilled, after)
		if err != nil {
			t.Fatal(err)
		}
		listed = append(listed, page...)
		if cursor == "" {
			break
		}
		after = cursor
	}
	if len(listed) != len(more) || listed[0].ID != more[0] || listed[0].Event().Status != eventsub.RedemptionUnfulfilled {
		t.Fatalf("listed %d of %d", len(listed), len(more))
	}

	// Deleting the reward fulfils open redemptions.
	if err := u.DeleteCustomReward(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if red, _ := f.Redemption(more[0]); red.Status != "FULFILLED" {
		t.Fatalf("after delete: %s", red.Status)
	}
	if _, err := u.UpdateRedemptionStatus(ctx, r.ID, more[:1], twitch.StatusCanceled); !errors.Is(err, twitch.ErrNotFound) {
		t.Fatalf("deleted reward: %v", err)
	}
}

func TestSubscriptions(t *testing.T) {
	f := twitchtest.New(t, twitchtest.Options{AutoVerify: true})
	c, _ := connected(t, f)
	ctx := context.Background()
	const cb, secret = "http://app.test/webhooks/twitch", "a-secret-of-some-length"
	cond := eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}

	s, err := c.CreateSubscription(ctx, eventsub.TypeRedemptionAdd, "1", cond, cb, secret)
	if err != nil || s.ID == "" || s.Status != eventsub.StatusEnabled {
		t.Fatalf("create = %+v, %v", s, err)
	}
	dup, err := c.CreateSubscription(ctx, eventsub.TypeRedemptionAdd, "1", cond, cb, secret)
	if !errors.Is(err, twitch.ErrConflict) || dup.ID != s.ID {
		t.Fatalf("duplicate = %+v, %v", dup, err)
	}
	if _, err := c.CreateSubscription(ctx, eventsub.TypeAuthorizationRevoke, "1", eventsub.Condition{ClientID: f.ClientID}, cb, secret); err != nil {
		t.Fatal(err)
	}
	// Not authorised by that broadcaster → 403.
	if _, err := c.CreateSubscription(ctx, eventsub.TypeRedemptionAdd, "1", eventsub.Condition{BroadcasterUserID: twitchtest.OtherUserID}, cb, secret); !errors.Is(err, twitch.ErrNotManageable) {
		t.Fatalf("unauthorised: %v", err)
	}
	list, err := c.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: twitchtest.DefaultUserID})
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if err := c.DeleteSubscription(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSubscription(ctx, s.ID); err != nil { // already gone
		t.Fatal(err)
	}
	if err := c.ValidateApp(ctx); err != nil {
		t.Fatal(err)
	}
}
