package ingest

import (
	"errors"
	"testing"

	"github.com/riverqueue/river"

	"auc/backend/internal/engine"
	"auc/backend/internal/twitch/eventsub"
)

// §6.2: participant upsert, inbox row, bid_texts with a sanitised message, one job; provider
// text is never rejected (I4).
func TestInsertStoresOneRowWithSanitisedText(t *testing.T) {
	f := newFixture(t)
	conn, _, _ := f.dir.ByBroadcaster(f.ctx, broadcaster)
	ev := redemption("r-1", "Al‮ice", "  Silk\x00song\r\n\tpart 2⁦ ", 500, ourReward)
	ins, err := f.svc.Insert(f.ctx, conn, ev, []byte(`{"raw":true}`))
	if err != nil || !ins {
		t.Fatalf("insert: %v %v", ins, err)
	}
	var nick, msg, state, status string
	var amount int64
	var hasRaw bool
	if err := f.pool.QueryRow(f.ctx, `
		SELECT p.nickname, t.message, i.state, i.redemption_status, i.amount, i.raw IS NOT NULL
		  FROM inbox i JOIN participants p ON p.id = i.participant_id JOIN bid_texts t ON t.bid_id = i.id`).
		Scan(&nick, &msg, &state, &status, &amount, &hasRaw); err != nil {
		t.Fatal(err)
	}
	if nick != "Alice" || msg != "Silksong\n part 2" || state != "pending" || status != "unfulfilled" || amount != 500 || !hasRaw {
		t.Fatalf("row = %q %q %s %s %d %v", nick, msg, state, status, amount, hasRaw)
	}
	// The same viewer again: the participant is reused; the duplicate inserts nothing.
	if ins, err := f.svc.Insert(f.ctx, conn, ev, nil); err != nil || ins {
		t.Fatalf("duplicate: %v %v", ins, err)
	}
	ev2 := redemption("r-2", "Alice", "", 100, ourReward)
	ev2.UserID = ev.UserID
	if ins, err := f.svc.Insert(f.ctx, conn, ev2, nil); err != nil || !ins {
		t.Fatalf("second: %v %v", ins, err)
	}
	if n := f.count(`SELECT count(*) FROM participants`); n != 1 {
		t.Fatalf("%d participants", n)
	}
	if n := f.count(`SELECT count(*) FROM bid_texts`); n != 1 {
		t.Fatalf("an empty message stored a text: %d", n)
	}
	if n := f.jobsOf("inbox.deliver"); n != 2 {
		t.Fatalf("%d jobs", n)
	}
	// Job args carry ids only (ADR-0013).
	if n := f.count(`SELECT count(*) FROM river_job WHERE args::text ILIKE '%alice%' OR args::text ILIKE '%silk%'`); n != 0 {
		t.Fatal("job args carry personal data")
	}
	// A cost out of range is ignored (logged), not stored.
	if ins, err := f.svc.Insert(f.ctx, conn, redemption("r-3", "B", "", 0, ourReward), nil); err != nil || ins {
		t.Fatalf("cost 0: %v %v", ins, err)
	}
	// Fulfilled at once (a reward that skips the queue) is still a bid; canceled is dropped.
	ful := redemption("r-4", "C", "", 100, ourReward)
	ful.Status = eventsub.RedemptionFulfilled
	can := redemption("r-5", "D", "", 100, ourReward)
	can.Status = eventsub.RedemptionCanceled
	for _, e := range []eventsub.RedemptionEvent{ful, can} {
		if _, err := f.svc.Insert(f.ctx, conn, e, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE external_id = 'r-4' AND state = 'pending' AND redemption_status = 'fulfilled'`); n != 1 {
		t.Fatal("fulfilled redemption not pending")
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE external_id = 'r-5' AND state = 'dropped' AND reason = 'canceled'`); n != 1 {
		t.Fatal("canceled redemption not dropped")
	}
	if n := f.jobsOf("inbox.deliver"); n != 3 {
		t.Fatalf("%d jobs, want 3", n)
	}
	// OpenCount: unfulfilled rows of the connection (per reward or all).
	if n, err := f.svc.OpenCount(f.ctx, f.connID, ourReward); err != nil || n != 2 {
		t.Fatalf("OpenCount = %d, %v", n, err)
	}
	if n, _ := f.svc.OpenCount(f.ctx, f.connID, "reward-2"); n != 0 {
		t.Fatalf("OpenCount other reward = %d", n)
	}
	if n, _ := f.svc.OpenCount(f.ctx, f.connID, ""); n != 2 {
		t.Fatalf("OpenCount all = %d", n)
	}
}

func (f *fixture) insert(id string) string {
	f.t.Helper()
	conn, _, _ := f.dir.ByBroadcaster(f.ctx, broadcaster)
	if _, err := f.svc.Insert(f.ctx, conn, redemption(id, "Viewer", "Lot "+id, 300, ourReward), nil); err != nil {
		f.t.Fatal(err)
	}
	var inboxID string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM inbox WHERE external_id = $1`, id).Scan(&inboxID); err != nil {
		f.t.Fatal(err)
	}
	return inboxID
}

// After an erasure (M5-09) a later redemption of that viewer still counts, but neither its
// message nor the raw payload, which carries the name, is stored.
func TestInsertStoresNoPersonalDataOfAnErasedViewer(t *testing.T) {
	f := newFixture(t)
	conn, _, _ := f.dir.ByBroadcaster(f.ctx, broadcaster)
	raw := []byte(`{"user_name":"Alice"}`)
	if _, err := f.svc.Insert(f.ctx, conn, redemption("r-1", "Alice", "", 100, ourReward), raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE participants SET nickname = 'Anonymous', erased_at = now()`); err != nil {
		t.Fatal(err)
	}
	if ins, err := f.svc.Insert(f.ctx, conn, redemption("r-2", "Alice", "it is me, Alice", 200, ourReward), raw); err != nil || !ins {
		t.Fatalf("insert: %v %v", ins, err)
	}
	if n := f.count(`SELECT count(*) FROM inbox i JOIN participants p ON p.id = i.participant_id
		WHERE i.external_id = 'r-2' AND i.amount = 200 AND i.state = 'pending' AND i.raw IS NULL AND p.nickname = 'Anonymous'`); n != 1 {
		t.Error("the later redemption is missing, or kept its raw payload or name")
	}
	if n := f.count(`SELECT count(*) FROM bid_texts`); n != 0 {
		t.Errorf("stored %d messages of an erased viewer", n)
	}
	if n := f.jobsOf("inbox.deliver"); n != 2 {
		t.Errorf("%d deliver jobs, want 2", n)
	}
}

