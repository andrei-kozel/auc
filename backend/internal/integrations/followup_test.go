package integrations

import (
	"errors"
	"net/http"
	"testing"
	"time"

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
