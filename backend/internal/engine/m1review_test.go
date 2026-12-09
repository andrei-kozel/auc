package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// Tests for the M1 code review's engine findings (docs/reviews/m1-code-review.md).

// queueDeleted queues a bid by nick with msg, deletes it from the queue and returns the
// delete's seq: the bid is then only in the log (and the tail).
func (h *harness) queueDeleted(e *Engine, id, nick, msg string) int64 {
	h.t.Helper()
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": nick, "message": msg, "amount": 300}))
	st := h.state(e, id)
	bid := st.Pending[len(st.Pending)-1]
	return h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: bid.ID})).FirstSeq
}

// H3: a bid deleted before a restart comes back by undo with its nickname and message, on
// the state and in the events subscribers get.
func TestUndoAfterRestartKeepsNamesAndMessages(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Names", "games")
	del := h.queueDeleted(e1, id, "viewer_one", "keep me")

	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("inst-2")
	sub := newSink()
	stop, err := e2.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	sub.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 })

	h.submit(e2, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{del}}))
	st := h.state(e2, id)
	if len(st.Pending) != 1 || st.Pending[0].Nickname != "viewer_one" || st.Pending[0].Message != "keep me" {
		t.Fatalf("restored bid after a restart = %+v", st.Pending)
	}
	frames := sub.waitFor(t, "the undo", func(f []realtime.ServerMessage) bool { return lastSeq(f) == st.Seq })
	assertSameState(t, clientState(t, frames), st)
	h.verify(e2, id)
}

// M10: the view forgets names and messages of bids that left both the state and the tail,
// and keeps those undo may still restore.
func TestPruneViewKeepsTailBids(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.TailSize = 3; o.TailMinKeep = 3 })
	id := h.create(e, "Prune", "games")
	h.queueDeleted(e, id, "gone_soon", "bye")

	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	names := func() int {
		n := -1
		if err := a.query(context.Background(), func(a *actor) { a.pruneView(); n = len(a.view.names) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The delete is in the tail: the viewer's name stays (plus nothing else is referenced).
	if n := names(); n != 1 {
		t.Fatalf("%d names while the delete is in the tail, want 1 (the viewer)", n)
	}
	for _, name := range []string{"a", "b", "c"} { // push the delete out of the 3-event tail
		h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
	}
	if n := names(); n != 0 {
		t.Fatalf("%d names after the delete left the tail, want 0", n)
	}
}

// M10: the per-streamer caches drop entries after cacheTTL.
func TestEngineCachesAreBounded(t *testing.T) {
	e := New(nil, testLogger(), nil, Options{})
	old := time.Now().Add(-cacheTTL - time.Second)
	e.selfParticipants.Store("s/u-old", selfParticipant{id: "p1", at: old})
	e.selfParticipants.Store("s/u-new", selfParticipant{id: "p2", at: time.Now()})
	e.rules["old"] = versionedRules{version: 1, at: old}
	e.rules["new"] = versionedRules{version: 1, at: time.Now()}
	e.sweepCaches(time.Now())
	if _, ok := e.selfParticipants.Load("s/u-old"); ok {
		t.Error("an old self participant was kept")
	}
	if _, ok := e.selfParticipants.Load("s/u-new"); !ok {
		t.Error("a fresh self participant was dropped")
	}
	if _, ok := e.rules["old"]; ok || len(e.rules) != 1 {
		t.Errorf("rules after the sweep: %v", e.rules)
	}
}

// tailBids finds bids at every depth of a payload.
func TestTailBids(t *testing.T) {
	bid := func(id string) auction.Bid { return auction.Bid{ID: id, ParticipantID: "p-" + id} }
	events := []auction.Event{
		{Payload: auction.LotDeleted{Lot: auction.Lot{ID: "l", Bids: []auction.Bid{bid("1"), bid("2")}}}},
		{Payload: auction.LotsReplaced{Removed: []auction.Lot{{Bids: []auction.Bid{bid("3")}}}}},
		{Payload: auction.LotRenamed{LotID: "l", From: "a", To: "b"}},
	}
	got := map[string]bool{}
	for _, b := range tailBids(events) {
		got[b.ID] = true
	}
	if len(got) != 3 || !got["1"] || !got["2"] || !got["3"] {
		t.Fatalf("bids found: %v", got)
	}
}

// H4.2: an idempotency hit is not stored again, so it neither extends its own TTL nor holds
// back the expiry of the entries behind it.
func TestIdemHitDoesNotExtendTheTTL(t *testing.T) {
	h := newHarness(t)
	clock := &testClock{}
	e := h.engine("inst-1", func(o *Options) { o.Now = clock.now })
	id := h.create(e, "Idem TTL", "games")
	first := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})
	res := h.submit(e, id, first)
	clock.add(time.Minute)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "second"}))
	clock.add(4 * time.Minute)
	if again := h.submit(e, id, first); again != res { // a hit at +5 min
		t.Fatalf("retry within the TTL = %+v, want %+v", again, res)
	}
	clock.add(6*time.Minute + time.Second) // +11 min: both entries are past the TTL
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "third"}))
	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	n := -1
	if err := a.query(context.Background(), func(a *actor) { n = len(a.idem.entries) }); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d idempotency entries after the TTL, want 1 (the hit kept older ones alive)", n)
	}
}