// §6.3 / §11: no live auction and over the cap are refunded at once (no holding).
func TestDeliverRoutesOutcomes(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		outcome engine.DeliverOutcome
		state   string
		reason  string
		wanted  string
	}{
		{engine.DeliverDelivered, "pending", "", ""}, // the engine's commit marks it delivered
		{engine.DeliverDuplicate, "pending", "", ""},
		{engine.DeliverNoAuction, "dropped", "no_auction", "canceled"},
		{engine.DeliverLimit, "dropped", "cap", "canceled"},
	} {
		f.eng.outcome = c.outcome
		id := f.insert("r-" + string(c.outcome))
		if err := f.svc.deliver(f.ctx, id); err != nil {
			t.Fatalf("%s: %v", c.outcome, err)
		}
		state, reason, _, wanted, _ := f.inbox(id)
		if state != c.state || reason != c.reason || wanted != c.wanted {
			t.Errorf("%s: %s/%s wanted %q", c.outcome, state, reason, wanted)
		}
	}
	last := f.eng.delivered[len(f.eng.delivered)-1]
	if last.Nickname != "Viewer" || last.Message != "Lot r-limit" || last.Amount != 300 || last.ExternalID != "r-limit" || last.Source != "twitch" {
		t.Fatalf("delivered = %+v", last)
	}
	if n := f.jobsOf("redemptions.apply"); n != 1 { // unique per connection while queued
		t.Fatalf("%d apply jobs, want 1", n)
	}
	if f.changes.Load() != 2 {
		t.Fatalf("redemptions messages = %d, want 2", f.changes.Load())
	}
	// A row that is no longer pending is not delivered again.
	n := len(f.eng.delivered)
	id := f.insert("r-again")
	f.exec(`UPDATE inbox SET state = 'dropped', reason = 'canceled' WHERE id = $1`, id)
	if err := f.svc.deliver(f.ctx, id); err != nil || len(f.eng.delivered) != n {
		t.Fatalf("non-pending row delivered: %v", err)
	}
	// Transient engine errors snooze the job.
	f.eng.err = engine.ErrBusy
	w := &deliverWorker{s: f.svc}
	err := w.Work(f.ctx, &river.Job[DeliverArgs]{Args: DeliverArgs{InboxID: f.insert("r-busy")}})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Fatalf("busy: %v, want a snooze", err)
	}
}

