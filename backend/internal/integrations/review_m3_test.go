package integrations

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

// gatedCallback is an EventSub callback that answers verification challenges only once
// opened (until then a new subscription stays pending at Twitch); notifications get 204.
type gatedCallback struct {
	srv  *httptest.Server
	gate chan struct{}
	once sync.Once
}

func newGatedCallback(t *testing.T) *gatedCallback {
	t.Helper()
	g := &gatedCallback{gate: make(chan struct{})}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(eventsub.HeaderMessageType) != eventsub.MessageVerification {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		<-g.gate
		var body struct {
			Challenge string `json:"challenge"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, body.Challenge)
	}))
	t.Cleanup(func() { g.open(); g.srv.Close() })
	return g
}

func (g *gatedCallback) open() { g.once.Do(func() { close(g.gate) }) }

func (g *gatedCallback) base() string { return g.srv.URL + "/webhooks/twitch" }

// subsOn counts the default channel's subscriptions (and the enabled ones) on callback cb.
func (e *env) subsOn(cb string) (all, enabled int) {
	for _, s := range e.fake.Subscriptions() {
		if s.Transport.Callback != cb || s.Type == eventsub.TypeAuthorizationRevoke {
			continue
		}
		all++
		if s.Status == eventsub.StatusEnabled {
			enabled++
		}
	}
	return all, enabled
}

// Review H4 (I1): a secret rotation keeps the old, working subscriptions until the new ones
// are verified, and the backfill (and the reward sync) run only after that, so a redemption
// can never fall between the backfill and the new subscriptions.
func TestRotationDeletesOldSubscriptionsAndBackfillsOnlyWhenVerified(t *testing.T) {
	e := newEnv(t)
	g := newGatedCallback(t)
	e.opts.EventSubCallbackURL = g.base()
	e.svc = e.newService(e.svc.jobs)
	c := e.connect()
	oldCallback := e.svc.callback
	if all, enabled := e.subsOn(oldCallback); all != 4 || enabled != 4 {
		t.Fatalf("before: %d/%d", all, enabled)
	}
	r500 := e.fakeRewards()["Auction 500"]
	ids, err := e.fake.Burst(r500.ID, 2, "Hollow Knight")
	if err != nil {
		t.Fatal(err)
	}

	e.fake.SetAutoVerify(false)
	e.opts.EventSubSecrets = []string{"the-new-secret-0002", testSecret}
	svc := e.newService(e.svc.jobs)
	listings := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards/redemptions")
	syncs := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards")
	since := svc.now()
	for range 2 { // the snoozed job runs again while Twitch has not verified
		var sn errSnooze
		if err := svc.setup(e.ctx, c.ID, true, since); !errors.As(err, &sn) {
			t.Fatalf("pending: %v", err)
		}
		if all, enabled := e.subsOn(oldCallback); all != 4 || enabled != 4 {
			t.Fatalf("old subscriptions deleted before the new ones were verified: %d/%d", all, enabled)
		}
		if all, enabled := e.subsOn(svc.callback); all != 4 || enabled != 0 {
			t.Fatalf("new: %d/%d", all, enabled)
		}
	}
	if n := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards/redemptions") - listings; n != 0 || len(e.ingest.inserted) != 0 {
		t.Fatalf("backfill ran before verification (%d listings)", n)
	}
	if n := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards") - syncs; n != 0 {
		t.Fatalf("rewards synced %d times while pending", n)
	}

	g.open()
	e.fake.Wait()
	if err := svc.setup(e.ctx, c.ID, true, since); err != nil {
		t.Fatal(err)
	}
	if all, _ := e.subsOn(oldCallback); all != 0 {
		t.Fatalf("%d old subscriptions left", all)
	}
	if all, enabled := e.subsOn(svc.callback); all != 4 || enabled != 4 {
		t.Fatalf("new after verification: %d/%d", all, enabled)
	}
	for _, id := range ids {
		if _, ok := e.ingest.inserted[id]; !ok {
			t.Fatalf("redemption %s not backfilled", id)
		}
	}
	if got := e.conn().Status; got != StatusActive {
		t.Fatalf("status %s", got)
	}
}

// Review H4: on a first connect the rewards are created only once the subscriptions are
// verified, so nothing can be redeemed unseen.
func TestFirstSetupCreatesRewardsAfterVerification(t *testing.T) {
	e := newEnv(t)
	g := newGatedCallback(t)
	e.opts.EventSubCallbackURL = g.base()
	e.svc = e.newService(e.svc.jobs)
	e.fake.SetAutoVerify(false)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	c := e.conn()
	since := e.svc.now()
	var sn errSnooze
	if err := e.svc.setup(e.ctx, c.ID, true, since); !errors.As(err, &sn) {
		t.Fatalf("pending: %v", err)
	}
	if n := len(e.fakeRewards()); n != 0 {
		t.Fatalf("%d rewards created before the subscriptions were verified", n)
	}
	g.open()
	e.fake.Wait()
	if err := e.svc.setup(e.ctx, c.ID, true, since); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fakeRewards()); n != 4 || e.conn().Status != StatusActive {
		t.Fatalf("%d rewards, %s", n, e.conn().Status)
	}
}

// Review H4: app_setup keeps the old revoke subscription until the new one is enabled; after
// the wait it leaves it for a later run instead of looping.
func TestAppSetupRotationWaitsForVerification(t *testing.T) {
	e := newEnv(t)
	g := newGatedCallback(t)
	e.opts.EventSubCallbackURL = g.base()
	e.svc = e.newService(e.svc.jobs)
	if err := e.svc.AppSetup(e.ctx); err != nil {
		t.Fatal(err)
	}
	old := e.svc.callback
	e.fake.SetAutoVerify(false)
	e.opts.EventSubSecrets = []string{"the-new-secret-0003", testSecret}
	svc := e.newService(e.svc.jobs)
	revokes := func(cb string) (n int) {
		for _, s := range e.fake.Subscriptions() {
			if s.Type == eventsub.TypeAuthorizationRevoke && s.Transport.Callback == cb {
				n++
			}
		}
		return n
	}
	var sn errSnooze
	if err := svc.appSetup(e.ctx, svc.now()); !errors.As(err, &sn) {
		t.Fatalf("pending: %v", err)
	}
	if err := svc.appSetup(e.ctx, svc.now().Add(-3*time.Minute)); err != nil {
		t.Fatalf("pending too long: %v", err)
	}
	if revokes(old) != 1 || revokes(svc.callback) != 1 {
		t.Fatalf("old %d, new %d", revokes(old), revokes(svc.callback))
	}
	g.open()
	e.fake.Wait()
	if err := svc.AppSetup(e.ctx); err != nil {
		t.Fatal(err)
	}
	if revokes(old) != 0 || revokes(svc.callback) != 1 {
		t.Fatalf("after verification: old %d, new %d", revokes(old), revokes(svc.callback))
	}
}

// Review M14: a failed subscription from an earlier setup (its row older than the job) is
// recreated by "Check again" instead of ending it at once; times are the database's.
func TestOlderFailedSubscriptionIsRecreated(t *testing.T) {
	e := newEnv(t)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	c := e.conn()
	e.fake.SetAutoVerify(false) // the sink does not answer challenges: they fail
	var sn errSnooze
	// Pending (snooze) or already failed (error callback_unreachable).
	if err := e.svc.setup(e.ctx, c.ID, false, e.svc.now()); err != nil && !errors.As(err, &sn) {
		t.Fatalf("first run: %v", err)
	}
	e.fake.Wait()
	if _, err := e.pool.Exec(e.ctx, `UPDATE twitch_subscriptions SET created_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	posts := e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions")
	if err := e.svc.setup(e.ctx, c.ID, false, e.svc.now()); err != nil && !errors.As(err, &sn) {
		t.Fatalf("rerun: %v", err)
	}
	if n := e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions") - posts; n != 4 {
		t.Fatalf("%d subscriptions recreated", n)
	}
}

// raceRefresh answers the first refresh_token grant with Twitch's "Invalid refresh token",
// after running reconnect: the grant it refreshed is dead, but the streamer has just stored
// a new one.
type raceRefresh struct {
	next      http.RoundTripper
	reconnect func()
	once      sync.Once
}

func (r *raceRefresh) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/token" && req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(b))
		hit := false
		if strings.Contains(string(b), "grant_type=refresh_token") {
			r.once.Do(func() { hit = true })
		}
		if hit {
			r.reconnect()
			return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": {"application/json"}},
				Body:    io.NopCloser(strings.NewReader(`{"status":400,"message":"Invalid refresh token"}`)),
				Request: req}, nil
		}
	}
	return r.next.RoundTrip(req)
}

