package twitch_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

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
	ts := newServer(t, srv)
	calls := 0
	c := twitch.New(twitch.Config{ClientID: "c", ClientSecret: "s", Issuer: ts, APIURL: ts + "/helix",
		Sleep: func(context.Context, time.Duration) error { calls++; return nil }})
	_, err := c.ListSubscriptions(context.Background(), twitch.SubscriptionFilter{})
	var rl *twitch.RateLimited
	if !errors.As(err, &rl) || rl.Reset.Unix() != reset.Unix() || calls != 0 {
		t.Fatalf("err = %v, sleeps = %d", err, calls)
	}
	// The bucket is known empty: the next call does not reach Twitch.
	_, err = c.ListSubscriptions(context.Background(), twitch.SubscriptionFilter{})
	if !errors.As(err, &rl) {
		t.Fatalf("second call: %v", err)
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
