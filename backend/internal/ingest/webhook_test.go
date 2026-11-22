package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/twitch/eventsub"
)

func TestWebhookRejectsBadRequests(t *testing.T) {
	f := newFixture(t)
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "Alice", "hi", 100, ourReward))
	now := *f.now.Load()

	if rec := f.send([]byte(strings.Repeat("x", 64<<10+1)), req{}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("65 KiB body: %d, want 413", rec.Code)
	}
	if rec := f.send(b, req{skipHeaders: true}); rec.Code != http.StatusBadRequest {
		t.Errorf("no headers: %d, want 400", rec.Code)
	}
	if rec := f.send(b, req{secret: "wrong-secret-xyz"}); rec.Code != http.StatusForbidden {
		t.Errorf("bad signature: %d, want 403", rec.Code)
	}
	if rec := f.send(b, req{at: now.Add(-11 * time.Minute)}); rec.Code != http.StatusForbidden {
		t.Errorf("11 min old: %d, want 403", rec.Code)
	}
	if rec := f.send(b, req{at: now.Add(2 * time.Minute)}); rec.Code != http.StatusForbidden {
		t.Errorf("2 min in the future: %d, want 403", rec.Code)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 0 {
		t.Fatalf("%d inbox rows after rejected requests", n)
	}
	// The second secret verifies too (rotation).
	if rec := f.send(b, req{secret: testSecret2}); rec.Code != http.StatusNoContent {
		t.Fatalf("second secret: %d %s", rec.Code, rec.Body)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 1 {
		t.Fatalf("%d inbox rows, want 1", n)
	}
	m := f.svc.m.webhooks
	if got := metricValue(m.WithLabelValues("twitch", resultStale)); got != 2 {
		t.Errorf("stale count %v, want 2", got)
	}
	if got := metricValue(m.WithLabelValues("twitch", resultBadSignature)); got != 2 {
		t.Errorf("bad_signature count %v, want 2", got)
	}
}

func TestWebhookFailureLimiter(t *testing.T) {
	f := newFixture(t)
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "Alice", "hi", 100, ourReward))
	for i := range 20 {
		if rec := f.send(b, req{secret: "wrong-secret-xyz", ip: "203.0.113.5"}); rec.Code != http.StatusForbidden {
			t.Fatalf("failure %d: %d, want 403", i+1, rec.Code)
		}
	}
	// Now even a valid request from that IP is refused for a minute; others are not.
	if rec := f.send(b, req{ip: "203.0.113.5"}); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("after 20 failures: %d, want 429 with Retry-After", rec.Code)
	}
	if rec := f.send(b, req{ip: "203.0.113.6"}); rec.Code != http.StatusNoContent {
		t.Fatalf("another IP: %d", rec.Code)
	}
	later := f.now.Load().Add(61 * time.Second)
	f.now.Store(&later)
	if rec := f.send(b, req{ip: "203.0.113.5"}); rec.Code != http.StatusNoContent {
		t.Fatalf("after a minute: %d, want 204", rec.Code)
	}
	// Successful requests never count against an IP.
	for i := range 50 {
		ev := redemption(fmt.Sprintf("ok-%d", i), "Bob", "", 100, ourReward)
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, ev), req{ip: "203.0.113.9"}); rec.Code != http.StatusNoContent {
			t.Fatalf("valid request %d: %d", i, rec.Code)
		}
	}
}

func TestWebhookChallengeIsByteExact(t *testing.T) {
	f := newFixture(t)
	challenge := "pogchamp-kappa-360noscope-vohiyo é"
	b := fmt.Appendf(nil, `{"challenge":%q,"subscription":{"id":"sub-9","status":"webhook_callback_verification_pending","type":"%s","version":"1","condition":{"broadcaster_user_id":"%s"},"transport":{"method":"webhook"}}}`,
		challenge, eventsub.TypeRedemptionAdd, broadcaster)
	for range 2 { // a resend is answered again (same message id)
		rec := f.send(b, req{msgID: "challenge-1", msgType: eventsub.MessageVerification})
		if rec.Code != 200 || rec.Body.String() != challenge || rec.Header().Get("Content-Type") != "text/plain" {
			t.Fatalf("challenge: %d %q %q", rec.Code, rec.Body, rec.Header().Get("Content-Type"))
		}
	}
	if len(f.events.verified) != 2 || f.events.verified[0] != "sub-9" {
		t.Fatalf("Verified calls = %v", f.events.verified)
	}
	if f.events.verifiedUnbounded != 0 {
		t.Fatalf("%d challenges handled without the webhook timeout (M3 review L10)", f.events.verifiedUnbounded)
	}
}

// M3 review M3: oversized bodies count against the IP like forgeries, so a flood of them is
// refused before anything is read.
func TestWebhookOversizedBodiesCountAsFailures(t *testing.T) {
	f := newFixture(t)
	big := []byte(strings.Repeat("x", 64<<10+1))
	for i := range 20 {
		if rec := f.send(big, req{ip: "203.0.113.7"}); rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized %d: %d, want 413", i+1, rec.Code)
		}
	}
	if rec := f.send(big, req{ip: "203.0.113.7"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after 20 oversized bodies: %d, want 429", rec.Code)
	}
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "Alice", "hi", 100, ourReward))
	if rec := f.send(b, req{ip: "203.0.113.8"}); rec.Code != http.StatusNoContent {
		t.Fatalf("another IP: %d", rec.Code)
	}
}