// Review H2: a job whose refresh finds the old grant dead while the streamer reconnects
// never drops the new grant (setup, the rewards apply job and a save).
func TestDeadRefreshDuringReconnectKeepsTheNewGrant(t *testing.T) {
	for _, op := range []string{"setup", "apply", "save"} {
		t.Run(op, func(t *testing.T) {
			e := newEnv(t)
			c := e.connect()
			before := e.conn().RefreshToken
			e.opts.HTTPClient = &http.Client{Transport: &raceRefresh{next: http.DefaultTransport, reconnect: func() {
				if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
					t.Errorf("reconnect: %s", u)
				}
			}}}
			svc := e.newService(e.svc.jobs)
			e.fake.ExpireAccessTokens() // the next user call answers 401 → refresh
			var err error
			switch op {
			case "setup":
				err = svc.Setup(e.ctx, c.ID, false)
			case "apply":
				err = svc.jobResult(e.ctx, svc.ApplyRewards(e.ctx, c.ID, true))
			case "save":
				cur := e.getRewards()
				err = svc.SaveRewards(e.ctx, e.userID, RewardSet{Version: cur.Version, Prefix: "Bid", InputRequired: true,
					Prompt: "lot", BindToTimer: true, Rewards: []RewardSpec{{Cost: 100, Color: "#9147FF"}}})
			}
			if err != nil {
				t.Fatal(err)
			}
			got := e.conn()
			if !got.hasTokens() || got.Status == StatusNeedsReauth || bytes.Equal(got.RefreshToken, before) {
				t.Fatalf("new grant dropped: %s tokens=%v", got.Status, got.hasTokens())
			}
		})
	}
}

