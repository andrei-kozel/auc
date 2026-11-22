package integrations

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

func refreshCalls(f *twitchtest.Fake) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Path == "/token" && c.Body == "grant_type=refresh_token" {
			n++
		}
	}
	return n
}

// A token about to expire is refreshed once, even when two goroutines on each of two
// instances ask at the same moment.
func TestRefreshIsSerialisedAcrossInstances(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET access_expires_at = now() + interval '1 minute' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.tokens.forget(c.ID)
	second := e.newService(e.svc.jobs)
	before := refreshCalls(e.fake)

	var wg sync.WaitGroup
	tokens := make([]string, 4)
	errs := make([]error, 4)
	for i := range 4 {
		svc := e.svc
		if i%2 == 1 {
			svc = second
		}
		wg.Go(func() { tokens[i], _, errs[i] = svc.tokens.AccessToken(e.ctx, c.ID) })
	}
	wg.Wait()
	for i := range 4 {
		if errs[i] != nil || tokens[i] != tokens[0] {
			t.Fatalf("token %d = %q, %v (first %q)", i, tokens[i], errs[i], tokens[0])
		}
	}
	if n := refreshCalls(e.fake) - before; n != 1 {
		t.Fatalf("%d refresh calls", n)
	}
	// The new pair is stored sealed and valid for hours again.
	if got := e.conn(); got.AccessExpires == nil || got.AccessExpires.Sub(e.svc.now()).Hours() < 3 {
		t.Fatalf("expiry %v", got.AccessExpires)
	}
}

// Helix 401 → one refresh → the call is retried; a dead refresh token → needs_reauth.
func TestUnauthorizedRefreshesThenNeedsReauth(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	e.fake.ExpireAccessTokens()
	before := refreshCalls(e.fake)
	if _, err := e.svc.client.ForConnection(c.ID).GetCustomRewards(e.ctx, true); err != nil {
		t.Fatalf("after 401: %v", err)
	}
	if n := refreshCalls(e.fake) - before; n != 1 {
		t.Fatalf("%d refreshes", n)
	}

	e.changes = nil
	e.fake.RevokeAuthorization(twitchtest.DefaultUserID)
	_, err := e.svc.Redemptions().UpdateRedemptionStatus(e.ctx, c.ID, "reward", []string{"x"}, "canceled")
	if !errors.Is(err, twitch.ErrNeedsReauth) {
		t.Fatalf("err = %v", err)
	}
	got := e.conn()
	if got.Status != StatusNeedsReauth || got.ErrorCode != codeTokenRevoked || got.hasTokens() {
		t.Fatalf("connection = %s %s tokens=%v", got.Status, got.ErrorCode, got.hasTokens())
	}
	if len(e.changes) == 0 {
		t.Fatal("no integrations message")
	}
	// The directory reports the new status.
	dc, ok, err := e.svc.ByBroadcaster(e.ctx, twitchtest.DefaultUserID)
	if err != nil || !ok || dc.Status != StatusNeedsReauth {
		t.Fatalf("directory = %+v %v %v", dc, ok, err)
	}
	// Setup of a connection without tokens does nothing.
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
}