// H4.1 (by design, m1-design §4.4): an error is the answer to that clientCmdId for the TTL,
// a rate limit included; the client retries with a new id.
func TestIdemRemembersErrors(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.HeavyBurst, o.HeavyEvery = 1, time.Hour })
	id := h.create(e, "Idem errors", "games")
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	limited := cmdReq(auction.CmdLotsClear, auction.ClearLots{})
	for range 2 {
		if _, err := e.Submit(context.Background(), h.user, id, limited); !errors.Is(err, ErrRateLimited) {
			t.Fatalf("clear past the budget: %v", err)
		}
	}
}

// H4.3: after a restart, retrying a command that also emitted system events (auto-extend)
// returns its whole result, not a part keyed under the system actor.
func TestRetryAfterRestartIncludesSystemEvents(t *testing.T) {
	h := newHarness(t)
	sett := settings.Defaults()
	sett.Timer.InitialMs = 10_000 // below the extension, so a new lot extends
	sett.Timer.ExtendOnNewLot = dto.ExtendRule{Enabled: true, Ms: 30_000}
	if _, err := settings.NewStore(h.pool).Put(context.Background(), h.user, sett); err != nil {
		t.Fatal(err)
	}
	e1 := h.engine("inst-1")
	id := h.create(e1, "Extend", "games")
	h.submit(e1, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	req := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "extends"})
	first := h.submit(e1, id, req)
	if first.Seq == first.FirstSeq {
		t.Fatalf("lot.add did not auto-extend: %+v", first)
	}
	var systemActor int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_events
		WHERE auction_id = $1 AND seq = $2 AND actor_id IS NULL AND client_user_id = $3`, id, first.Seq, h.user).Scan(&systemActor); err != nil || systemActor != 1 {
		t.Fatalf("the auto-extend event is not stored with its submitter (%d, %v)", systemActor, err)
	}
	e2 := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true}) // crash restart
	if again := h.submit(e2, id, req); again != first {
		t.Fatalf("retry after restart = %+v, want %+v", again, first)
	}
	if n := len(h.state(e2, id).Lots); n != 1 {
		t.Fatalf("%d lots after the retry, want 1", n)
	}
}

// M5: a queue.add retried after it reached MaxBids returns its result, not limit (the
// precheck no longer runs before the idempotency map).
func TestQueueAddRetryAtMaxBids(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Entitlements.MaxBids = 2 })
	id := h.create(e, "Max bids", "games")
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "a", "message": "", "amount": 1}))
	last := cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "b", "message": "", "amount": 1})
	res := h.submit(e, id, last)
	if again := h.submit(e, id, last); again != res {
		t.Fatalf("retry at MaxBids = %+v, want %+v", again, res)
	}
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "c", "message": "", "amount": 1})); auction.CodeOf(err) != auction.CodeLimit {
		t.Fatalf("a new queue.add past MaxBids: %v", err)
	}
}

// H5.1: while lease renewal is failing, reads and subscribes are refused too, not served
// from a state another instance may have moved past.
func TestNoStaleReadsWhileLeasesAreUnhealthy(t *testing.T) {
	h := newHarness(t)
	var failing atomic.Bool
	e := h.engineHooks("inst-1", hooks{renew: func(context.Context) error {
		if failing.Load() {
			return errors.New("injected: database unreachable")
		}
		return nil
	}}, func(o *Options) { o.LeaseTTL = 1500 * time.Millisecond; o.RenewEvery = 100 * time.Millisecond })
	id := h.create(e, "Stale", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
	failing.Store(true)
	waitUntil(t, func() bool { return !e.leaseHealthy.Load() })
	if _, err := e.State(context.Background(), h.user, id); !errors.Is(err, ErrUnavailable) {
		t.Errorf("State while unhealthy: %v", err)
	}
	if _, _, err := e.Table(context.Background(), h.user, id); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Table while unhealthy: %v", err)
	}
	if _, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, newSink()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Subscribe while unhealthy: %v", err)
	}
	failing.Store(false)
	waitUntil(t, func() bool { return e.leaseHealthy.Load() })
	h.state(e, id)
}

// H5.2: an activation whose lease was taken while it loaded does not register an actor; a
// load slower than the lease TTL keeps its lease (renewed while loading) and finishes.
func TestActivationKeepsOrLosesItsLease(t *testing.T) {
	h := newHarness(t)
	var mode atomic.Int32 // 1: slow load (inst-1); 2: the lease is stolen during the load (inst-2)
	e := h.engineHooks("inst-1", hooks{load: func() error {
		if mode.Swap(0) == 1 {
			time.Sleep(1200 * time.Millisecond) // > 2 × LeaseTTL
		}
		return nil
	}}, func(o *Options) {
		o.LeaseTTL, o.RenewEvery, o.AcquireRetry = 500*time.Millisecond, 100*time.Millisecond, time.Millisecond
	})
	id := h.create(e, "Slow", "games")
	mode.Store(1)
	if _, err := e.State(context.Background(), h.user, id); err != nil {
		t.Fatalf("State after a load longer than the lease TTL: %v", err)
	}
	if n := len(e.liveActors()); n != 1 {
		t.Fatalf("%d actors after the slow load, want 1", n)
	}
	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Drain(dctx); err != nil {
		t.Fatal(err)
	}

	e2 := h.engineHooks("inst-2", hooks{load: func() error {
		if mode.Swap(0) == 2 {
			_, err := h.pool.Exec(context.Background(), `UPDATE auction_leases
				SET owner_instance = 'thief', epoch = epoch + 1, expires_at = now() + interval '1 hour'`)
			return err
		}
		return nil
	}}, func(o *Options) { o.AcquireRetry = time.Millisecond })
	mode.Store(2)
	if _, err := e2.State(context.Background(), h.user, id); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("State after the lease was taken during the load: %v", err)
	}
	if n := len(e2.liveActors()); n != 0 {
		t.Fatalf("%d actors registered on a lost lease", n)
	}
	if _, err := h.pool.Exec(context.Background(), `UPDATE auction_leases SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	h.state(e2, id) // the thief's lease expired: the next activation works
}

