package ingest

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/integrations"
	"auc/backend/internal/twitch"
)

// Tests for the M2/M3 code review (docs/reviews/m3-code-review.md), track A.

// M6: what Twitch changed is written before the omitted ids are read, so a failing read
// loses nothing; a read that fails for good settles like the same failure of an update.
func TestApplyKeepsProgressWhenTheReadFails(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantErr    bool   // apply returns an error (the worker snoozes / retries)
		omittedErr string // status_error of the omitted row
		omittedWnt string // its status_wanted afterwards
	}{
		{"unavailable", twitch.ErrUnavailable, true, "", "canceled"},
		{"not manageable", twitch.ErrNotManageable, false, errNotManageable, ""},
		{"needs reauth", twitch.ErrNeedsReauth, false, errNeedsReauth, "canceled"},
		{"rejected", &twitch.Rejected{Status: http.StatusBadRequest, Message: "no"}, false, errRejected, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ended := f.addAuction(true)
			open, ext := f.addRow(row{auctionID: ended, wanted: "canceled"})
			f.twitch.add(ext, ourReward, "unfulfilled")
			elsewhere, ext2 := f.addRow(row{auctionID: ended, wanted: "canceled"})
			f.twitch.add(ext2, ourReward, "fulfilled") // omitted by the update: re-read
			f.twitch.getErr = tc.err
			err := f.svc.apply(f.ctx, f.connID)
			if (err != nil) != tc.wantErr {
				t.Fatalf("apply: %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, tc.err) {
				t.Fatalf("apply: %v, want %v", err, tc.err)
			}
			if _, _, st, w, se := f.inbox(open); st != "canceled" || w != "" || se != "" {
				t.Fatalf("changed row: %s %q %q: progress lost", st, w, se)
			}
			if _, _, st, w, se := f.inbox(elsewhere); st != "unfulfilled" || w != tc.omittedWnt || se != tc.omittedErr {
				t.Fatalf("omitted row: %s %q %q, want wanted %q, error %q", st, w, se, tc.omittedWnt, tc.omittedErr)
			}
		})
	}
}

// M6: the re-read after a 404 handles the same errors (here: not manageable).
func TestApplyNotFoundReadErrors(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	id, ext := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.twitch.add(ext, ourReward, "unfulfilled")
	f.twitch.failNext = twitch.ErrNotFound
	f.twitch.getErr = twitch.ErrNotManageable
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(id); st != "unfulfilled" || w != "" || se != errNotManageable {
		t.Fatalf("row: %s %q %q", st, w, se)
	}
}

