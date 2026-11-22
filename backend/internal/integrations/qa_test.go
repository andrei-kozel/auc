package integrations

import "testing"

// QA-2: with Twitch unreachable the status leaves "Listening": reconnecting at once on
// "Check again" or on the first failing Twitch call, error/twitch_unavailable after 10 min.
func TestTwitchUnreachableShowsInTheStatus(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	e.fake.Server.Close() // Twitch down: connection refused

	// No user action: reconcile's per-connection pass still runs, its sync fails.
	_ = e.svc.Reconcile(e.ctx) // fails on its Twitch part; the per-connection part runs first
	if e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.rewards.apply' AND (args->>'full')::boolean`) == 0 {
		t.Fatal("reconcile skipped the connections while Twitch was down")
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err == nil {
		t.Fatal("apply succeeded with Twitch down")
	}
	if got := e.conn(); got.Status != StatusReconnecting {
		t.Fatalf("after a failing sync: %s/%s", got.Status, got.ErrorCode)
	}
	// After 10 minutes of it: error twitch_unavailable (still retried).
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET status_since = now() - interval '11 minutes' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	_ = e.svc.Reconcile(e.ctx)
	if got := e.conn(); got.Status != StatusError || got.ErrorCode != codeTwitchUnavailable {
		t.Fatalf("after 11 min: %s/%s", got.Status, got.ErrorCode)
	}
}

func TestCheckAgainShowsReconnecting(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	e.fake.Server.Close()
	if err := e.svc.Check(e.ctx, e.userID); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusReconnecting {
		t.Fatalf("after Check again: %s", got.Status)
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err == nil {
		t.Fatal("setup succeeded with Twitch down")
	}
	if got := e.conn(); got.Status != StatusReconnecting {
		t.Fatalf("after a failing setup: %s", got.Status)
	}
}

// QA-3: "Check again" and a reconnect run the setup now, not after the retry backoff of an
// earlier failing setup job.
func TestUserActionsRunSetupNow(t *testing.T) {
	e := newEnv(t)
	e.connect()
	backoff := func() {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, `UPDATE river_job SET state = 'retryable', attempt = 5, scheduled_at = now() + interval '1 hour'
			WHERE kind = 'twitch.setup'`); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func() int {
		return e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.setup' AND state IN ('available', 'retryable', 'scheduled')
			AND scheduled_at > now() + interval '1 minute'`)
	}
	backoff()
	if waiting() == 0 {
		t.Fatal("test setup: no job in backoff")
	}
	if err := e.svc.Check(e.ctx, e.userID); err != nil {
		t.Fatal(err)
	}
	if n := waiting(); n != 0 {
		t.Fatalf("Check again left %d setup jobs waiting", n)
	}
	backoff()
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	if n := waiting(); n != 0 {
		t.Fatalf("reconnect left %d setup jobs waiting", n)
	}
}