func TestRevocationEvents(t *testing.T) {
	e := newEnv(t)
	c := e.connect()

	// user.authorization.revoke of another client is ignored; ours → needs_reauth.
	if err := e.svc.AuthorizationRevoked(e.ctx, eventsub.RevokeEvent{ClientID: "other", UserID: twitchtest.DefaultUserID}); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusActive {
		t.Fatal("foreign client's revoke applied")
	}
	// A revoke message is not taken on its word (it may concern a grant a reconnect has
	// replaced, review H3): reconnecting, and the setup it runs now checks the grant.
	if err := e.svc.AuthorizationRevoked(e.ctx, eventsub.RevokeEvent{ClientID: e.fake.ClientID, UserID: twitchtest.DefaultUserID}); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusReconnecting || !got.hasTokens() || e.jobs("twitch.setup") != 1 {
		t.Fatalf("after revoke message: %s tokens=%v", got.Status, got.hasTokens())
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusActive || !got.hasTokens() {
		t.Fatalf("stale revoke dropped a live grant: %s", got.Status)
	}
	// Really revoked: the setup finds the grant dead → needs_reauth token_revoked.
	e.fake.RevokeAuthorization(twitchtest.DefaultUserID)
	if err := e.svc.AuthorizationRevoked(e.ctx, eventsub.RevokeEvent{ClientID: e.fake.ClientID, UserID: twitchtest.DefaultUserID}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusNeedsReauth || got.ErrorCode != codeTokenRevoked || got.hasTokens() {
		t.Fatalf("after revoke: %s %s", got.Status, got.ErrorCode)
	}
	// A late message for the tokenless connection changes nothing (no wedge, review H3).
	if err := e.svc.Revoked(e.ctx, eventsub.Subscription{ID: "gone", Status: eventsub.StatusNotificationFailures,
		Type: eventsub.TypeRedemptionAdd}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setStatus(e.ctx, c.ID, StatusReconnecting, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusNeedsReauth {
		t.Fatalf("tokenless connection moved to %s", got.Status)
	}

	// Reconnect, then a revocation with notification_failures_exceeded → reconnecting and a
	// setup with backfill; the backfill hands UNFULFILLED redemptions to ingest.
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	reward := e.fakeRewards()["Auction 500"]
	ids, err := e.fake.Burst(reward.ID, 3, "Silksong")
	if err != nil {
		t.Fatal(err)
	}
	e.fake.FailWebhooks(twitchtest.DefaultUserID)
	var subID string
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1 LIMIT 1`, c.ID).Scan(&subID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Revoked(e.ctx, eventsub.Subscription{ID: subID, Status: eventsub.StatusNotificationFailures,
		Type: eventsub.TypeRedemptionAdd, Condition: eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}}); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusReconnecting ||
		e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.setup' AND (args->>'backfill')::boolean`) != 1 {
		t.Fatal("no resubscribe scheduled")
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.conn().Status; got != StatusActive {
		t.Fatalf("status %s", got)
	}
	enabled := 0
	for _, s := range e.fake.Subscriptions() {
		if s.Condition.BroadcasterUserID == twitchtest.DefaultUserID && s.Status == eventsub.StatusEnabled {
			enabled++
		}
	}
	if enabled != 4 {
		t.Fatalf("%d subscriptions after resubscribe", enabled)
	}
	for _, id := range ids {
		if ev, ok := e.ingest.inserted[id]; !ok || ev.Reward.Cost != 500 || ev.UserInput != "Silksong" || ev.Status != "unfulfilled" {
			t.Fatalf("redemption %s not backfilled: %+v", id, ev)
		}
	}

	// A revocation of a subscription we do not know (replaced meanwhile) or on another
	// deployment's callback changes nothing.
	for _, sub := range []eventsub.Subscription{
		{ID: "00000000-0000-4000-8000-000000000009", Status: eventsub.StatusAuthorizationRevoked,
			Condition: eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}},
		{ID: subID, Status: eventsub.StatusAuthorizationRevoked, Transport: eventsub.Transport{Callback: "http://elsewhere.test/webhooks/twitch"}},
	} {
		if err := e.svc.Revoked(e.ctx, sub); err != nil {
			t.Fatal(err)
		}
		if got := e.conn(); got.Status != StatusActive || !got.hasTokens() {
			t.Fatalf("revocation of %q applied: %s", sub.ID, got.Status)
		}
	}
	// authorization_revoked revocation of ours, grant really revoked → needs_reauth.
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1 LIMIT 1`, c.ID).Scan(&subID); err != nil {
		t.Fatal(err)
	}
	e.fake.RevokeAuthorization(twitchtest.DefaultUserID)
	if err := e.svc.Revoked(e.ctx, eventsub.Subscription{ID: subID, Status: eventsub.StatusAuthorizationRevoked}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusNeedsReauth {
		t.Fatal("authorization_revoked did not need reauth")
	}
}

// Setup adopts subscriptions that already exist (409 or listed) instead of duplicating them.
func TestSetupAdoptsExistingSubscriptions(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	// Forget our rows: setup finds the four on Twitch and adopts them.
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM twitch_subscriptions`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fake.Subscriptions()); n != 4 {
		t.Fatalf("%d subscriptions on Twitch", n)
	}
	if n := e.count(`SELECT count(*) FROM twitch_subscriptions`); n != 4 {
		t.Fatalf("%d rows", n)
	}
	posts := e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions")
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions") != posts {
		t.Fatal("setup re-created existing subscriptions")
	}
	// App-wide revoke subscription: created once, then kept.
	for range 2 {
		if err := e.svc.AppSetup(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, s := range e.fake.Subscriptions() {
		if s.Type == eventsub.TypeAuthorizationRevoke && s.Condition.ClientID == e.fake.ClientID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d revoke subscriptions", n)
	}
}

// Without auto-verification and with a callback that does not answer the challenge, setup
// ends in error callback_unreachable.
func TestSetupCallbackUnreachable(t *testing.T) {
	e := newEnv(t)
	e.fake.SetAutoVerify(false) // the sink answers 204 without the challenge
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	c := e.conn()
	// The first run may find the subscriptions still pending (snooze) or already failed.
	for range 3 {
		err := e.svc.Setup(e.ctx, c.ID, false)
		var sn errSnooze
		if err != nil && !errors.As(err, &sn) {
			t.Fatal(err)
		}
		e.fake.Wait()
	}
	if got := e.conn(); got.Status != StatusError || got.ErrorCode != codeCallbackUnreachable {
		t.Fatalf("status %s %s", got.Status, got.ErrorCode)
	}
}

// Secret rotation (m3-design §5.3): with a new secret prepended, reconcile finds our
// subscriptions signed with the old one and the setups replace them — new ones first — so the
// old secret can then be dropped.
func TestSecretRotationResubscribes(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	if err := e.svc.AppSetup(e.ctx); err != nil {
		t.Fatal(err)
	}
	oldCallback := e.svc.callback
	base := e.opts.EventSubCallbackURL
	if want := base + "/"; !strings.HasPrefix(oldCallback, want) || strings.ContainsAny(oldCallback[len(want):], "/?") {
		t.Fatalf("callback %q is not %s<key id>", oldCallback, want)
	}
	// Subscriptions from before the key id moved into the path (bare base, ?k=) are ours on
	// another key id too: replaced like any older secret's.
	for _, cb := range []string{base, base + "?k=0123abcd"} {
		if _, err := e.svc.client.CreateSubscription(e.ctx, eventsub.TypeRedemptionUpdate, "1",
			eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}, cb, testSecret); err != nil {
			t.Fatal(err)
		}
	}
	for cb, want := range map[string]bool{base: true, base + "?k=1": true, base + "/abc": true, base + "/a/b": false,
		base + "x": false, "http://elsewhere.test/webhooks/twitch/abc": false} {
		if got := e.svc.ourCallback(cb); got != want {
			t.Fatalf("ourCallback(%q) = %v", cb, got)
		}
	}
	// Another deployment's subscription on the same client is never touched.
	foreign := "http://elsewhere.test/webhooks/twitch"
	if _, err := e.svc.client.CreateSubscription(e.ctx, eventsub.TypeRedemptionAdd, "1",
		eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}, foreign, "elsewhere-secret"); err != nil {
		t.Fatal(err)
	}

	e.opts.EventSubSecrets = []string{"the-new-secret-0001", testSecret}
	e.svc = e.newService(e.svc.jobs)
	if e.svc.callback == oldCallback || !e.svc.ourCallback(oldCallback) {
		t.Fatalf("callbacks %q / %q", oldCallback, e.svc.callback)
	}
	if err := e.svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.setup' AND state = 'available' AND (args->>'backfill')::boolean`); n != 1 {
		t.Fatalf("%d setup jobs", n)
	}
	if e.jobs("twitch.app_setup") == 0 {
		t.Fatal("app-wide subscription not rescheduled")
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AppSetup(e.ctx); err != nil {
		t.Fatal(err)
	}
	ours, others := 0, 0
	for _, s := range e.fake.Subscriptions() {
		switch s.Transport.Callback {
		case e.svc.callback:
			ours++
		case foreign:
			others++
		default:
			t.Fatalf("subscription left on %q: %+v", s.Transport.Callback, s)
		}
	}
	if ours != 5 || others != 1 {
		t.Fatalf("ours %d, others %d", ours, others)
	}
	if e.conn().Status != StatusActive {
		t.Fatal("not active after the rotation")
	}
	// Nothing stale is left: another reconcile schedules no setup.
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM river_job`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.resubscribeStale(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs("twitch.setup") + e.jobs("twitch.app_setup"); n != 0 {
		t.Fatalf("%d jobs after the rotation", n)
	}
}

// Only Twitch's "Invalid refresh token" drops a grant; any other /token error is ours (a
// misconfiguration) and keeps the tokens.
func TestRefreshKeepsTokensOnOtherErrors(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		e.fake.FailNext(http.MethodPost, "/token refresh_token", status, 1)
		cur, _, _ := e.svc.tokens.AccessToken(e.ctx, c.ID)
		_, err := e.svc.tokens.ForceRefresh(e.ctx, c.ID, cur)
		if err == nil || errors.Is(err, twitch.ErrNeedsReauth) {
			t.Fatalf("%d: err = %v", status, err)
		}
		if got := e.conn(); !got.hasTokens() || got.Status != StatusActive {
			t.Fatalf("%d: tokens dropped (%s)", status, got.Status)
		}
	}
	// The grant still works.
	cur, _, _ := e.svc.tokens.AccessToken(e.ctx, c.ID)
	if _, err := e.svc.tokens.ForceRefresh(e.ctx, c.ID, cur); err != nil {
		t.Fatal(err)
	}
	// A guarded needs_reauth does nothing when the row holds another grant.
	if err := e.svc.needsReauthIf(e.ctx, c.ID, codeTokenRevoked, []byte("another grant")); err != nil {
		t.Fatal(err)
	}
	if !e.conn().hasTokens() {
		t.Fatal("guarded needs_reauth dropped a newer grant")
	}
}

// cancelAfterToken cancels the caller's context once Twitch has answered a refresh: the
// rotated pair must still be stored.
type cancelAfterToken struct {
	next   http.RoundTripper
	cancel func()
}

func (c cancelAfterToken) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.next.RoundTrip(r)
	if r.URL.Path == "/token" {
		c.cancel()
	}
	return resp, err
}

func TestCancelledRefreshKeepsTheRotatedPair(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.opts.HTTPClient = &http.Client{Transport: cancelAfterToken{next: http.DefaultTransport, cancel: cancel}}
	svc := e.newService(e.svc.jobs)
	before := e.conn().RefreshToken
	cur, _, _ := svc.tokens.AccessToken(e.ctx, c.ID)
	_, _ = svc.tokens.ForceRefresh(ctx, c.ID, cur)
	if ctx.Err() == nil {
		t.Fatal("the caller's context was not cancelled")
	}
	after := e.conn()
	if bytes.Equal(after.RefreshToken, before) || !after.hasTokens() {
		t.Fatal("rotated pair lost")
	}
	// The stored pair is the live one (the fake killed the old refresh token).
	e.svc.tokens.forget(c.ID)
	cur, _, _ = e.svc.tokens.AccessToken(e.ctx, c.ID)
	if _, err := e.svc.tokens.ForceRefresh(e.ctx, c.ID, cur); err != nil {
		t.Fatalf("stored pair does not refresh: %v", err)
	}
}

// A callback that fails the challenge slowly ends the setup with error callback_unreachable
// instead of recreating subscriptions forever (review M1).
func TestSetupStopsOnSlowFailingCallback(t *testing.T) {
	e := newEnv(t)
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	c := e.conn()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	e.fake.SetAutoVerify(false)
	e.opts.EventSubCallbackURL = bad.URL + "/webhooks/twitch"
	svc := e.newService(e.svc.jobs)
	since := svc.now()
	var sn errSnooze
	if err := svc.setup(e.ctx, c.ID, false, since); !errors.As(err, &sn) {
		t.Fatalf("first run: %v", err)
	}
	e.fake.Wait() // the challenges fail
	creates := e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions")
	for range 3 { // the snoozed job runs again
		if err := svc.setup(e.ctx, c.ID, false, since); err != nil {
			t.Fatalf("rerun: %v", err)
		}
	}
	if got := e.conn(); got.Status != StatusError || got.ErrorCode != codeCallbackUnreachable {
		t.Fatalf("status %s/%s", got.Status, got.ErrorCode)
	}
	if n := e.fake.CountCalls(http.MethodPost, "/helix/eventsub/subscriptions") - creates; n != 0 {
		t.Fatalf("%d subscriptions recreated by reruns", n)
	}
	// Reconcile leaves it alone for an hour (no flapping back to reconnecting).
	if err := svc.Reconcile(e.ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusError || got.ErrorCode != codeCallbackUnreachable {
		t.Fatalf("after reconcile: %s/%s", got.Status, got.ErrorCode)
	}
	// Pending for longer than the wait: also callback_unreachable.
	e2 := newEnv(t)
	if u := e2.connectFlow(); u.Query().Get("twitch") != "connected" {
		t.Fatal(u)
	}
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { time.Sleep(2 * time.Second) }))
	defer silent.Close()
	e2.fake.SetAutoVerify(false)
	e2.opts.EventSubCallbackURL = silent.URL + "/webhooks/twitch"
	svc2 := e2.newService(e2.svc.jobs)
	// The wait runs from when the subscriptions were stored, not from the (old) job.
	old := svc2.now().Add(-3 * time.Minute)
	if err := svc2.setup(e2.ctx, e2.conn().ID, false, old); !errors.As(err, &sn) {
		t.Fatalf("just created: %v", err)
	}
	if _, err := e2.pool.Exec(e2.ctx, `UPDATE twitch_subscriptions SET created_at = created_at - interval '3 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := svc2.setup(e2.ctx, e2.conn().ID, false, old); err != nil {
		t.Fatal(err)
	}
	if got := e2.conn(); got.ErrorCode != codeCallbackUnreachable {
		t.Fatalf("pending too long: %s/%s", got.Status, got.ErrorCode)
	}
}

// Reconcile ignores non-enabled subscriptions it does not know, and checks the token
// instead of believing a listed authorization_revoked (review L2).
func TestReconcileStaleRevokedSubscription(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	unknown := eventsub.Subscription{ID: "00000000-0000-4000-8000-000000000001", Status: eventsub.StatusAuthorizationRevoked,
		Type: eventsub.TypeRedemptionAdd, Condition: eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}}
	if err := e.svc.reconcileSubscription(e.ctx, unknown); err != nil {
		t.Fatal(err)
	}
	var known string
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1 LIMIT 1`, c.ID).Scan(&known); err != nil {
		t.Fatal(err)
	}
	unknown.ID = known
	if err := e.svc.reconcileSubscription(e.ctx, unknown); err != nil {
		t.Fatal(err)
	}
	// The grant is valid: kept, and the subscription Twitch removed is made again.
	if got := e.conn(); got.Status != StatusReconnecting || !got.hasTokens() || e.jobs("twitch.setup") == 0 {
		t.Fatalf("valid grant: %s tokens=%v", got.Status, got.hasTokens())
	}
	if err := e.svc.Setup(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusActive || !got.hasTokens() {
		t.Fatalf("after setup: %s", got.Status)
	}
}
