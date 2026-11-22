package integrations

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

// slowPatches delays every reward PATCH (Twitch answering slowly) and passes the rest on.
type slowPatches struct{ delay time.Duration }

func (s slowPatches) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPatch {
		select {
		case <-time.After(s.delay):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Follow-up 11: the disconnect's own reads run after slow Twitch calls (within the budget):
// the subscription ids are read, so they are deleted (or left to twitch.cleanup) even when
// Twitch cannot list them, and the pair a refresh rotated is the one revoked.
func TestDisconnectReadsAfterSlowTwitchCalls(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	oldBudget, oldRead := disconnectBudget, disconnectReadTimeout
	disconnectBudget, disconnectReadTimeout = 20*time.Second, 300*time.Millisecond
	t.Cleanup(func() { disconnectBudget, disconnectReadTimeout = oldBudget, oldRead })
	e.opts.HTTPClient = &http.Client{Transport: slowPatches{delay: 200 * time.Millisecond}}
	svc := e.newService(e.svc.jobs)
	e.fake.ExpireAccessTokens()                                                // the first PATCH refreshes the pair
	e.fake.FailNext(http.MethodGet, "/helix/eventsub/subscriptions", 503, 100) // only our rows know the ids
	if _, err := svc.Disconnect(e.ctx, e.userID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM integration_connections WHERE id = $1`, c.ID); n != 0 {
		t.Fatal("connection kept")
	}
	left := 0
	for _, s := range e.fake.Subscriptions() {
		if s.Type != eventsub.TypeAuthorizationRevoke && s.Condition.BroadcasterUserID == twitchtest.DefaultUserID {
			left++
		}
	}
	if left != 0 && e.jobs("twitch.cleanup") == 0 {
		t.Fatalf("%d subscriptions left on Twitch without a cleanup job", left)
	}
	if n := e.fake.UserTokens(twitchtest.DefaultUserID); n != 0 {
		t.Fatalf("%d live tokens after the disconnect (the stale pair was revoked)", n)
	}
}

// Follow-up 10: a setup job retried through a Twitch outage longer than verifyWait keeps its
// creation time; the subscriptions it creates afterwards still get the whole wait, and once
// verified the rewards are synced and the backfill runs.
func TestSetupAfterLongOutageWaitsForVerification(t *testing.T) {
	e := newEnv(t)
	g := newGatedCallback(t)
	e.opts.EventSubCallbackURL = g.base()
	e.svc = e.newService(e.svc.jobs)
	e.fake.SetAutoVerify(false)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	c := e.conn()
	created := e.svc.now().Add(-5 * time.Minute) // the job, created before the outage
	e.fake.FailNext(http.MethodGet, "/helix/eventsub/subscriptions", http.StatusServiceUnavailable, 1)
	if err := e.svc.setup(e.ctx, c.ID, true, created); err == nil {
		t.Fatal("setup passed while Twitch was down")
	}
	var sn errSnooze
	if err := e.svc.setup(e.ctx, c.ID, true, created); !errors.As(err, &sn) {
		t.Fatalf("after the outage: %v (status %s/%s)", err, e.conn().Status, e.conn().ErrorCode)
	}
	if got := e.conn(); got.Status == StatusError {
		t.Fatalf("marked %s right after creating the subscriptions", got.ErrorCode)
	}
	g.open()
	e.fake.Wait()
	if err := e.svc.setup(e.ctx, c.ID, true, created); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusActive || len(e.fakeRewards()) == 0 {
		t.Fatalf("status %s, %d rewards", got.Status, len(e.fakeRewards()))
	}
	if n := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards/redemptions"); n == 0 {
		t.Fatal("no backfill")
	}
}

// Follow-up 16: app_setup's verify wait compares the job's creation time (database clock)
// with the database's now: an application clock ahead of the database does not end the wait
// early.
func TestAppSetupWaitUsesTheDatabaseClock(t *testing.T) {
	e := newEnv(t)
	g := newGatedCallback(t)
	e.opts.EventSubCallbackURL = g.base()
	e.svc = e.newService(e.svc.jobs)
	if err := e.svc.AppSetup(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.fake.SetAutoVerify(false)
	e.opts.EventSubSecrets = []string{"the-new-secret-0003", testSecret}
	e.opts.Now = func() time.Time { return time.Now().Add(5 * time.Minute) } // app clock ahead
	svc := e.newService(e.svc.jobs)
	var created time.Time // as River stores it
	if err := e.pool.QueryRow(e.ctx, `SELECT now()`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	var sn errSnooze
	if err := svc.appSetup(e.ctx, created); !errors.As(err, &sn) {
		t.Fatalf("a new job gave up waiting: %v", err)
	}
}

// Follow-up 12: a channel switch that cleaned the old channel up on Twitch (grant revoked)
// but could not store the new one leaves the connection needs_reauth, not showing the
// revoked grant as working.
func TestChannelSwitchStoreFailureNeedsReauth(t *testing.T) {
	e := newEnv(t)
	e.connect()
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
		VALUES ('twitch', $1, $2, 'other')`, twitchtest.OtherUserID, e.userID); err != nil {
		t.Fatal(err)
	}
	// The store of the new channel fails (the database refuses it).
	if _, err := e.pool.Exec(e.ctx, `
		CREATE FUNCTION fail_switch() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.provider_user_id <> OLD.provider_user_id THEN RAISE EXCEPTION 'injected'; END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_switch BEFORE UPDATE ON integration_connections
			FOR EACH ROW EXECUTE FUNCTION fail_switch();`); err != nil {
		t.Fatal(err)
	}
	e.fake.SetChannelUser(twitchtest.OtherUserID)
	if u := e.connectFlow(); u.Query().Get("twitch_error") != ConnectUnavailable {
		t.Fatal(u)
	}
	got := e.conn()
	if got.Status != StatusNeedsReauth || got.ErrorCode != codeTokenRevoked || got.hasTokens() {
		t.Fatalf("status %s/%s, tokens %v", got.Status, got.ErrorCode, got.hasTokens())
	}
	if got.BroadcasterID != twitchtest.DefaultUserID {
		t.Fatalf("channel %s", got.BroadcasterID)
	}
	if n := e.fake.UserTokens(twitchtest.DefaultUserID) + e.fake.UserTokens(twitchtest.OtherUserID); n != 0 {
		t.Fatalf("%d live tokens", n)
	}
	// Reconnecting to the new channel works once the database does.
	if _, err := e.pool.Exec(e.ctx, `DROP TRIGGER fail_switch ON integration_connections`); err != nil {
		t.Fatal(err)
	}
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	if got := e.conn(); got.BroadcasterID != twitchtest.OtherUserID || !got.hasTokens() {
		t.Fatalf("after reconnect: %s, tokens %v", got.BroadcasterID, got.hasTokens())
	}
}

// slowTokens delays the token endpoint (Twitch answering the code exchange slowly).
type slowTokens struct{ delay time.Duration }

func (s slowTokens) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/token" {
		time.Sleep(s.delay)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Follow-up 13: the OAuth callback outlives the server's write timeout (slow Twitch calls, a
// channel switch's cleanup): the browser still gets the redirect.
func TestCallbackOutlivesTheWriteTimeout(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	resp := e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect?returnTo=/settings%23twitch")
	resp = e.get(b, resp.Header.Get("Location")) // the fake's consent
	cb, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	e.opts.HTTPClient = &http.Client{Transport: slowTokens{delay: 400 * time.Millisecond}}
	h := e.newService(e.svc.jobs).Handler()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Callback(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: e.userID})))
	}))
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	// The jar sends the state cookie here too (cookies ignore the port).
	req, _ := http.NewRequest(http.MethodGet, srv.URL+cb.RequestURI(), nil)
	resp, err = b.Do(req)
	if err != nil {
		t.Fatalf("no response: %v", err)
	}
	resp.Body.Close()
	if loc, _ := url.Parse(resp.Header.Get("Location")); resp.StatusCode != http.StatusSeeOther || loc.Query().Get("twitch") != "connected" {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// deleteOnPatch deletes the patched reward on the fake just before the PATCH reaches it (the
// streamer deleted it on Twitch after our listing): Twitch answers 404.
type deleteOnPatch struct {
	fake *twitchtest.Fake
	id   string
}

func (d deleteOnPatch) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPatch && r.URL.Query().Get("id") == d.id {
		_ = d.fake.DeleteReward(d.id)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Follow-up 15: on a full channel, a saved reward that a PATCH finds deleted frees its slot,
// so it is created again in the same pass instead of failing with the limit.
func TestRewardDeletedDuringSaveFreesItsSlot(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	for i := len(e.fake.Rewards(twitchtest.DefaultUserID)); i < twitchLimit; i++ {
		if _, err := e.fake.CreateForeignReward(twitchtest.DefaultUserID, "Other "+itoa(i), 10); err != nil {
			t.Fatal(err)
		}
	}
	r500 := e.fakeRewards()["Auction 500"]
	// A save changed its colour: pending, so the sync PATCHes it.
	if _, err := e.pool.Exec(e.ctx, `UPDATE twitch_rewards SET color = '#123456', state = 'pending'
		WHERE connection_id = $1 AND twitch_reward_id = $2`, c.ID, r500.ID); err != nil {
		t.Fatal(err)
	}
	e.opts.HTTPClient = &http.Client{Transport: deleteOnPatch{fake: e.fake, id: r500.ID}}
	svc := e.newService(e.svc.jobs)
	if err := svc.syncRewards(e.ctx, c.ID, syncFull|syncRecreate, time.Time{}); err != nil { // the save's pass
		t.Fatal(err)
	}
	got := byCost(e.getRewards().Rewards)[500]
	if got.State != rewardOK || got.ErrorCode != "" {
		t.Fatalf("reward 500: %s/%s", got.State, got.ErrorCode)
	}
	if r, ok := e.fakeRewards()["Auction 500"]; !ok || r.ID == r500.ID {
		t.Fatal("not created again on Twitch")
	}
}

// Follow-up 7 (review M22): the 409 of a disconnect splits its count into bids of ended
// auctions, bids in the live auction and the rest (in progress).
func TestDisconnectRefusalSplitsTheCount(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	for _, q := range []string{
		`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
			VALUES ('00000000-0000-7000-8000-0000000000a1', $1, 'twitch', 'viewer', 'viewer')`,
		`INSERT INTO auctions (id, streamer_id, name, type, status, created_at, ended_at, end_method, final_seq) VALUES
			('00000000-0000-7000-8000-0000000000e1', $1, 'old', 'games', 'ended', now(), now(), 'none', 1),
			('00000000-0000-7000-8000-0000000000e2', $1, 'now', 'games', 'live', now(), NULL, NULL, NULL)`,
	} {
		if _, err := e.pool.Exec(e.ctx, q, e.userID); err != nil {
			t.Fatal(err)
		}
	}
	add := func(n int, state, auction, wanted string) {
		for range n {
			if _, err := e.pool.Exec(e.ctx, `INSERT INTO inbox (id, streamer_id, connection_id, source, external_id,
				participant_id, amount, received_at, state, auction_id, consumed_seq, status_wanted)
				VALUES (gen_random_uuid(), $1, $2, 'twitch', gen_random_uuid()::text, '00000000-0000-7000-8000-0000000000a1',
				100, now(), $3, NULLIF($4, '')::uuid, CASE WHEN $3 = 'delivered' THEN 1 END, NULLIF($5, ''))`,
				e.userID, c.ID, state, auction, wanted); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(3, "delivered", "00000000-0000-7000-8000-0000000000e1", "")         // ended: to settle
	add(2, "delivered", "00000000-0000-7000-8000-0000000000e2", "")         // live auction
	add(1, "delivered", "00000000-0000-7000-8000-0000000000e1", "canceled") // refund being applied
	add(1, "pending", "", "")                                               // not delivered yet
	e.ingest.setOpen("", 7)
	_, err := e.svc.Disconnect(e.ctx, e.userID, false)
	var open *errUnsettled
	if !errors.As(err, &open) || open.n != 7 || open.ended != 3 || open.live != 2 || open.inProgress != 2 {
		t.Fatalf("%v %+v", err, open)
	}
}
