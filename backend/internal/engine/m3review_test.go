package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// Tests for the M2/M3 code review (docs/reviews/m3-code-review.md), track A.

// holdActor blocks the auction's actor until release is called, so commands sent meanwhile
// form one batch.
func holdActor(t *testing.T, e *Engine, id string) (a *actor, release func()) {
	t.Helper()
	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	hold, rel := make(chan struct{}), make(chan struct{})
	go func() { _ = a.query(context.Background(), func(*actor) { close(hold); <-rel }) }()
	<-hold
	return a, sync.OnceFunc(func() { close(rel) })
}

// H1 + M1: "remove without refund" on one tab and a refund of the same redemption on the
// redemptions page in one batch apply in batch order: the removal wins, the refund is
// reported in progress, and the partial skip is not counted as an internal error.
func TestSameBatchConflictingRedemptionsApplyInOrder(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	ctx := context.Background()
	id := h.create(e, "Friday", "games")
	r1, r2 := h.inboxRow(10, "one", ""), h.inboxRow(20, "two", "")
	h.deliver(e, r1)
	h.deliver(e, r2)
	internal := e.m.commands.WithLabelValues(dto.CodeInternal)
	before := counterValue(t, internal)

	a, release := holdActor(t, e, id)
	defer release()
	type answer struct {
		err error
	}
	removeDone, refundDone, refund2Done, refund3Done := make(chan answer, 1), make(chan answer, 1), make(chan answer, 1), make(chan answer, 1)
	go func() {
		_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: r1.InboxID, PaidBids: auction.PaidAccept}))
		removeDone <- answer{err}
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 1 })
	go func() {
		_, err := e.SubmitCommand(ctx, h.user, id, "refund-r1", auction.RefundCommand([]string{r1.InboxID}))
		refundDone <- answer{err}
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 2 })
	// Two refunds of the same row in one batch: the second finds its own status wanted.
	go func() {
		_, err := e.SubmitCommand(ctx, h.user, id, "refund-r2-a", auction.RefundCommand([]string{r2.InboxID}))
		refund2Done <- answer{err}
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 3 })
	go func() {
		_, err := e.SubmitCommand(ctx, h.user, id, "refund-r2-b", auction.RefundCommand([]string{r2.InboxID}))
		refund3Done <- answer{err}
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 4 })
	release()

	if got := <-removeDone; got.err != nil {
		t.Fatalf("remove: %v", got.err)
	}
	var skipped *RedemptionsSkippedError
	if got := <-refundDone; !errors.As(got.err, &skipped) {
		t.Fatalf("refund after the removal: err = %v, want RedemptionsSkippedError", got.err)
	}
	if len(skipped.Skipped) != 1 || skipped.Skipped[0] != (dto.RedemptionSkip{ID: r1.InboxID, Reason: dto.SkipInProgress}) {
		t.Fatalf("skipped = %+v, want r1 in progress", skipped.Skipped)
	}
	for i, ch := range []chan answer{refund2Done, refund3Done} {
		if got := <-ch; got.err != nil {
			t.Fatalf("refund %d of r2: %v", i+1, got.err)
		}
	}
	if row := h.inbox(r1.InboxID); str(row.Wanted) != "fulfilled" {
		t.Fatalf("r1 = %+v: the refund overrode remove-without-refund in the same batch", row)
	}
	if row := h.inbox(r2.InboxID); str(row.Wanted) != "canceled" {
		t.Fatalf("r2 = %+v", row)
	}
	if after := counterValue(t, internal); after != before {
		t.Fatalf("auc_commands_total{code=internal} went from %v to %v on a partial refund", before, after)
	}
	h.verify(e, id)
}

// M1: ErrorCode is not consulted for successes with a warning.
func TestWarningsAreNotCountedAsErrors(t *testing.T) {
	m := newEngineMetrics(nil)
	m.command(&RedemptionsSkippedError{Skipped: []dto.RedemptionSkip{{ID: "x", Reason: dto.SkipSettled}}})
	m.command(ErrStillCounted)
	if v := counterValue(t, m.commands.WithLabelValues("ok")); v != 2 {
		t.Fatalf("ok = %v, want 2", v)
	}
	if v := counterValue(t, m.commands.WithLabelValues(dto.CodeInternal)); v != 0 {
		t.Fatalf("internal = %v, want 0", v)
	}
}

// L2: removing what a Twitch cancellation left counted clears still_counted; accepting it
// instead marks it settled on Twitch (the redemption was canceled there).
func TestRemovingWhatStayedCountedClearsStillCounted(t *testing.T) {
	for _, tc := range []struct {
		paid      auction.PaidChoice
		wantError string
	}{
		{auction.PaidRefund, ""},
		{auction.PaidAccept, "settled_on_twitch"},
	} {
		t.Run(string(tc.paid), func(t *testing.T) {
			h := newHarness(t)
			e := h.engine("a")
			id := h.create(e, "Friday", "games")
			r := h.inboxRow(10, "one", "")
			h.deliver(e, r)
			if _, err := h.pool.Exec(context.Background(), `UPDATE inbox SET redemption_status = 'canceled', status_error = 'still_counted' WHERE id = $1`, r.InboxID); err != nil {
				t.Fatal(err)
			}
			h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: r.InboxID, PaidBids: tc.paid}))
			if row := h.inbox(r.InboxID); str(row.StatusError) != tc.wantError || row.Wanted != nil {
				t.Fatalf("row = %+v (status_error %q), want status_error %q", row, str(row.StatusError), tc.wantError)
			}
		})
	}
}