// M7: a stop request wins over work queued on the control channel.
func TestStopWinsOverQueuedQueries(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Stop first", "games")
	a, release := hold(t, e, id)
	ran := make(chan struct{}, 1)
	go func() { _ = a.query(context.Background(), func(*actor) { ran <- struct{}{} }) }()
	waitUntil(t, func() bool { return len(a.ctl) == 1 })
	a.requestStop(stopDrain)
	release()
	<-a.done
	select {
	case <-ran:
		t.Fatal("a query queued before the stop ran after it")
	default:
	}
}

// M8: Drain signals live actors before it waits for activations, so a hung activation does
// not keep them from snapshotting and releasing their leases.
func TestDrainStopsActorsDespiteAHungActivation(t *testing.T) {
	h := newHarness(t)
	other := h.newStreamer("other_" + uuid.NewString()[:8])
	var hang atomic.Bool
	unblock := make(chan struct{})
	hung := make(chan struct{}) // closed once the activation is inside the hung load
	t.Cleanup(func() { close(unblock) })
	e := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true})
	e.hooks = hooks{load: func() error {
		if hang.Load() {
			close(hung)
			<-unblock
		}
		return nil
	}}
	live := h.create(e, "Live", "games")
	h.submit(e, live, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
	sum, err := e.Create(context.Background(), other, dto.CreateAuctionRequest{Name: "Hung", Type: "games"})
	if err != nil {
		t.Fatal(err)
	}
	hang.Store(true)
	go func() { _, _ = e.State(context.Background(), other, sum.ID) }()
	// Wait until the activation hangs in its load, not merely until it is registered as
	// loading: before the load it is still acquiring the lease, which honours the context, and
	// Drain's cancellation would end it at once (so there would be nothing hung to report).
	select {
	case <-hung:
	case <-time.After(5 * time.Second):
		t.Fatal("the activation never reached its load")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := e.Drain(ctx); err == nil {
		t.Fatal("Drain did not report the hung activation")
	}
	if !leaseReleased(t, h, live) {
		t.Fatal("the live actor kept its lease while Drain waited for the activation")
	}
}

// M9: a snapshot is never written into an ended auction.
func TestNoSnapshotAfterTheEnd(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Ended", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
	stale, _, err := e.st.latestSnapshot(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	stale.Seq = 2
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	var epoch int64
	if err := h.pool.QueryRow(context.Background(), `SELECT epoch FROM auction_leases WHERE auction_id = $1`, id).Scan(&epoch); err != nil {
		t.Fatal(err)
	}
	if err := e.st.writeSnapshot(context.Background(), id, "inst-1", epoch, stale); !errors.Is(err, errEnded) {
		t.Fatalf("snapshot into an ended auction: %v", err)
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_snapshots WHERE auction_id = $1`, id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d snapshots after the end (err %v), want only the final one", n, err)
	}
}

// L14: List refuses a non-positive limit instead of panicking.
func TestListLimit(t *testing.T) {
	e := New(nil, testLogger(), nil, Options{})
	for _, limit := range []int{0, -1} {
		if _, err := e.List(context.Background(), "u", "", limit); !errors.Is(err, ErrBadRequest) {
			t.Errorf("List(limit %d): %v", limit, err)
		}
	}
	if _, err := e.List(context.Background(), "u", strings.Repeat("A", 4096), 10); !errors.Is(err, ErrBadRequest) {
		t.Errorf("an oversized cursor: %v", err)
	}
}

// L14: a command batched after the one that ends the auction gets ended, not conflict.
func TestCommandAfterTheEndInOneBatch(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Batch end", "games")
	seq := h.state(e, id).Seq
	a, release := hold(t, e, id)
	endDone := make(chan error, 1)
	go func() {
		_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
		endDone <- err
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 1 })
	late := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "late"})
	late.ExpectSeq = seq
	lateDone := make(chan error, 1)
	go func() {
		_, err := e.Submit(context.Background(), h.user, id, late)
		lateDone <- err
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 2 })
	release()
	if err := <-endDone; err != nil {
		t.Fatalf("end: %v", err)
	}
	if err := <-lateDone; auction.CodeOf(err) != auction.CodeEnded {
		t.Fatalf("command after the end in the same batch: %v, want ended", err)
	}
}

// L14: when the commit that ended the auction is reported as failed but landed (a lost
// acknowledgement), the end is announced and subscribers get the final state.
func TestLostAckOfTheEnd(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	var announced []string
	e := h.engineHooks("inst-1", hooks{commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
		if err := real(ctx, b); err != nil || b.Final == nil {
			return err
		}
		return errors.New("injected: the acknowledgement was lost")
	}}, func(o *Options) {
		o.OnAuctionChange = func(_, _, status string) { mu.Lock(); announced = append(announced, status); mu.Unlock() }
	})
	id := h.create(e, "Lost ack", "games")
	sub := newSink()
	stop, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("end with a lost ack: %v", err)
	}
	sub.waitFor(t, "the final state", func(f []realtime.ServerMessage) bool {
		last := f[len(f)-1]
		return last.Type == realtime.MsgSnapshot && last.State.Auction.Status == string(auction.StatusEnded)
	})
	mu.Lock()
	defer mu.Unlock()
	if len(announced) != 2 || announced[1] != "ended" {
		t.Fatalf("announcements = %v", announced)
	}
	// A retry finds the auction ended.
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); auction.CodeOf(err) != auction.CodeEnded {
		t.Fatalf("command after the end: %v", err)
	}
}

// bigLot adds a lot with n manual bids, so deleting it writes a large event.
func (h *harness) bigLot(e *Engine, id, name string, n int) string {
	h.t.Helper()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
	lot := lotByName(h.state(e, id), name).ID
	for range n {
		h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: lot, Amount: 1}))
	}
	return lot
}

func undoCredits(t *testing.T, e *Engine, id string) int {
	t.Helper()
	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	n := -1
	// The streamer's credits (credits are per user since M4-03); none before their first command.
	if err := a.query(context.Background(), func(a *actor) {
		n = 0
		if b := a.users[a.streamerID]; b != nil {
			n = b.undoCredits
		}
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// H6: large events (lot.delete of a big lot, an undo restoring it) take the heavy budget;
// undo credits go only to accepted undos and are granted after the commit.
func TestLargeEventsAreRateLimited(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) {
		o.HeavyBurst, o.HeavyEvery = 1, time.Hour
		o.LargeEventBytes = 2048
	})
	id := h.create(e, "Large", "games")
	a := h.bigLot(e, id, "A", 20)
	b := h.bigLot(e, id, "B", 20)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "small commands stay unlimited"}))

	delA := h.submit(e, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: a}))
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("%d undo credits after a large delete, want 1", n)
	}
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: b}))
	if status, body := ErrorResponse(err); status != 429 || body.Code != "rate_limited" {
		t.Fatalf("second large delete: %d %+v", status, body)
	}
	if lotByName(h.state(e, id), "B").ID == "" {
		t.Fatal("the refused delete was applied")
	}
	// A refused undo does not spend the credit.
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{1}})); err == nil {
		t.Fatal("undo of the creation accepted")
	}
	// The large undo of the delete uses the credit (the heavy budget is spent).
	h.submit(e, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{delA.FirstSeq}}))
	if lot := lotByName(h.state(e, id), "A"); len(lot.Bids) != 20 {
		t.Fatalf("restored lot A has %d bids", len(lot.Bids))
	}
	if n := undoCredits(t, e, id); n != 0 {
		t.Fatalf("%d undo credits left, want 0", n)
	}
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: a})); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("large delete with no budget: %v", err)
	}
	h.verify(e, id)
}

// H6.3: a heavy command whose commit fails grants no undo credit.
func TestUndoCreditOnlyAfterCommit(t *testing.T) {
	h := newHarness(t)
	var failing atomic.Bool
	e := h.engineHooks("inst-1", hooks{commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
		if failing.Load() {
			return errors.New("injected: commit failed")
		}
		return real(ctx, b)
	}})
	id := h.create(e, "Credits", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "a"}))
	failing.Store(true)
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("clear with a failing commit: %v", err)
	}
	failing.Store(false)
	if n := undoCredits(t, e, id); n != 0 {
		t.Fatalf("%d undo credits after a failed clear, want 0", n)
	}
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("%d undo credits after a clear, want 1", n)
	}
}

// M12: a database failure outside the commit is 503 unavailable (retried by clients with the
// same clientCmdId), not 500 internal; data errors stay internal.
func TestDatabaseErrorsAreUnavailable(t *testing.T) {
	pool := dbtest.New(t)
	e := New(pool, testLogger(), nil, Options{InstanceID: "inst-1"})
	pool.Close()
	_, err := e.State(context.Background(), uuid.NewString(), uuid.NewString())
	if status, body := ErrorResponse(err); status != 503 || body.Code != dto.CodeUnavailable {
		t.Fatalf("State with the pool closed: %v → %d %+v", err, status, body)
	}
	for _, c := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("engine: load names: %w", &pgconn.PgError{Code: "08006"}), 503},
		{fmt.Errorf("engine: x: %w", &pgconn.PgError{Code: "57014"}), 503},
		{fmt.Errorf("engine: x: %w", &pgconn.PgError{Code: "23505"}), 500},
		{errors.New("engine: decode snapshot: unexpected end of JSON input"), 500},
	} {
		if status, _ := ErrorResponse(c.err); status != c.want {
			t.Errorf("%v → %d, want %d", c.err, status, c.want)
		}
	}
}

// H6.3: a credit spent by an undo whose commit fails is refunded.
func TestUndoCreditRefundedWhenTheCommitFails(t *testing.T) {
	h := newHarness(t)
	var failing atomic.Bool
	e := h.engineHooks("inst-1", hooks{commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
		if failing.Load() {
			return errors.New("injected: commit failed")
		}
		return real(ctx, b)
	}}, func(o *Options) { o.UndoBurst, o.UndoEvery = 1, time.Hour })
	id := h.create(e, "Refund", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "a"}))
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{})) // earns a credit
	b := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "b"}))
	h.submit(e, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{b.FirstSeq}})) // the bucket's only token
	c := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "c"}))
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("%d credits before, want 1", n)
	}
	failing.Store(true)
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{c.FirstSeq}})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("undo with a failing commit: %v", err)
	}
	failing.Store(false)
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("%d credits after the failed commit, want 1 (refunded)", n)
	}
	h.submit(e, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{c.FirstSeq}})) // uses it
	if n := undoCredits(t, e, id); n != 0 {
		t.Fatalf("%d credits after the undo, want 0", n)
	}
}
