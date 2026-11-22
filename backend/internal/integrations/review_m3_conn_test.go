package integrations

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/twitchtest"
)

// Review M8: switching to another channel does not bring retiring rewards back, and the old
// channel no longer resolves to the connection (no 30 s directory cache).
func TestChannelSwitchDropsRetiringAndForgetsTheOldChannel(t *testing.T) {
	e := newEnv(t)
	e.connect()
	r500 := e.fakeRewards()["Auction 500"]
	e.ingest.setOpen(r500.ID, 1) // open redemptions keep it retiring
	cur := e.getRewards()
	var specs []dto.TwitchRewardSpec
	for _, r := range cur.Rewards {
		if r.Cost != 500 {
			specs = append(specs, dto.TwitchRewardSpec{Cost: r.Cost, Color: r.Color})
		}
	}
	w := write(cur, specs...)
	if status, _, _ := e.putRewards(w); status != http.StatusOK {
		t.Fatalf("save %d", status)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE state = 'retiring'`); n != 1 {
		t.Fatalf("%d retiring", n)
	}
	if _, ok, err := e.svc.ByBroadcaster(e.ctx, twitchtest.DefaultUserID); err != nil || !ok {
		t.Fatal("old channel not cached before the switch")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
		VALUES ('twitch', $1, $2, 'other')`, twitchtest.OtherUserID, e.userID); err != nil {
		t.Fatal(err)
	}
	e.fake.SetChannelUser(twitchtest.OtherUserID)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	if _, ok, err := e.svc.ByBroadcaster(e.ctx, twitchtest.DefaultUserID); err != nil || ok {
		t.Fatalf("old channel still resolves (ok=%v, err=%v)", ok, err)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE cost = 500`); n != 0 {
		t.Fatal("the retiring reward came back as pending")
	}
	if err := e.svc.Setup(e.ctx, e.conn().ID, true); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fake.Rewards(twitchtest.OtherUserID)); n != 3 {
		t.Fatalf("%d rewards on the new channel", n)
	}
}

// slowTwitch blocks every Helix and OAuth call until its context ends (Twitch timing out).
type slowTwitch struct{}

func (slowTwitch) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Review M12: a disconnect while Twitch hangs still deletes the connection (Twitch gets a
// bounded part) and leaves the subscriptions to twitch.cleanup, in the same transaction.
func TestDisconnectWhileTwitchHangs(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	old := disconnectBudget
	disconnectBudget = 300 * time.Millisecond
	t.Cleanup(func() { disconnectBudget = old })
	e.opts.HTTPClient = &http.Client{Transport: slowTwitch{}}
	svc := e.newService(e.svc.jobs)
	start := time.Now()
	if _, err := svc.Disconnect(e.ctx, e.userID, true); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("disconnect took %s", d)
	}
	if n := e.count(`SELECT count(*) FROM integration_connections WHERE id = $1`, c.ID); n != 0 {
		t.Fatal("connection kept")
	}
	var raw []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT args FROM river_job WHERE kind = 'twitch.cleanup'`).Scan(&raw); err != nil {
		t.Fatalf("no cleanup job: %v", err)
	}
	var args CleanupArgs
	if err := json.Unmarshal(raw, &args); err != nil || len(args.SubscriptionIDs) != 4 {
		t.Fatalf("cleanup %s", raw)
	}
}

// Review L17: a refresh during the disconnect rotates the pair; the rotated pair is revoked.
func TestDisconnectRevokesTheRotatedTokens(t *testing.T) {
	e := newEnv(t)
	e.connect()
	e.fake.ExpireAccessTokens() // the first call of the disconnect refreshes
	before := refreshCalls(e.fake)
	if _, err := e.svc.Disconnect(e.ctx, e.userID, true); err != nil {
		t.Fatal(err)
	}
	if refreshCalls(e.fake) == before {
		t.Fatal("no refresh during the disconnect")
	}
	if n := e.fake.UserTokens(twitchtest.DefaultUserID); n != 0 {
		t.Fatalf("%d live tokens after the disconnect", n)
	}
}

