package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

// startWorkers runs a River worker with the twitch queue and this package's workers and
// periodic jobs, and makes the service enqueue through it.
func (e *env) startWorkers() {
	e.t.Helper()
	w := river.NewWorkers()
	e.svc.AddWorkers(w)
	client, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{
		Logger: slog.New(slog.DiscardHandler), Queues: map[string]river.QueueConfig{QueueTwitch: {MaxWorkers: 2}},
		Workers: w, PeriodicJobs: e.svc.PeriodicJobs(), FetchCooldown: 20 * time.Millisecond, FetchPollInterval: 50 * time.Millisecond,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	if err := client.Start(ctx); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		_ = client.Stop(sctx)
		cancel()
	})
	e.svc.SetJobs(client)
	go e.svc.Run(ctx)
}

// End to end through River: connect → twitch.setup → active; the app-wide revoke
// subscription exists; a timer start reaches Twitch through SetOpen and
// twitch.rewards.apply.
func TestJobsEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.startWorkers()
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	waitFor(t, "active", func() bool { return e.conn().Status == StatusActive })
	waitFor(t, "app revoke subscription", func() bool {
		for _, s := range e.fake.Subscriptions() {
			if s.Type == eventsub.TypeAuthorizationRevoke {
				return true
			}
		}
		return false
	})
	if n := len(e.fakeRewards()); n != 4 {
		t.Fatalf("%d rewards", n)
	}
	e.svc.SetOpen(e.ctx, e.userID, true)
	start := time.Now()
	waitFor(t, "rewards unpaused", func() bool {
		for _, r := range e.fakeRewards() {
			if r.IsPaused {
				return false
			}
		}
		return true
	})
	t.Logf("timer start → redeemable on Twitch in %s", time.Since(start))

	// GET /integrations shows the connection.
	resp, err := http.Get(e.srv.URL + "/api/v1/integrations")
	if err != nil {
		t.Fatal(err)
	}
	var list dto.IntegrationList
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	it := list.Items[0]
	if !it.Connected || it.Status != StatusActive || it.Login != twitchtest.DefaultUserLogin || !it.Listening || it.ConnectedAt == nil || it.Unsettled != 0 {
		t.Fatalf("integration = %+v", it)
	}

	// Check again → setup reruns (202).
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v1/integrations/twitch/check", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("check = %d", resp.StatusCode)
	}
}