func TestWebhookDispatchesConnectionEvents(t *testing.T) {
	f := newFixture(t)
	rev := fmt.Appendf(nil, `{"subscription":{"id":"sub-1","status":"authorization_revoked","type":"%s","version":"1","condition":{"broadcaster_user_id":"%s"},"transport":{"method":"webhook"}}}`,
		eventsub.TypeRedemptionAdd, broadcaster)
	if rec := f.send(rev, req{msgType: eventsub.MessageRevocation}); rec.Code != 204 {
		t.Fatalf("revocation: %d", rec.Code)
	}
	for _, typ := range []string{eventsub.TypeRewardUpdate, eventsub.TypeRewardRemove, eventsub.TypeAuthorizationRevoke} {
		if rec := f.send(body(t, typ, map[string]any{"id": "x", "broadcaster_user_id": broadcaster}), req{}); rec.Code != 204 {
			t.Fatalf("%s: %d", typ, rec.Code)
		}
	}
	if rec := f.send(body(t, "channel.follow", map[string]any{}), req{}); rec.Code != 204 {
		t.Fatalf("unknown type: %d", rec.Code)
	}
	if strings.Join(f.events.revoked, ",") != "authorization_revoked" || strings.Join(f.events.calls, ",") != "update,remove,authrevoke" {
		t.Fatalf("events: %v %v", f.events.revoked, f.events.calls)
	}
}

func TestWebhookIgnoresForeignEventsAndDedupes(t *testing.T) {
	f := newFixture(t)
	// Another reward on the channel, and a channel nobody connected.
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, "someone-elses")), req{}); rec.Code != 204 {
		t.Fatalf("foreign reward: %d", rec.Code)
	}
	ev := redemption("r-2", "A", "", 100, ourReward)
	ev.BroadcasterUserID = "unknown-channel"
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, ev), req{}); rec.Code != 204 {
		t.Fatalf("unknown broadcaster: %d", rec.Code)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 0 {
		t.Fatalf("%d rows for foreign events", n)
	}
	// The same message id twice: the second is a duplicate (LRU).
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-3", "A", "", 100, ourReward))
	for range 2 {
		if rec := f.send(b, req{msgID: "msg-same"}); rec.Code != 204 {
			t.Fatalf("send: %d", rec.Code)
		}
	}
	if got := metricValue(f.svc.m.webhooks.WithLabelValues("twitch", resultDuplicate)); got != 1 {
		t.Fatalf("duplicates = %v", got)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 1 || f.jobsOf("inbox.deliver") != 1 {
		t.Fatalf("%d rows, %d jobs", n, f.jobsOf("inbox.deliver"))
	}
}

// I2: a database failure is a 500, so Twitch resends; nothing is acknowledged.
func TestWebhookDatabaseDownIs500(t *testing.T) {
	f := newFixture(t)
	dead, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dead.Close)
	f.svc.opts.Pool = dead
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, ourReward)), req{msgID: "m1"}); rec.Code != 500 {
		t.Fatalf("db down: %d, want 500", rec.Code)
	}
	f.dir.err = errors.New("directory down")
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, ourReward)), req{msgID: "m2"}); rec.Code != 500 {
		t.Fatalf("directory down: %d, want 500", rec.Code)
	}
	// A failed message is not remembered: its resend is processed once the database is back.
	f.svc.opts.Pool = f.pool
	f.dir.err = nil
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, ourReward)), req{msgID: "m1"}); rec.Code != 204 {
		t.Fatalf("resend: %d", rec.Code)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 1 {
		t.Fatalf("%d rows", n)
	}
}

// I1: 50 concurrent deliveries of one redemption (resends and new message ids, as from two
// instances) store one row and one delivery job.
func TestConcurrentDuplicatesStoreOneRow(t *testing.T) {
	f := newFixture(t)
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-dup", "Alice", "Silksong", 500, ourReward))
	var wg sync.WaitGroup
	codes := make([]int, 50)
	for i := range 50 {
		wg.Go(func() {
			id := fmt.Sprintf("msg-%d", i%7) // some resends, some new ids
			codes[i] = f.send(b, req{msgID: id}).Code
		})
	}
	wg.Wait()
	for i, c := range codes {
		if c != 204 {
			t.Fatalf("request %d: %d", i, c)
		}
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 1 {
		t.Fatalf("%d inbox rows, want 1", n)
	}
	if n := f.count(`SELECT count(*) FROM bid_texts`); n != 1 {
		t.Fatalf("%d bid texts, want 1", n)
	}
	if n := f.jobsOf("inbox.deliver"); n != 1 {
		t.Fatalf("%d deliver jobs, want 1", n)
	}
	if got := metricValue(f.svc.m.ingested.WithLabelValues("twitch")); got != 1 {
		t.Fatalf("ingested = %v", got)
	}
}
