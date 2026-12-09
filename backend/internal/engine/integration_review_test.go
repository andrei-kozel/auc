package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// Tests for the M3 engine review (M1, M2, L1, L2, N2 and the missing tests it listed).

// M1: a refund never overrides an earlier "remove without refund", never touches rows of
// another auction, and reports what it skipped.
func TestRefundDoesNotOverrideOrReachOtherAuctions(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	ctx := context.Background()
	old := h.create(e, "Old", "games")
	elsewhere := h.inboxRow(10, "o", "")
	h.deliver(e, elsewhere)
	h.submit(e, old, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: elsewhere.InboxID, PaidBids: auction.PaidAccept}))
	h.submit(e, old, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": nil}))
	if _, err := h.pool.Exec(ctx, `UPDATE inbox SET status_wanted = NULL WHERE id = $1`, elsewhere.InboxID); err != nil {
		t.Fatal(err)
	}

	id := h.create(e, "Live", "games")
	accepted, unknown, never := h.inboxRow(20, "a", ""), h.inboxRow(30, "u", ""), h.inboxRow(40, "n", "")
	h.deliver(e, accepted)
	h.deliver(e, unknown)
	h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: accepted.InboxID, PaidBids: auction.PaidAccept}))
	if _, err := h.pool.Exec(ctx, `UPDATE inbox SET redemption_status = 'unknown' WHERE id = $1`, unknown.InboxID); err != nil {
		t.Fatal(err)
	}

	_, err := e.SubmitCommand(ctx, h.user, id, "refund-x", auction.RefundCommand([]string{accepted.InboxID, elsewhere.InboxID, never.InboxID, unknown.InboxID}))
	var skipped *RedemptionsSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("err = %v, want RedemptionsSkippedError", err)
	}
	want := map[string]string{accepted.InboxID: dto.SkipInProgress, elsewhere.InboxID: dto.SkipNotFound, never.InboxID: dto.SkipNotFound}
	if len(skipped.Skipped) != len(want) {
		t.Fatalf("skipped = %+v, want %v", skipped.Skipped, want)
	}
	for _, s := range skipped.Skipped {
		if want[s.ID] != s.Reason {
			t.Fatalf("skipped = %+v, want %v", skipped.Skipped, want)
		}
	}
	if row := h.inbox(accepted.InboxID); str(row.Wanted) != "fulfilled" {
		t.Fatalf("the refund overrode remove-without-refund: %+v", row)
	}
	if row := h.inbox(elsewhere.InboxID); row.Wanted != nil {
		t.Fatalf("the refund touched a row of another auction: %+v", row)
	}
	if row := h.inbox(never.InboxID); row.Wanted != nil || row.State != "pending" {
		t.Fatalf("the refund touched an undelivered row: %+v", row)
	}
	// L2: an "unknown" Twitch status is settled like an open one, not as settled_on_twitch.
	if row := h.inbox(unknown.InboxID); str(row.Wanted) != "canceled" || row.StatusError != nil {
		t.Fatalf("unknown row = %+v", row)
	}
	if st := h.state(e, id); len(st.Pending) != 0 {
		t.Fatalf("pending = %+v", st.Pending)
	}
	// Board removals report nothing to the caller (only SubmitCommand answers with skips).
	h.verify(e, id)
}

// The commit of lot.delete / lots.clear with redemptions split across lots asks for a status
// on every inbox row, in one commit.
func TestLotRemovalsSettleEveryRedemption(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  func(a string) dto.CommandRequest
	}{
		{"lot.delete", func(a string) dto.CommandRequest {
			return cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: a, PaidBids: auction.PaidRefund})
		}},
		{"lots.clear", func(string) dto.CommandRequest {
			return cmdReq(auction.CmdLotsClear, auction.ClearLots{PaidBids: auction.PaidAccept})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			e := h.engine("a")
			id := h.create(e, "Friday", "games")
			h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 5}))
			h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
			st := h.state(e, id)
			a, b := lotByName(st, "A").ID, lotByName(st, "B").ID
			split, whole := h.inboxRow(100, "s", ""), h.inboxRow(50, "w", "")
			h.deliver(e, split)
			h.deliver(e, whole)
			h.submit(e, id, cmdReq(auction.CmdQueueSplit, auction.SplitBid{BidID: split.InboxID, Parts: []auction.SplitPart{{LotID: a, Amount: 30}, {LotID: b, Amount: 70}}}))
			h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: whole.InboxID, LotID: a}))
			h.submit(e, id, cmdReq(auction.CmdLotSetAmount, map[string]any{"lotId": a, "amount": 100})) // a negative correction in A
			res := h.submit(e, id, tc.cmd(a))
			status := "canceled"
			if tc.name == "lots.clear" {
				status = "fulfilled"
			}
			for _, in := range []auction.IncomingBid{split, whole} {
				if row := h.inbox(in.InboxID); str(row.Wanted) != status || str(row.By) != h.user {
					t.Fatalf("row %s = %+v, want %s", in.InboxID, row, status)
				}
			}
			if n := h.countEvents(id, auction.EventPaidBidsRemoved); n != 1 || res.Seq != res.FirstSeq+1 {
				t.Fatalf("%d PaidBidsRemoved, result %+v: want one command of two events", n, res)
			}
			after := h.state(e, id)
			for _, l := range after.Lots {
				for _, bid := range l.Bids {
					if bid.RedemptionID != "" {
						t.Fatalf("paid bid %s still in lot %s", bid.ID, l.Name)
					}
				}
			}
			h.verify(e, id)
		})
	}
}