// Review M10: a binding update during a Twitch outage marks the connection unavailable and
// is retried with River's backoff (an error), not snoozed forever.
func TestApplyFlagsDuringOutage(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET open = true WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.fake.FailNext(http.MethodPatch, "/helix/channel_points/custom_rewards", http.StatusServiceUnavailable, 100)
	err := e.svc.ApplyRewards(e.ctx, c.ID, false)
	var sn errSnooze
	if !errors.Is(err, twitch.ErrUnavailable) || errors.As(err, &sn) {
		t.Fatalf("err = %v", err)
	}
	if got := e.conn().Status; got != StatusReconnecting {
		t.Fatalf("status %s", got)
	}
	if jr := e.svc.jobResult(e.ctx, err); jr == nil || strings.Contains(jr.Error(), "snooze") {
		t.Fatalf("job result %v", jr)
	}
}

// failManageable fails GET custom_rewards?only_manageable_rewards=true with 503 while on.
type failManageable struct {
	next http.RoundTripper
	mu   sync.Mutex
	on   bool
	hits int
}

func (f *failManageable) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/helix/channel_points/custom_rewards" && req.URL.Query().Get("only_manageable_rewards") == "true" {
		f.mu.Lock()
		on := f.on
		f.hits++
		f.mu.Unlock()
		if on {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(`{"status":503,"message":"down"}`)), Request: req}, nil
		}
	}
	return f.next.RoundTrip(req)
}

