package integrations

import (
	"bytes"
	"net/http"
	"sync"
	"testing"

	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/twitchtest"
)

func TestConnectStoresSealedTokensAndDefaults(t *testing.T) {
	e := newEnv(t)
	u := e.connectFlow()
	if u.Path != "/settings" || u.Query().Get("twitch") != "connected" || u.Fragment != "twitch" {
		t.Fatalf("redirect = %s", u)
	}
	c := e.conn()
	if c.Status != StatusReconnecting || c.BroadcasterID != twitchtest.DefaultUserID || c.Login != twitchtest.DefaultUserLogin ||
		!c.Listening || c.Config != defaultConfig || !hasScopes(c.Scopes) {
		t.Fatalf("connection = %+v", c)
	}
	// Tokens are sealed: no plaintext token prefix in the bytea, and they open only with
	// their own AAD.
	if bytes.Contains(c.AccessToken, []byte("user-")) || bytes.Contains(c.RefreshToken, []byte("refresh-")) {
		t.Fatal("token stored in plaintext")
	}
	if _, err := e.opts.Keyring.Open(c.AccessToken, tokenAAD(c.ID, "refresh")); err == nil {
		t.Fatal("access token opens with the refresh AAD")
	}
	rows, err := e.svc.rewards(e.ctx, e.pool, c.ID)
	if err != nil || len(rows) != 4 || rows[0].Title != "Auction 100" || rows[3].Cost != 5000 || rows[0].Color != "#9147FF" || rows[0].State != rewardPending {
		t.Fatalf("rewards = %+v, %v", rows, err)
	}
	if e.jobs("twitch.setup") != 1 {
		t.Fatal("setup job not enqueued")
	}
	if len(e.changes) == 0 {
		t.Fatal("OnChange not called")
	}

	// Setup: four subscriptions, the default rewards on Twitch (paused: bound, no auction),
	// status active.
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := e.conn().Status; got != StatusActive {
		t.Fatalf("status after setup = %s", got)
	}
	if n := e.count(`SELECT count(*) FROM twitch_subscriptions WHERE connection_id = $1 AND status = 'enabled'`, c.ID); n != 4 {
		t.Fatalf("%d subscriptions", n)
	}
	fr := e.fakeRewards()
	for _, title := range []string{"Auction 100", "Auction 500", "Auction 1000", "Auction 5000"} {
		r, ok := fr[title]
		if !ok || !r.IsEnabled || !r.IsPaused || !r.IsUserInputRequired || r.SkipQueue || r.Prompt != "Write the lot name" || r.BackgroundColor != "#9147FF" {
			t.Fatalf("reward %q = %+v (%v)", title, r, ok)
		}
	}

	// Reconnecting the same account keeps the connection id and the set; the old grant is
	// not revoked (review L9: a revoke might reach the new grant too).
	before := e.count(`SELECT count(*) FROM twitch_rewards WHERE connection_id = $1`, c.ID)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatalf("reconnect = %s", u)
	}
	if again := e.conn(); again.ID != c.ID || e.count(`SELECT count(*) FROM twitch_rewards WHERE connection_id = $1`, c.ID) != before {
		t.Fatal("reconnect replaced the connection")
	}
	if n := e.fake.UserTokens(twitchtest.DefaultUserID); n != 4 { // both grants, access + refresh each
		t.Fatalf("%d tokens", n)
	}
}

func TestConnectRefusals(t *testing.T) {
	tests := []struct {
		name  string
		setup func(e *env) []string // returns extra request headers
		want  string
	}{
		{"cancelled", func(e *env) []string { e.fake.DenyNext(); return nil }, ConnectCancelled},
		{"wrong account", func(e *env) []string { e.fake.SetChannelUser(twitchtest.OtherUserID); return nil }, ConnectWrongAccount},
		{"missing scopes", func(e *env) []string {
			e.fake.SetGrantScopes([]string{twitch.ScopeReadRedemptions})
			return nil
		}, ConnectMissingScopes},
		{"not affiliate", func(e *env) []string { e.fake.SetAffiliate(twitchtest.DefaultUserID, false); return nil }, ConnectNotAffiliate},
		{"no handle yet", func(e *env) []string {
			id := e.addStreamer("55555", "", false)
			e.fake.AddUser(twitchtest.User{ID: "55555", Login: "newbie", DisplayName: "Newbie", Affiliate: true})
			e.fake.SetChannelUser("55555")
			return []string{"X-Test-User", id}
		}, ConnectHandleRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			hdr := tt.setup(e)
			u := e.connectFlow(hdr...)
			if got := u.Query().Get("twitch_error"); got != tt.want || u.Fragment != "twitch" {
				t.Fatalf("redirect = %s, want twitch_error=%s", u, tt.want)
			}
			if n := e.count(`SELECT count(*) FROM integration_connections`); n != 0 {
				t.Fatalf("%d connections stored", n)
			}
			// The refused grant is revoked at Twitch (a denied consent issued none).
			for _, id := range []string{twitchtest.DefaultUserID, twitchtest.OtherUserID, "55555"} {
				if n := e.fake.UserTokens(id); n != 0 {
					t.Fatalf("user %s keeps %d tokens", id, n)
				}
			}
		})
	}
}