// I1 under a failed commit and a lost acknowledgement: the row is consumed exactly once.
func TestDeliverExactlyOnceAcrossFailedCommits(t *testing.T) {
	h := newHarness(t)
	var mode atomic.Int32 // 1: fail before writing; 2: write, then report a failure
	e := h.engineHooks("inst-1", hooks{commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
		switch mode.Swap(0) {
		case 1:
			return errors.New("injected: connection reset")
		case 2:
			if err := real(ctx, b); err != nil {
				return err
			}
			return errors.New("injected: ack lost")
		}
		return real(ctx, b)
	}})
	id := h.create(e, "Friday", "games")
	ctx := context.Background()
	for _, m := range []int32{1, 2} {
		in := h.inboxRow(100, "v", "")
		mode.Store(m)
		if _, err := e.Deliver(ctx, h.user, conn, in); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("mode %d: err = %v, want unavailable", m, err)
		}
		r := h.deliver(e, in) // the job's retry
		wantOutcome := map[int32]DeliverOutcome{1: DeliverDelivered, 2: DeliverDuplicate}[m]
		if r.Outcome != wantOutcome {
			t.Fatalf("mode %d: retry = %+v, want %s", m, r, wantOutcome)
		}
	}
	if n := h.countEvents(id, auction.EventBidQueued); n != 2 {
		t.Fatalf("%d BidQueued, want 2", n)
	}
	h.verify(e, id)
}

// I1 on a fenced instance: the row stays pending; the new owner delivers it once.
func TestDeliverOnAFencedInstance(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Friday", "games")
	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	// Another instance takes the lease (as after a missed renewal).
	if _, err := h.pool.Exec(context.Background(), `UPDATE auction_leases SET owner_instance = 'thief', epoch = epoch + 1 WHERE auction_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	in := h.inboxRow(100, "v", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := e1.Deliver(ctx, h.user, conn, in); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("fenced: err = %v, want unavailable", err)
	}
	if row := h.inbox(in.InboxID); row.State != "pending" {
		t.Fatalf("row = %+v", row)
	}
	if _, err := h.pool.Exec(context.Background(), `UPDATE auction_leases SET expires_at = now() WHERE auction_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("inst-2")
	if r := h.deliver(e2, in); r.Outcome != DeliverDelivered {
		t.Fatalf("new owner: %+v", r)
	}
	if n := h.countEvents(id, auction.EventBidQueued); n != 1 {
		t.Fatalf("%d BidQueued", n)
	}
}

// L1: when every attempt meets an actor that reports the auction ended while a live auction
// exists, Deliver fails temporarily; it never answers noAuction (which refunds).
func TestDeliverOutOfAttemptsIsUnavailable(t *testing.T) {
	h := newHarness(t)
	var ended atomic.Bool
	e := h.engineHooks("inst-1", hooks{load: func() error {
		if ended.Load() {
			return errEnded
		}
		return nil
	}})
	h.create(e, "Friday", "games")
	ended.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := e.Deliver(ctx, h.user, conn, h.inboxRow(100, "v", ""))
	if !errors.Is(err, ErrUnavailable) || r.Outcome == DeliverNoAuction {
		t.Fatalf("deliver = %+v, %v; want ErrUnavailable", r, err)
	}
}

// openRecorder records OnAuctionOpen signals.
type openRecorder struct {
	mu   sync.Mutex
	seen []bool
}

func (o *openRecorder) record(open bool) {
	o.mu.Lock()
	o.seen = append(o.seen, open)
	o.mu.Unlock()
}

func (o *openRecorder) last() (bool, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.seen) == 0 {
		return false, false
	}
	return o.seen[len(o.seen)-1], true
}

func (o *openRecorder) wait(t *testing.T, want bool, what string) {
	t.Helper()
	waitFor(t, what, func() bool { v, ok := o.last(); return ok && v == want })
}