// §6.5: a cancel on Twitch drops a pending row, takes a delivered bid out of a live auction
// (inbox.cancel), and leaves ended auctions alone; a fulfil is recorded.
func TestStatusFromTwitch(t *testing.T) {
	f := newFixture(t)
	conn, _, _ := f.dir.ByBroadcaster(f.ctx, broadcaster)
	live, ended := f.addAuction(false), ""
	pending, pendingExt := f.addRow(row{state: "pending"})
	inLive, inLiveExt := f.addRow(row{auctionID: live})
	refunded, refundedExt := f.addRow(row{auctionID: live, wanted: "canceled"})
	ended = f.addAuctionEnded()
	inEnded, inEndedExt := f.addRow(row{auctionID: ended, wanted: "canceled"})
	accepted, acceptedExt := f.addRow(row{auctionID: ended})

	update := func(ext, status string) {
		ev := redemption(ext, "V", "", 100, ourReward)
		ev.Status = status
		if rec := f.send(body(t, eventsub.TypeRedemptionUpdate, ev), req{}); rec.Code != 204 {
			t.Fatalf("update %s: %d", ext, rec.Code)
		}
	}
	update(pendingExt, "canceled")
	update(inLiveExt, "canceled")
	update(refundedExt, "canceled") // our own refund coming back
	update(inEndedExt, "fulfilled") // we wanted canceled, someone accepted on Twitch
	update(acceptedExt, "fulfilled")
	update("unknown-ext", "canceled")

	for _, c := range []struct{ id, state, reason, status, wanted, err string }{
		{pending, "dropped", "canceled", "canceled", "", ""},
		{inLive, "delivered", "", "canceled", "", ""},
		{refunded, "delivered", "", "canceled", "", ""},
		{inEnded, "delivered", "", "fulfilled", "", "settled_on_twitch"},
		{accepted, "delivered", "", "fulfilled", "", ""},
	} {
		state, reason, status, wanted, se := f.inbox(c.id)
		if state != c.state || reason != c.reason || status != c.status || wanted != c.wanted || se != c.err {
			t.Errorf("row %s: %s %s %s %q %q", c.id, state, reason, status, wanted, se)
		}
	}
	// Only the bid canceled on Twitch (not our own refund) is taken out of the live auction.
	if n := f.count(`SELECT count(*) FROM river_job WHERE kind = 'inbox.cancel' AND args->>'inboxId' = $1`, inLive); n != 1 {
		t.Fatalf("cancel jobs for the live bid = %d", n)
	}
	if n := f.jobsOf("inbox.cancel"); n != 1 {
		t.Fatalf("%d cancel jobs, want 1", n)
	}
	// inbox.cancel runs the integration command; a part that stays marks still_counted.
	f.eng.integErr = engine.ErrStillCounted
	if err := f.svc.cancelBid(f.ctx, inLive); err != nil {
		t.Fatal(err)
	}
	if len(f.eng.integ) != 1 || f.eng.integ[0] != conn.ID {
		t.Fatalf("SubmitIntegration calls = %v", f.eng.integ)
	}
	if _, _, _, _, se := f.inbox(inLive); se != "still_counted" {
		t.Fatalf("status_error = %q, want still_counted", se)
	}
}

func (f *fixture) addAuctionEnded() string { return f.addAuction(true) }

// inbox.cleanup nulls raw payloads after 14 days.
func TestCleanupRaw(t *testing.T) {
	f := newFixture(t)
	old := f.insert("r-old")
	fresh := f.insert("r-new")
	f.exec(`UPDATE inbox SET raw = '{"x":1}'`)
	f.exec(`UPDATE inbox SET created_at = now() - interval '15 days' WHERE id = $1`, old)
	if n, err := f.svc.cleanupRaw(f.ctx); err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
	if f.count(`SELECT count(*) FROM inbox WHERE raw IS NULL AND id = $1`, old) != 1 ||
		f.count(`SELECT count(*) FROM inbox WHERE raw IS NOT NULL AND id = $1`, fresh) != 1 {
		t.Fatal("wrong rows cleaned")
	}
}

// inbox.recover re-enqueues a pending row whose job was lost, but not one whose job waits.
func TestRecoverReenqueuesLostJobs(t *testing.T) {
	f := newFixture(t)
	lost := f.insert("r-lost")
	waiting := f.insert("r-waiting")
	f.exec(`UPDATE inbox SET created_at = now() - interval '1 minute'`)
	f.exec(`UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE args->>'inboxId' = $1`, lost)
	if err := f.svc.recoverPending(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM river_job WHERE args->>'inboxId' = $1 AND state = 'available'`, lost); n != 1 {
		t.Fatalf("lost row has %d available jobs", n)
	}
	if n := f.count(`SELECT count(*) FROM river_job WHERE args->>'inboxId' = $1`, waiting); n != 1 {
		t.Fatalf("waiting row has %d jobs", n)
	}
	if lag := metricValue(f.svc.m.lag); lag < 50 {
		t.Fatalf("lag gauge = %v", lag)
	}
}