// Review M13: an unreachable callback is retried hourly (not every pass once the first hour
// is over), and subscriptions that vanished at Twitch without a revocation are restored.
func TestReconcileRetriesHourlyAndFindsMissingSubscriptions(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET status = 'error', error_code = 'callback_unreachable',
		status_since = now() - interval '2 hours' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	setups := func() int {
		return e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.setup' AND args->>'connectionId' = $1`, c.ID)
	}
	clear := func() {
		if _, err := e.pool.Exec(e.ctx, `DELETE FROM river_job`); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if setups() != 1 {
		t.Fatal("no retry after an hour")
	}
	clear()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if setups() != 0 {
		t.Fatal("retried again within the hour")
	}

	// Active, but one subscription is gone at Twitch and no revocation came.
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusActive {
		t.Fatal("not active")
	}
	var subID string
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1 LIMIT 1`, c.ID).Scan(&subID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.client.DeleteSubscription(e.ctx, subID); err != nil {
		t.Fatal(err)
	}
	clear()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusReconnecting || setups() != 1 {
		t.Fatalf("missing subscription not acted on: %s, %d setups", e.conn().Status, setups())
	}
	if e.jobs("twitch.app_setup") == 0 {
		t.Fatal("missing app-wide subscription not scheduled")
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, enabled := e.subsOn(e.svc.callback); enabled != 4 || e.conn().Status != StatusActive {
		t.Fatalf("%d enabled, %s", enabled, e.conn().Status)
	}
}

// Review H3: a connection left tokenless outside needs_reauth (older rows) is repaired by
// reconcile and by "Check again".
func TestTokenlessConnectionIsRepaired(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	wedge := func() {
		if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET access_token = NULL, refresh_token = NULL,
			status = 'reconnecting', error_code = NULL WHERE id = $1`, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	wedge()
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusNeedsReauth || got.ErrorCode != codeTokenRevoked {
		t.Fatalf("after reconcile: %s %s", got.Status, got.ErrorCode)
	}
	wedge()
	if err := e.svc.Check(e.ctx, e.userID); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusNeedsReauth {
		t.Fatalf("after check: %s", got.Status)
	}
}

// A refused reconnect to the channel already connected keeps the working connection and
// does not revoke anything (the revoke could reach the working grant).
func TestRefusedReconnectToTheSameChannelKeepsTheConnection(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	e.fake.SetGrantScopes([]string{twitch.ScopeReadRedemptions})
	u := e.connectFlow()
	if got := u.Query().Get("twitch_error"); got != ConnectMissingScopes {
		t.Fatalf("redirect %s", u)
	}
	got := e.conn()
	if !got.hasTokens() || !bytes.Equal(got.RefreshToken, c.RefreshToken) || got.Status != StatusActive {
		t.Fatalf("working connection changed: %s", got.Status)
	}
	if e.fake.CountCalls(http.MethodPost, "/revoke") != 0 {
		t.Fatal("a grant was revoked")
	}
	if _, err := e.svc.client.ForConnection(c.ID).GetCustomRewards(e.ctx, true); err != nil {
		t.Fatalf("working grant broken: %v", err)
	}
}

// An expired connect cookie (older than 10 minutes) answers expired and stores nothing.
func TestExpiredConnectCookie(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	resp := e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
	consent := e.get(b, resp.Header.Get("Location"))
	later := time.Now().Add(connectStateTTL + time.Minute)
	e.svc.opts.Now = func() time.Time { return later }
	resp = e.get(b, consent.Header.Get("Location"))
	if loc := resp.Header.Get("Location"); !contains(loc, "twitch_error=expired") {
		t.Fatalf("expired cookie → %s", loc)
	}
	if n := e.count(`SELECT count(*) FROM integration_connections`); n != 0 {
		t.Fatalf("%d connections", n)
	}
}