// Review M15: adopting our rewards by title needs one manageable listing per pass, and a
// failed listing aborts the pass instead of marking our own rewards title_taken.
func TestAdoptionNeedsOneListingAndKeepsErrors(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	fm := &failManageable{next: http.DefaultTransport, on: true}
	e.opts.HTTPClient = &http.Client{Transport: fm}
	svc := e.newService(e.svc.jobs)
	// Our rows lost their Twitch ids (as after a disconnect that could not delete them).
	if _, err := e.pool.Exec(e.ctx, `UPDATE twitch_rewards SET twitch_reward_id = NULL, state = 'pending'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyRewards(e.ctx, c.ID, true); !errors.Is(err, twitch.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE error_code = 'title_taken'`); n != 0 {
		t.Fatalf("%d of our rewards marked title_taken", n)
	}
	fm.mu.Lock()
	fm.on, fm.hits = false, 0
	fm.mu.Unlock()
	if err := svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if fm.hits != 1 {
		t.Fatalf("%d manageable listings for 4 rewards", fm.hits)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE state = 'ok' AND twitch_reward_id IS NOT NULL`); n != 4 || len(e.fakeRewards()) != 4 {
		t.Fatalf("adopted %d, on Twitch %d", n, len(e.fakeRewards()))
	}
}

// Review L13: a save that gives one of our rewards a title another of ours holds on Twitch
// (and gives up in the same save) is not a collision.
func TestTitleSwapWithinOneSave(t *testing.T) {
	e := newEnv(t)
	e.connect()
	r500 := e.fakeRewards()["Auction 500"]
	if err := e.fake.EditReward(twitchtest.RewardEdit{RewardID: r500.ID, Title: ptr("Bid 100")}); err != nil {
		t.Fatal(err)
	}
	cur := e.getRewards()
	w := write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 500, Color: "#9147FF"})
	w.Prefix = "Bid"
	status, out, _ := e.putRewards(w)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	for _, r := range out.Rewards {
		if r.State == rewardRetiring {
			continue
		}
		if r.State != rewardOK {
			t.Fatalf("reward %d: %s %s", r.Cost, r.State, r.ErrorCode)
		}
	}
	fr := e.fakeRewards()
	if fr["Bid 100"].Cost != 100 || fr["Bid 500"].ID != r500.ID {
		t.Fatalf("on Twitch: %+v", fr)
	}
}

// Review L14: a reward a save finds deleted on Twitch stays pending (not missing) when the
// budget runs out, so the fallback full apply recreates it.
func TestSaveRecreatesDeletedRewardAfterTheBudget(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	r500 := e.fakeRewards()["Auction 500"]
	if err := e.fake.DeleteReward(r500.ID); err != nil {
		t.Fatal(err)
	}
	err := e.svc.syncRewards(e.ctx, c.ID, syncFull|syncRecreate, e.svc.now()) // budget already spent
	if !errors.Is(err, errRewardsRetry) {
		t.Fatalf("err = %v", err)
	}
	if got := byCost(e.getRewards().Rewards)[500]; got.State != rewardPending {
		t.Fatalf("row %s %s", got.State, got.ErrorCode)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.fakeRewards()["Auction 500"]; got.ID == "" || got.ID == r500.ID {
		t.Fatalf("not recreated: %+v", got)
	}
}

// Review L15: a retiring reward already deleted on Twitch loses its row on the flags path.
func TestRetiringRewardGoneOnTwitch(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	r500 := e.fakeRewards()["Auction 500"]
	e.ingest.setOpen(r500.ID, 1) // keeps it retiring
	cur := e.getRewards()
	if status, _, _ := e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"},
		dto.TwitchRewardSpec{Cost: 1000, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 5000, Color: "#9147FF"})); status != http.StatusOK {
		t.Fatalf("save %d", status)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE cost = 500 AND state = 'retiring'`); n != 1 {
		t.Fatal("not retiring")
	}
	if err := e.fake.DeleteReward(r500.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET open = true WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM twitch_rewards WHERE cost = 500`); n != 0 {
		t.Fatalf("%d rows left (missing instead of gone)", n)
	}
}

// Review L18: a reward.update that may predate a save being applied does not overwrite the
// saved values; the flags are still recorded.
func TestRewardUpdateKeepsAPendingSave(t *testing.T) {
	e := newEnv(t)
	e.connect()
	r500 := e.fakeRewards()["Auction 500"]
	if _, err := e.pool.Exec(e.ctx, `UPDATE twitch_rewards SET state = 'pending', color = '#00FF00' WHERE twitch_reward_id = $1`, r500.ID); err != nil {
		t.Fatal(err)
	}
	ev := eventsub.RewardEvent{ID: r500.ID, BroadcasterUserID: twitchtest.DefaultUserID, Title: "Old title", Cost: 501,
		BackgroundColor: "#9147FF", IsEnabled: true, IsPaused: false}
	if err := e.svc.RewardUpdated(e.ctx, ev); err != nil {
		t.Fatal(err)
	}
	got := byCost(e.getRewards().Rewards)[500]
	if got.Color != "#00FF00" || got.Title != "Auction 500" || got.Paused {
		t.Fatalf("pending save overwritten: %+v", got)
	}
}
