package integrations

import (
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