// M2: the reward binding follows the state after a reload (a lost acknowledgement of a start
// or of the end) and is closed when the actor stops broken.
func TestOnAuctionOpenAfterReloads(t *testing.T) {
	h := newHarness(t)
	var (
		rec      openRecorder
		lostAck  atomic.Bool
		failAll  atomic.Bool
		loadFail atomic.Bool
	)
	e := h.engineHooks("inst-1", hooks{
		commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
			if failAll.Load() {
				return errors.New("injected: database gone")
			}
			if err := real(ctx, b); err != nil {
				return err
			}
			if lostAck.Swap(false) {
				return errors.New("injected: ack lost")
			}
			return nil
		},
		load: func() error {
			if loadFail.Load() {
				return errors.New("injected: load failed")
			}
			return nil
		},
	}, func(o *Options) {
		o.OnAuctionOpen = func(streamerID, _ string, open bool) {
			if streamerID == h.user {
				rec.record(open)
			}
		}
	})
	ctx := context.Background()

	// A start whose acknowledgement is lost: the timer runs, so the binding opens.
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	rec.wait(t, false, "activation")
	lostAck.Store(true)
	if _, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("start with a lost ack: err = %v", err)
	}
	rec.wait(t, true, "open after the reload")

	// The end whose acknowledgement is lost: closed.
	lostAck.Store(true)
	if _, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": nil})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("end with a lost ack: err = %v", err)
	}
	rec.wait(t, false, "closed after the end")

	// A broken stop with the timer running: closed.
	id2 := h.create(e, "Second", "games")
	h.submit(e, id2, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	rec.wait(t, true, "open")
	failAll.Store(true)
	loadFail.Store(true)
	if _, err := e.Submit(ctx, h.user, id2, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("broken: err = %v", err)
	}
	rec.wait(t, false, "closed after a broken stop")
}

// --- notifier ------------------------------------------------------------------------------

func TestNotifierCoalescesInOrderAndDrainsOnClose(t *testing.T) {
	var (
		mu      sync.Mutex
		got     []string
		gate    = make(chan struct{})
		entered = make(chan struct{}, 1)
	)
	n := newNotifier(func(s, a string, open bool) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
		mu.Lock()
		got = append(got, s+"/"+a+map[bool]string{true: "/open", false: "/closed"}[open])
		mu.Unlock()
	}, func(s string) {
		mu.Lock()
		got = append(got, s+"/redemptions")
		mu.Unlock()
	})
	n.open("s1", "a1", true) // taken by the goroutine, which waits at the gate
	<-entered
	n.open("s2", "a2", true)
	n.open("s1", "a1", false)
	n.open("s2", "a2", false) // replaces s2's pending signal
	n.redemptions("s2")
	n.redemptions("s3")
	close(gate)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := n.close(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"s1/a1/open", "s2/a2/closed", "s2/redemptions", "s1/a1/closed", "s3/redemptions"}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	n.open("s1", "a1", true) // after close: dropped, never blocks
	if err := n.close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNotifierCloseDoesNotWaitForAHungHook(t *testing.T) {
	hang := make(chan struct{})
	defer close(hang)
	entered := make(chan struct{})
	n := newNotifier(func(string, string, bool) { close(entered); <-hang }, nil)
	n.open("s", "a", true)
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := n.close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close with a hung hook: err = %v", err)
	}
}

// A database that answers renewals slower than RenewEvery (but well within the lease) must
// not make commands unavailable. Before the fix every renewal got RenewEvery (500 ms in the
// harness) and failed, so after 1.33 s commands answered unavailable although every lease was
// valid: the cause of the TestWheelSpinRefusals flake ("submit lot.add: engine: auction
// unavailable") in full -race runs on a loaded test database.
//
// The lease is 4 s here (health budget 2.67 s), not the harness's 2 s (1.33 s). Slow renewals
// run back to back (the tick is shorter than one renewal), so two of them, 2 × 600 ms plus two
// real queries, must fit in the budget measured from the start of the earlier one. With 1.33 s
// that left about 130 ms for both queries, which a busy CI database under -race sometimes
// exceeded; the test then failed for the reason it guards against, not because of a bug.
func TestSlowRenewalsKeepLeasesHealthy(t *testing.T) {
	h := newHarness(t)
	var slow atomic.Bool
	e := h.engineHooks("inst-1", hooks{renew: func(ctx context.Context) error {
		if !slow.Load() {
			return nil
		}
		select {
		case <-time.After(600 * time.Millisecond): // > RenewEvery, < the lease's margin
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}, func(o *Options) { o.LeaseTTL = 4 * time.Second })
	id := h.create(e, "Slow DB", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	slow.Store(true)
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if !e.leaseHealthy.Load() {
			t.Fatal("slow but successful renewals marked the leases unhealthy")
		}
		h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: lotByName(h.state(e, id), "A").ID, Amount: 1}))
		time.Sleep(100 * time.Millisecond)
	}
	h.verify(e, id)
}