func TestCallbackStateChecks(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	// No connect cookie: expired.
	resp := e.get(b, e.srv.URL+"/api/v1/integrations/twitch/callback?code=x&state=y")
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch_error=expired") {
		t.Fatalf("no cookie → %s", loc)
	}
	// State mismatch: failed.
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
	if resp.StatusCode != http.StatusFound {
		t.Fatal(resp.Status)
	}
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/callback?code=x&state=forged")
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch_error=failed") {
		t.Fatalf("state mismatch → %s", loc)
	}
	// ?error= from a link elsewhere (no matching state) neither says "cancelled" nor ends
	// the connect in progress.
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
	consentURL := resp.Header.Get("Location")
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/callback?error=access_denied&state=forged")
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch_error=failed") {
		t.Fatalf("forged error → %s", loc)
	}
	consent := e.get(b, consentURL)
	resp = e.get(b, consent.Header.Get("Location"))
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch=connected") {
		t.Fatalf("connect after a forged error → %s", loc)
	}
	// A cookie issued to another user does not open for this one.
	other := e.addStreamer("777", "someone_else", true)
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
	consent = e.get(b, resp.Header.Get("Location"))
	resp = e.get(b, consent.Header.Get("Location"), "X-Test-User", other)
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch_error=expired") {
		t.Fatalf("other user's cookie → %s", loc)
	}
	// Without a session: to /login.
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect", "X-Test-User", "none")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("anonymous connect → %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// returnTo is never an open redirect.
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect?returnTo=//evil.example")
	resp = e.get(b, resp.Header.Get("Location"))
	resp = e.get(b, resp.Header.Get("Location"))
	if loc := resp.Header.Get("Location"); loc != "/?twitch=connected" {
		t.Fatalf("open redirect: %s", loc)
	}
	if n := e.count(`SELECT count(*) FROM integration_connections`); n != 1 {
		t.Fatalf("%d connections", n)
	}
}

// Two tabs completing a first connect at once end with one connection (review L10).
func TestConcurrentFirstConnects(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	results := make([]string, 2)
	for i := range 2 {
		wg.Go(func() { results[i] = e.connectFlow().RawQuery })
	}
	wg.Wait()
	for _, r := range results {
		if !contains(r, "twitch=connected") {
			t.Fatalf("results %v", results)
		}
	}
	if n := e.count(`SELECT count(*) FROM integration_connections`); n != 1 {
		t.Fatalf("%d connections", n)
	}
}

// A user with two Twitch logins who connects the other channel: the old channel is cleaned up
// on Twitch like a disconnect (review L5).
func TestConnectAnotherChannelCleansUpTheOld(t *testing.T) {
	e := newEnv(t)
	e.connect()
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
		VALUES ('twitch', $1, $2, 'other')`, twitchtest.OtherUserID, e.userID); err != nil {
		t.Fatal(err)
	}
	e.fake.SetChannelUser(twitchtest.OtherUserID)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	for _, s := range e.fake.Subscriptions() {
		if s.Condition.BroadcasterUserID == twitchtest.DefaultUserID {
			t.Fatalf("old channel's subscription left: %+v", s)
		}
	}
	if n := len(e.fake.Rewards(twitchtest.DefaultUserID)); n != 0 {
		t.Fatalf("%d rewards left on the old channel", n)
	}
	c := e.conn()
	if c.BroadcasterID != twitchtest.OtherUserID {
		t.Fatalf("broadcaster %s", c.BroadcasterID)
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fake.Rewards(twitchtest.OtherUserID)); n != 4 {
		t.Fatalf("%d rewards on the new channel", n)
	}
}

// HasChannelConnection is the moderator import's "keep the grant" check (M3's rule in
// completeConnect): a connection with tokens for that channel, or any when the channel is
// unknown.
func TestHasChannelConnection(t *testing.T) {
	e := newEnv(t)
	has := func(twitchID string) bool {
		t.Helper()
		ok, err := e.svc.HasChannelConnection(e.ctx, e.userID, twitchID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if has(twitchtest.DefaultUserID) || has("") {
		t.Fatal("connected before connecting")
	}
	e.connect()
	if !has(twitchtest.DefaultUserID) || !has("") || has(twitchtest.OtherUserID) {
		t.Fatal("wrong answer with a connection")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET access_token = NULL, refresh_token = NULL`); err != nil {
		t.Fatal(err)
	}
	if has(twitchtest.DefaultUserID) || has("") {
		t.Fatal("a connection without tokens counts")
	}
}