func TestValidateAndReconcile(t *testing.T) {
	e := newEnv(t)
	c := e.connect()

	// Hourly validation sets validated_at; a token with hours left is not refreshed.
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET validated_at = NULL WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	before := refreshCalls(e.fake)
	if err := e.svc.ValidateAll(e.ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.ValidatedAt == nil {
		t.Fatal("validated_at not set")
	}
	if refreshCalls(e.fake) != before {
		t.Fatal("refreshed a fresh token")
	}
	// A token with less than 75 minutes left is refreshed proactively.
	short := newEnvWith(t, twitchtest.Options{AutoVerify: true, TokenTTL: time.Hour})
	sc := short.connect()
	sBefore, sToken := refreshCalls(short.fake), sc.RefreshToken
	if err := short.svc.ValidateAll(short.ctx); err != nil {
		t.Fatal(err)
	}
	if n := refreshCalls(short.fake) - sBefore; n != 1 || bytes.Equal(short.conn().RefreshToken, sToken) {
		t.Fatalf("%d proactive refreshes", n)
	}
	// A revoked grant found by validation → needs_reauth.
	e.fake.RevokeAuthorization(twitchtest.DefaultUserID)
	e.svc.tokens.forget(c.ID)
	if err := e.svc.ValidateAll(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusNeedsReauth {
		t.Fatalf("status %s", e.conn().Status)
	}

	// Reconcile: a stale open flag with no live auction is closed; failed subscriptions
	// are acted on.
	e2 := newEnv(t)
	c2 := e2.connect()
	if _, err := e2.pool.Exec(e2.ctx, `UPDATE integration_connections SET open = true WHERE id = $1`, c2.ID); err != nil {
		t.Fatal(err)
	}
	e2.fake.FailWebhooks(twitchtest.DefaultUserID) // removed at Twitch (revoked)
	if err := e2.svc.Reconcile(e2.ctx); err != nil {
		t.Fatal(err)
	}
	if e2.conn().Open {
		t.Fatal("open not closed without a live auction")
	}
	// The subscriptions vanished from Twitch's list without a revocation reaching us:
	// reconcile's full apply runs; a setup (Check again) restores them.
	if err := e2.svc.Check(e2.ctx, e2.userID); err != nil {
		t.Fatal(err)
	}
	if err := e2.svc.Setup(e2.ctx, c2.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e2.count(`SELECT count(*) FROM twitch_subscriptions WHERE connection_id = $1 AND status = 'enabled'`, c2.ID); n != 4 {
		t.Fatalf("%d subscriptions", n)
	}
	if e2.conn().Status != StatusActive {
		t.Fatal("not active")
	}
}

// Disconnect while the connection is busy (a save or sync holds its lock) keeps everything
// and answers busy (review H1); a forced disconnect hides rewards with redemptions Twitch
// still has open, even ones our inbox never saw (H2).
func TestDisconnectBusyAndUnseenRedemptions(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	release := make(chan struct{})
	held := make(chan struct{})
	go func() {
		_, _ = e.svc.withConnLock(e.ctx, c.ID, time.Second, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	req, _ := http.NewRequest(http.MethodDelete, e.srv.URL+"/api/v1/integrations/twitch?force=true", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	close(release)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("busy disconnect: %d", resp.StatusCode)
	}
	if e.count(`SELECT count(*) FROM integration_connections`) != 1 || len(e.fake.Subscriptions()) != 4 || len(e.fakeRewards()) != 4 {
		t.Fatal("busy disconnect changed something")
	}

	r500 := e.fakeRewards()["Auction 500"]
	unseen, err := e.fake.Redeem(twitchtest.RedeemRequest{RewardID: r500.ID, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Disconnect(e.ctx, e.userID, true); err != nil {
		t.Fatal(err)
	}
	fr := e.fakeRewards()
	if len(fr) != 1 || fr["Auction 500"].IsEnabled {
		t.Fatalf("rewards after disconnect: %+v", fr)
	}
	if red, _ := e.fake.Redemption(unseen); red.Status != "UNFULFILLED" {
		t.Fatalf("unseen redemption %s", red.Status)
	}
	if len(e.fake.Subscriptions()) != 0 || e.count(`SELECT count(*) FROM integration_connections`) != 0 {
		t.Fatal("disconnect incomplete")
	}
}

// QA 2026-12-31: after a forced disconnect and a new connect, open redemptions belong to the
// new connection again, and the rewards open when the auction's timer already runs.
func TestReconnectTakesOverRedemptionsAndTheOpenAuction(t *testing.T) {
	e := newEnv(t)
	e.startWorkers()
	e.connectFlow()
	waitFor(t, "active", func() bool { return e.conn().Status == StatusActive })
	reward := e.fakeRewards()["Auction 100"]
	e.ingest.setOpen("", 1)
	e.ingest.setOpen(reward.ID, 1) // Twitch shows an open redemption: the reward is kept
	person := e.svc.opts.NewID()
	e.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '900', 'viewer')`, person, e.userID)
	add := func(external, rewardID, status string) {
		e.exec(`INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount, reward_id, received_at,
			state, reason, redemption_status, status_error)
			VALUES ($1, $2, $3, 'twitch', $4, $5, 100, $6, now(), 'dropped', 'no_auction', $7, 'needs_reauth')`,
			e.svc.opts.NewID(), e.userID, e.conn().ID, external, person, rewardID, status)
	}
	add("open", reward.ID, "unfulfilled")
	add("done", reward.ID, "fulfilled")
	add("other-channel", "reward-of-another-channel", "unfulfilled")

	req, _ := http.NewRequest(http.MethodDelete, e.srv.URL+"/api/v1/integrations/twitch?force=true", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disconnect: %d", resp.StatusCode)
	}
	e.svc.SetOpen(e.ctx, e.userID, true) // the timer runs, nothing is connected
	waitFor(t, "SetOpen written", func() bool {
		e.svc.openMu.Lock()
		defer e.svc.openMu.Unlock()
		return len(e.svc.openWant) == 0
	})
	e.connectFlow()
	waitFor(t, "active again", func() bool { return e.conn().Status == StatusActive })
	waitFor(t, "rewards unpaused", func() bool {
		for _, r := range e.fakeRewards() {
			if r.IsPaused || !r.IsEnabled {
				return false
			}
		}
		return true
	})
	var linked string
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(string_agg(external_id || coalesce(status_error, ''), ','), '') FROM inbox WHERE connection_id = $1`, e.conn().ID).Scan(&linked); err != nil || linked != "open" {
		t.Fatalf("taken over: %q, %v; want only the open one of our reward", linked, err)
	}
}