// M7: a connection without tokens (needs_reauth) gets no apply job from the sweep; its rows
// are marked needs_reauth once and keep their wanted status for the reconnect.
func TestSweepSkipsConnectionsWithoutTokens(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	id, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.exec(`UPDATE integration_connections SET access_token = NULL, refresh_token = NULL, status = 'needs_reauth' WHERE id = $1`, f.connID)
	metric := f.svc.m.updates.WithLabelValues("canceled", "needs_reauth")
	before := f.changes.Load()
	for range 3 {
		if err := f.svc.sweep(f.ctx, ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.jobsOf("redemptions.apply"); n != 0 {
		t.Fatalf("%d apply jobs for a connection without tokens", n)
	}
	if _, _, st, w, se := f.inbox(id); st != "unfulfilled" || w != "canceled" || se != errNeedsReauth {
		t.Fatalf("row: %s %q %q", st, w, se)
	}
	if v := metricValue(metric); v != 1 {
		t.Fatalf("needs_reauth counted %v times over three sweeps, want once", v)
	}
	if got := f.changes.Load() - before; got != 1 {
		t.Fatalf("%d redemptions messages over three sweeps, want one", got)
	}
	// Reconnected: the next sweep enqueues the job again.
	f.exec(`UPDATE integration_connections SET access_token = '\x01', refresh_token = '\x01', status = 'active' WHERE id = $1`, f.connID)
	if err := f.svc.sweep(f.ctx, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.jobsOf("redemptions.apply"); n != 1 {
		t.Fatalf("%d apply jobs after the reconnect, want 1", n)
	}
}

// Nit: the periodic sweep tells the streamer whose orphaned rows it ended.
func TestPeriodicSweepTellsAboutOrphans(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	orphan, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.exec(`UPDATE inbox SET connection_id = NULL WHERE id = $1`, orphan)
	before := f.changes.Load()
	if err := f.svc.sweep(f.ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, w, se := f.inbox(orphan); w != "" || se != errNeedsReauth {
		t.Fatalf("orphan: %q %q", w, se)
	}
	if f.changes.Load() == before {
		t.Fatal("no redemptions message for the orphaned rows")
	}
}

// L11: a redemption for a connection deleted after the lookup (a disconnect racing the event)
// is ignored like one for a channel nobody connected: not stored, not counted as an
// unstorable payment.
func TestInsertForADeletedConnectionIsIgnored(t *testing.T) {
	f := newFixture(t)
	conn := integrations.Connection{ID: f.connID, StreamerID: f.streamer, BroadcasterID: broadcaster, Status: "active", Listening: true}
	f.exec(`DELETE FROM integration_connections WHERE id = $1`, f.connID)
	inserted, err := f.svc.Insert(f.ctx, conn, redemption("r-gone", "A", "x", 100, ourReward), nil)
	if err != nil || inserted {
		t.Fatalf("insert = %v, %v; want ignored", inserted, err)
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE external_id = 'r-gone'`); n != 0 {
		t.Fatalf("%d rows", n)
	}
	if got := metricValue(f.svc.m.unstorable.WithLabelValues("twitch")); got != 0 {
		t.Fatalf("unstorable = %v", got)
	}
}

// L6: both statuses of a settle are written in one transaction.
func TestSettleIsAtomic(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	ended := f.addAuction(true)
	first, _ := f.addRow(row{auctionID: ended})
	f.addRow(row{auctionID: ended})
	f.eng.groups = map[string]auction.SettleFlags{first: {First: true}}
	// A trigger refuses the refund write: the accept of the same request must roll back.
	f.exec(`CREATE FUNCTION refuse_cancel() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.status_wanted = 'canceled' THEN RAISE EXCEPTION 'injected'; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER refuse_cancel BEFORE UPDATE ON inbox FOR EACH ROW EXECUTE FUNCTION refuse_cancel()`)
	code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, map[string]string{"mode": "refundAllExceptFirst"}, nil)
	if code < 500 {
		t.Fatalf("settle with a failing refund write: %d, want 5xx", code)
	}
	if _, _, _, w, _ := f.inbox(first); w != "" {
		t.Fatalf("the accept of a failed settle was committed: wanted %q", w)
	}
}

// L9: one slow auction does not use up inbox.recover's budget for the other rows: each
// inline delivery has its own bound.
func TestRecoverBoundsEachInlineDelivery(t *testing.T) {
	f := newFixture(t)
	old := recoverPerRow
	recoverPerRow = 200 * time.Millisecond
	t.Cleanup(func() { recoverPerRow = old })
	stuck := f.insert("r-stuck")
	f.insert("r-fine")
	f.exec(`UPDATE inbox SET created_at = now() - interval '1 minute' WHERE id = $1`, stuck)
	f.exec(`UPDATE inbox SET created_at = now() - interval '50 seconds' WHERE id <> $1`, stuck) // after stuck
	f.eng.deliverHook = func(ctx context.Context, in auction.IncomingBid) error {
		if in.InboxID == stuck {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	start := time.Now()
	if err := f.svc.recoverPending(f.ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("recover took %v", took)
	}
	f.eng.mu.Lock()
	defer f.eng.mu.Unlock()
	if len(f.eng.delivered) != 1 || f.eng.delivered[0].ExternalID != "r-fine" {
		t.Fatalf("delivered = %+v, want the row after the stuck one", f.eng.delivered)
	}
}

// Nit: dropping a row whose redemption is already settled on Twitch wants nothing, so it
// enqueues no redemptions.apply; an open one is refunded as before.
func TestDropEnqueuesApplyOnlyWhenSomethingIsWanted(t *testing.T) {
	f := newFixture(t)
	f.eng.outcome = engine.DeliverNoAuction
	settled := f.insert("r-settled")
	f.exec(`UPDATE inbox SET redemption_status = 'fulfilled' WHERE id = $1`, settled)
	if err := f.svc.deliver(f.ctx, settled); err != nil {
		t.Fatal(err)
	}
	if st, reason, _, w, _ := f.inbox(settled); st != "dropped" || reason != "no_auction" || w != "" {
		t.Fatalf("settled row: %s %s %q", st, reason, w)
	}
	if n := f.jobsOf("redemptions.apply"); n != 0 {
		t.Fatalf("%d apply jobs for a row with nothing wanted", n)
	}
	open := f.insert("r-open")
	if err := f.svc.deliver(f.ctx, open); err != nil {
		t.Fatal(err)
	}
	if _, _, _, w, _ := f.inbox(open); w != "canceled" {
		t.Fatalf("open row wanted %q", w)
	}
	if n := f.jobsOf("redemptions.apply"); n != 1 {
		t.Fatalf("%d apply jobs, want 1", n)
	}
}

// Test gap: the redemptions routes never reach another streamer's rows or auctions.
func TestRedemptionRoutesAreScopedToTheUser(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	ended := f.addAuction(true)
	victimRow, _ := f.addRow(row{auctionID: ended})
	owner := f.streamer
	f.streamer = f.addStreamer() // the attacker; f.do calls as f.streamer
	defer func() { f.streamer = owner }()

	if code := f.do("GET", "/api/v1/auctions/"+ended+"/redemptions", h.Preview, nil, nil); code != http.StatusNotFound {
		t.Fatalf("preview of another streamer's auction: %d, want 404", code)
	}
	if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, map[string]string{"mode": "refundAll"}, nil); code != http.StatusNotFound {
		t.Fatalf("settle of another streamer's auction: %d, want 404", code)
	}
	for _, action := range []string{"accept", "refund"} {
		var res dto.RedemptionActionResult
		if code := f.do("POST", "/api/v1/redemptions/actions", h.Actions, dto.RedemptionAction{Action: action, IDs: []string{victimRow}}, &res); code != 200 {
			t.Fatalf("%s: %d", action, code)
		}
		if res.Accepted+res.Refunded != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != dto.SkipNotFound {
			t.Fatalf("%s of another streamer's row: %+v", action, res)
		}
	}
	var list dto.RedemptionList
	if code := f.do("GET", "/api/v1/redemptions", h.List, nil, &list); code != 200 {
		t.Fatalf("list: %d", code)
	}
	if len(list.Items) != 0 {
		t.Fatalf("list shows another streamer's rows: %+v", list.Items)
	}
	if _, _, _, w, _ := f.inbox(victimRow); w != "" {
		t.Fatalf("another streamer changed the row: wanted %q", w)
	}
}

// M4 test gap: verified requests are bounded per broadcaster (burst, then the rate), each
// broadcaster on its own.
func TestWebhookBroadcasterLimit(t *testing.T) {
	h := NewWebhook(WebhookOptions{})
	now := time.Unix(1_000, 0)
	for i := range broadcasterBurst {
		if !h.allowBroadcaster("b1", now) {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	if h.allowBroadcaster("b1", now) {
		t.Fatal("over the burst allowed")
	}
	if !h.allowBroadcaster("b2", now) {
		t.Fatal("another broadcaster shares the bucket")
	}
	if !h.allowBroadcaster("b1", now.Add(time.Second/broadcasterRate)) {
		t.Fatal("no token after one period")
	}
}
