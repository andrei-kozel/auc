package integrations

import (
	"bytes"
	"net/http"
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
	// revoked.
	before := e.count(`SELECT count(*) FROM twitch_rewards WHERE connection_id = $1`, c.ID)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatalf("reconnect = %s", u)
	}
	if again := e.conn(); again.ID != c.ID || e.count(`SELECT count(*) FROM twitch_rewards WHERE connection_id = $1`, c.ID) != before {
		t.Fatal("reconnect replaced the connection")
	}
	if e.fake.UserTokens(twitchtest.DefaultUserID) != 2 { // one access + one refresh token left
		t.Fatalf("old grant not revoked: %d tokens", e.fake.UserTokens(twitchtest.DefaultUserID))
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
	// A cookie issued to another user does not open for this one.
	other := e.addStreamer("777", "someone_else", true)
	resp = e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
	consent := e.get(b, resp.Header.Get("Location"))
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