// L3: an id reused after its TTL moves to the end of the expiry order, so trimming to the
// cap drops the oldest entry, not the fresh one.
func TestIdemReuseAfterTTLKeepsChronologicalOrder(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := newIdem(10*time.Second, 2)
	m.put("u", "a", idemEntry{result: dto.CommandResult{Seq: 1}, at: t0})
	m.put("u", "b", idemEntry{result: dto.CommandResult{Seq: 2}, at: t0.Add(5 * time.Second)})
	m.put("u", "a", idemEntry{result: dto.CommandResult{Seq: 3}, at: t0.Add(11 * time.Second)}) // a expired: reused
	m.put("u", "c", idemEntry{result: dto.CommandResult{Seq: 4}, at: t0.Add(12 * time.Second)}) // over the cap
	now := t0.Add(12 * time.Second)
	if e, ok := m.get("u", "a", now); !ok || e.result.Seq != 3 {
		t.Fatalf("the reused id was evicted before older entries: %+v %v", e, ok)
	}
	if _, ok := m.get("u", "b", now); ok {
		t.Fatal("b should be the one trimmed")
	}
	if len(m.order) != len(m.entries) || len(m.order) != 2 {
		t.Fatalf("order %v, entries %d", m.order, len(m.entries))
	}
}

// L4: a stale expectSeq is refused before participants are resolved, so it leaves no row.
func TestStaleExpectSeqCreatesNoParticipant(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	req := cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "late_viewer", "message": "", "amount": 5})
	req.ExpectSeq = 1 // the lot.add moved the auction past it
	_, err := e.Submit(context.Background(), h.user, id, req)
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Seq != h.state(e, id).Seq {
		t.Fatalf("err = %v, want a conflict with the current seq", err)
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM participants WHERE source_user_key = 'name:late_viewer'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a stale command left %d participant rows", n)
	}
}

// M2: health is measured from when a renewal started, not from when its answer came back, so
// a slow successful renewal does not keep commands accepted past the leases' expiry.
func TestSlowRenewalCountsFromItsStart(t *testing.T) {
	h := newHarness(t)
	var (
		mu      sync.Mutex
		mode    int // 0: pass; 1: the next renewal is slow, then all fail
		slowAt  time.Time
		slowEnd = make(chan struct{})
	)
	e := h.engineHooks("inst-1", hooks{renew: func(ctx context.Context) error {
		mu.Lock()
		m := mode
		if m == 1 {
			mode, slowAt = 2, time.Now()
		}
		mu.Unlock()
		switch m {
		case 1:
			time.Sleep(900 * time.Millisecond) // succeeds, within the deadline
			close(slowEnd)
			return nil
		case 2:
			return errors.New("injected: database unreachable")
		}
		return nil
	}}, func(o *Options) { o.LeaseTTL = 1500 * time.Millisecond; o.RenewEvery = 100 * time.Millisecond })
	id := h.create(e, "Slow", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
	mu.Lock()
	mode = 1
	mu.Unlock()
	<-slowEnd
	waitUntil(t, func() bool { return !e.leaseHealthy.Load() })
	mu.Lock()
	took := time.Since(slowAt)
	mu.Unlock()
	// unhealthyAfter is 1 s: from the start that is ~1.0–1.1 s; from the answer it was ≥ 1.9 s.
	if took > 1600*time.Millisecond {
		t.Fatalf("unhealthy %v after the slow renewal started; want about unhealthyAfter (1 s)", took)
	}
}

// L1: stopping the renewer of an activation cancels a renewal in flight instead of waiting
// for its deadline (up to unhealthyAfter, 7 s with a 10 s lease).
func TestRenewWhileLoadingStopsAtOnce(t *testing.T) {
	h := newHarness(t)
	entered := make(chan struct{}, 1)
	e := h.engineHooks("inst-1", hooks{renewLoading: func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}}, func(o *Options) { o.LeaseTTL = 10 * time.Second; o.RenewEvery = 50 * time.Millisecond })
	stop := e.renewWhileLoading(context.Background(), "0193a000-0000-7000-8000-000000000001", 1)
	<-entered
	start := time.Now()
	stop()
	if took := time.Since(start); took > time.Second {
		t.Fatalf("stop took %v", took)
	}
}

// Nit: an auction whose timer ran out while nobody served it is not reported open on
// activation; its TimerEnded is the first batch.
func TestActivationAfterExpiryDoesNotSignalOpen(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Timer", "games")
	h.submit(e1, id, cmdReq(auction.CmdTimerSet, auction.SetTime{RemainingMs: 300}))
	h.submit(e1, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	dcancel()
	time.Sleep(500 * time.Millisecond)

	rec := &openRecorder{}
	e2 := h.engine("inst-2", func(o *Options) {
		o.OnAuctionOpen = func(streamerID, _ string, open bool) {
			if streamerID == h.user {
				rec.record(open)
			}
		}
	})
	h.state(e2, id) // activates
	waitFor(t, "TimerEnded after activation", func() bool { return timerEndedCount(t, h.pool, id) == 1 })
	rec.wait(t, false, "activation")
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, open := range rec.seen {
		if open {
			t.Fatalf("signals %v: an expired timer was reported open", rec.seen)
		}
	}
}

// Nit: a notifier without hooks starts no goroutine and closes at once.
func TestNotifierWithoutHooks(t *testing.T) {
	n := newNotifier(nil, nil)
	n.open("s", "a", true)
	n.redemptions("s")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := n.close(ctx); err != nil {
		t.Fatal(err)
	}
}
