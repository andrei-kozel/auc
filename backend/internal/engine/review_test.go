package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// Tests for the platform review findings (2–12) and the missing scenarios it listed.

// hold blocks the actor in a query until the returned release is called.
func hold(t *testing.T, e *Engine, id string) (*actor, func()) {
	t.Helper()
	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	go func() { _ = a.query(context.Background(), func(*actor) { close(held); <-release }) }()
	<-held
	var once sync.Once
	return a, func() { once.Do(func() { close(release) }) }
}

func subCount(t *testing.T, a *actor) int {
	t.Helper()
	n := -1
	if err := a.query(context.Background(), func(a *actor) { n = len(a.subs) }); err != nil {
		t.Fatal(err)
	}
	return n
}

func leaseReleased(t *testing.T, h *harness, id string) bool {
	t.Helper()
	var released bool
	if err := h.pool.QueryRow(context.Background(), `SELECT expires_at <= now() FROM auction_leases WHERE auction_id = $1`, id).Scan(&released); err != nil {
		t.Fatal(err)
	}
	return released
}

// Finding 2: a Subscribe whose query times out must not leave a subscription behind.
func TestSubscribeTimeoutLeavesNoSubscription(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Timeout", "games")
	a, release := hold(t, e, id)

	s := newSink()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, s); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("subscribe while the actor is held: %v", err)
	}
	release()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "after"}))
	if n := subCount(t, a); n != 0 {
		t.Fatalf("%d subscriptions after a timed-out Subscribe", n)
	}
	if f := s.all(); len(f) != 0 {
		t.Fatalf("a timed-out subscriber received frames: %+v", f)
	}

	// cancel works, also when its message to the actor is dropped (ctl full): the actor
	// prunes the cancelled subscription itself.
	s2 := newSink()
	cancelSub, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, s2)
	if err != nil {
		t.Fatal(err)
	}
	cancelSub()
	cancelSub() // idempotent
	waitUntil(t, func() bool { return subCount(t, a) == 0 })
}

// Findings 2 and the idle-unload test: an actor unloads when idle, even if a subscription's
// cancel never reached it, writing a snapshot and releasing the lease first.
func TestIdleUnload(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.IdleAfter = 300 * time.Millisecond; o.IdleCheck = 50 * time.Millisecond })
	id := h.create(e, "Idle", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "kept", Amount: 10}))
	want := h.state(e, id)

	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	ghost := &subscription{s: newSink()}
	if err := a.query(context.Background(), func(a *actor) { a.subs[ghost] = struct{}{} }); err != nil {
		t.Fatal(err)
	}
	ghost.cancelled.Store(true) // cancelled, but the actor was never told

	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("idle actor did not unload")
	}
	if len(e.liveActors()) != 0 || !leaseReleased(t, h, id) {
		t.Fatal("unloaded actor is still registered or holds its lease")
	}
	var snap int64
	if err := h.pool.QueryRow(context.Background(), `SELECT max(seq) FROM auction_snapshots WHERE auction_id = $1`, id).Scan(&snap); err != nil {
		t.Fatal(err)
	}
	if snap != want.Seq {
		t.Fatalf("snapshot at %d after unload, want %d", snap, want.Seq)
	}
	// The next command activates it again with the same state.
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "after unload"}))
	if st := h.state(e, id); len(st.Lots) != 2 || st.Seq != want.Seq+1 {
		t.Fatalf("state after reactivation: seq %d, %d lots", st.Seq, len(st.Lots))
	}
}

// Finding 3: a failed commit reloads; a commit that landed although it reported an error
// reaches subscribers as a snapshot, and a retry returns the original result.
func TestCommitFailureReloads(t *testing.T) {
	h := newHarness(t)
	var mode atomic.Int32 // 0 = normal, 1 = fail without writing, 2 = write then fail
	e := h.engineHooks("inst-1", hooks{commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
		switch mode.Load() {
		case 1:
			return errors.New("injected: connection reset")
		case 2:
			if err := real(ctx, b); err != nil {
				return err
			}
			return errors.New("injected: commit acknowledgement lost")
		}
		return real(ctx, b)
	}})
	id := h.create(e, "Commit", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"}))
	before := h.state(e, id)
	sub := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, before.Seq, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	sub.waitFor(t, "confirmation", func(f []realtime.ServerMessage) bool { return len(f) == 1 })

	mode.Store(1)
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "lost"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("failed commit: %v", err)
	}
	mode.Store(0)
	assertSameState(t, h.state(e, id), before) // reloaded: the uncommitted lot is gone

	mode.Store(2)
	req := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "landed"})
	if _, err := e.Submit(context.Background(), h.user, id, req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("landed-but-failed commit: %v", err)
	}
	mode.Store(0)
	st := h.state(e, id)
	if lotByName(st, "landed").ID == "" || lotByName(st, "lost").ID != "" {
		t.Fatalf("after reload: %+v", st.Lots)
	}
	frames := sub.waitFor(t, "resync snapshot", func(f []realtime.ServerMessage) bool {
		return f[len(f)-1].Type == realtime.MsgSnapshot && f[len(f)-1].Seq == st.Seq
	})
	if frames[len(frames)-1].State == nil {
		t.Fatal("resync snapshot without state")
	}
	res := h.submit(e, id, req) // the client's retry
	if res.Seq != st.Seq || res.FirstSeq == 0 {
		t.Fatalf("retry of the landed command = %+v, want its original seqs (state at %d)", res, st.Seq)
	}
	if n := len(h.state(e, id).Lots); n != 2 {
		t.Fatalf("%d lots after the retry, want 2", n)
	}
	h.verify(e, id)
}

// Finding 3: an actor that cannot reload stops and tells its subscribers to resubscribe.
func TestBrokenActorTellsSubscribers(t *testing.T) {
	h := newHarness(t)
	var broken atomic.Bool
	e := h.engineHooks("inst-1", hooks{
		commit: func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error {
			if broken.Load() {
				return errors.New("injected: database gone")
			}
			return real(ctx, b)
		},
		load: func() error {
			if broken.Load() {
				return errors.New("injected: database gone")
			}
			return nil
		},
	})
	id := h.create(e, "Broken", "games")
	sub := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	broken.Store(true)
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); err == nil {
		t.Fatal("command succeeded on a broken database")
	}
	sub.waitFor(t, "unavailable", func(f []realtime.ServerMessage) bool {
		m := f[len(f)-1]
		return m.Type == realtime.MsgError && m.Code == realtime.ErrCodeUnavailable && m.AuctionID == id
	})
	waitUntil(t, func() bool { return len(e.liveActors()) == 0 })
	if !leaseReleased(t, h, id) {
		t.Fatal("broken actor kept its lease")
	}
	broken.Store(false)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "recovered"}))
}

// Finding 4: table-wide commands are rate limited per auction.
func TestHeavyCommandsAreRateLimited(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.HeavyBurst = 2; o.HeavyEvery = time.Hour })
	id := h.create(e, "Heavy", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "a"}))
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	if status, body := ErrorResponse(err); status != 429 || body.Code != dto.CodeRateLimited {
		t.Fatalf("third clear: %d %+v", status, body)
	}
	// The next token comes in an hour (HeavyEvery): Retry-After says so, rounded up.
	if secs, ok := RetryAfterSeconds(err); !ok || secs < 3599 || secs > 3600 {
		t.Fatalf("Retry-After = %d (%v), want 3600", secs, ok)
	}
	if _, ok := RetryAfterSeconds(ErrBusy); ok {
		t.Fatal("Retry-After for a non-rate-limit error")
	}
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "ordinary commands still pass"}))
}

// Finding 4: the tail keeps a byte budget (but at least minKeep events) and no LiveEvent
// for resets.
func TestTailBudget(t *testing.T) {
	tl := newTail(100, 1000, 3)
	ev := func(seq int64) auction.Event { return auction.Event{Seq: seq} }
	for i := int64(1); i <= 10; i++ {
		tl.append(ev(i), json.RawMessage(`{}`), 300) // 302 bytes each
	}
	if n := len(tl.entries); n != 3 || tl.entries[0].event.Seq != 8 {
		t.Fatalf("kept %d events from seq %d; want the newest 3 (budget 1000 B, min 3)", n, tl.entries[0].event.Seq)
	}
	if tl.bytes != 3*302 {
		t.Fatalf("bytes = %d", tl.bytes)
	}
	tl.append(ev(11), nil, 10) // a reset: no LiveEvent kept
	if _, ok := tl.liveFrom(9, 11); ok {
		t.Fatal("resume across a reset must fall back to a snapshot")
	}
	if lives, ok := tl.liveFrom(11, 11); !ok || len(lives) != 0 {
		t.Fatal("an up-to-date resume must still be confirmed")
	}
	small := newTail(5, 1<<20, 2)
	for i := int64(1); i <= 8; i++ {
		small.append(ev(i), json.RawMessage(`{}`), 1)
	}
	if len(small.entries) != 5 {
		t.Fatalf("count bound: %d entries", len(small.entries))
	}
}

// Finding 6: a stranger's request never activates an actor or takes the lease.
func TestStrangerDoesNotActivate(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Private", "games")
	stranger := h.newStreamer("stranger_" + uuid.NewString()[:6])
	if _, err := e.Submit(context.Background(), stranger, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("submit: %v", err)
	}
	if _, err := e.State(context.Background(), stranger, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.Subscribe(context.Background(), realtime.Principal{UserID: stranger}, id, 0, newSink()); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("subscribe: %v", err)
	}
	if _, err := e.Verify(context.Background(), stranger, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("verify: %v", err)
	}
	var leases int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_leases WHERE auction_id = $1`, id).Scan(&leases); err != nil {
		t.Fatal(err)
	}
	if leases != 0 || len(e.liveActors()) != 0 {
		t.Fatalf("a stranger activated the auction (%d leases, %d actors)", leases, len(e.liveActors()))
	}
}

// Finding 7: a command queued behind the end of the auction gets 409 ended, not 503.
func TestCommandRacingTheEndGetsEnded(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.MaxBatch = 1 })
	id := h.create(e, "Racing", "games")
	a, release := hold(t, e, id)
	endErr := make(chan error, 1)
	go func() {
		_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
		endErr <- err
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 1 })
	lateErr := make(chan error, 1)
	go func() {
		_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "too late"}))
		lateErr <- err
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 2 })
	release()
	if err := <-endErr; err != nil {
		t.Fatalf("end: %v", err)
	}
	if err := <-lateErr; auction.CodeOf(err) != auction.CodeEnded {
		t.Fatalf("command queued behind the end: %v, want ended", err)
	}
}

// Finding 8: settings versions only move forward, and an actor that starts after a change
// applies it.
func TestTimerRulesVersions(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Rules", "games")
	e.SettingsChanged(h.user, 5, auction.TimerRules{InitialMs: 50_000}, auction.WheelRules{}, auction.IntakeRules{}) // before any actor exists
	h.submit(e, id, cmdReq(auction.CmdTimerReset, auction.ResetTimer{}))
	if ms := h.state(e, id).Timer.RemainingMs; ms != 50_000 {
		t.Fatalf("actor started after the change: initial %d", ms)
	}
	e.SettingsChanged(h.user, 4, auction.TimerRules{InitialMs: 40_000}, auction.WheelRules{}, auction.IntakeRules{}) // stale, delivered late
	h.submit(e, id, cmdReq(auction.CmdTimerSet, auction.SetTime{RemainingMs: 1000}))
	h.submit(e, id, cmdReq(auction.CmdTimerReset, auction.ResetTimer{}))
	if ms := h.state(e, id).Timer.RemainingMs; ms != 50_000 {
		t.Fatalf("an older settings version replaced a newer one: initial %d", ms)
	}
}

// Finding 9: a rejected queue entry creates no participant, and a known participant keeps
// the spelling it was first seen with.
func TestParticipantsOnlyForAcceptedCommands(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Participants", "games")
	count := func(key string) int {
		var n int
		if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM participants WHERE source_user_key = $1`, key).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "ghost", "message": "", "amount": 0}))
	if auction.CodeOf(err) != auction.CodeInvalid {
		t.Fatalf("queue.add with amount 0: %v", err)
	}
	if n := count("name:ghost"); n != 0 {
		t.Fatalf("a rejected command left %d participant rows", n)
	}
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "Viewer_One", "message": "", "amount": 5}))
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "VIEWER_ONE", "message": "", "amount": 5}))
	var nick string
	if err := h.pool.QueryRow(context.Background(), `SELECT nickname FROM participants WHERE source_user_key = 'name:viewer_one'`).Scan(&nick); err != nil {
		t.Fatal(err)
	}
	if nick != "Viewer_One" {
		t.Fatalf("nickname = %q, want the first spelling", nick)
	}
	st := h.state(e, id)
	if st.Pending[0].ParticipantID != st.Pending[1].ParticipantID || st.Pending[1].Nickname != "Viewer_One" {
		t.Fatalf("pending = %+v", st.Pending)
	}
}

// Finding 10 and "Drain with commands in flight": every command either commits (and
// survives) or is refused with unavailable; Drain waits for activations and actors.
func TestDrainWithCommandsInFlight(t *testing.T) {
	h := newHarness(t)
	e := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true})
	id := h.create(e, "Drain", "games")
	_, release := hold(t, e, id)

	const n = 20
	results := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			_, results[i] = e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("lot %02d", i)}))
		})
	}
	time.Sleep(50 * time.Millisecond) // let them queue
	drained := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		drained <- e.Drain(ctx)
	}()
	time.Sleep(20 * time.Millisecond)
	release()
	wg.Wait()
	if err := <-drained; err != nil {
		t.Fatalf("drain: %v", err)
	}
	ok := map[string]bool{}
	for i, err := range results {
		switch {
		case err == nil:
			ok[fmt.Sprintf("lot %02d", i)] = true
		case !errors.Is(err, ErrUnavailable):
			t.Fatalf("command %d: %v (want success or unavailable)", i, err)
		}
	}
	if !leaseReleased(t, h, id) {
		t.Fatal("lease held after drain")
	}
	e2 := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-2", CheckInvariants: true})
	st := h.state(e2, id)
	if len(st.Lots) != len(ok) {
		t.Fatalf("%d lots after restart, %d commands reported success", len(st.Lots), len(ok))
	}
	for _, l := range st.Lots {
		if !ok[l.Name] {
			t.Fatalf("lot %q committed but its command reported failure", l.Name)
		}
	}
	h.verify(e2, id)
}

// "Renewal failure → unavailable": when renewals fail for longer than TTL − margin,
// commands are refused until a renewal succeeds again.
func TestRenewalFailureMakesCommandsUnavailable(t *testing.T) {
	h := newHarness(t)
	var failing atomic.Bool
	e := h.engineHooks("inst-1", hooks{renew: func(context.Context) error {
		if failing.Load() {
			return errors.New("injected: database unreachable")
		}
		return nil
	}}, func(o *Options) { o.LeaseTTL = 1500 * time.Millisecond; o.RenewEvery = 100 * time.Millisecond })
	id := h.create(e, "Renew", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "before"}))
	failing.Store(true)
	waitUntil(t, func() bool { return !e.leaseHealthy.Load() })
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "during"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("submit while renewal fails: %v", err)
	}
	failing.Store(false)
	waitUntil(t, func() bool { return e.leaseHealthy.Load() })
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "after"}))
}

// Finding 11: renewal never revives a released lease.
func TestRenewalDoesNotReviveReleasedLease(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Lease", "games")
	ctx := context.Background()
	epoch, err := e.st.acquireLease(ctx, id, "inst-x", "", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.releaseLease(ctx, id, "inst-x", epoch); err != nil {
		t.Fatal(err)
	}
	held, _, err := e.st.renewLeases(ctx, "inst-x", []string{id}, []int64{epoch}, 10*time.Second)
	if err != nil || len(held) != 0 || !leaseReleased(t, h, id) {
		t.Fatalf("renewal of a released lease: held %v, err %v", held, err)
	}
	epoch, _ = e.st.acquireLease(ctx, id, "inst-x", "", 10*time.Second)
	if held, _, _ := e.st.renewLeases(ctx, "inst-x", []string{id}, []int64{epoch - 1}, 10*time.Second); len(held) != 0 {
		t.Fatal("renewal with a stale epoch succeeded")
	}
	if held, _, _ := e.st.renewLeases(ctx, "inst-x", []string{id}, []int64{epoch}, 10*time.Second); held[id] != epoch {
		t.Fatal("renewal of a held lease failed")
	}
}

// Finding 12: entries stay for the TTL up to the (large) bound, then leave by age.
func TestIdemIsTimeBased(t *testing.T) {
	m := newIdem(10*time.Minute, 20_000)
	t0 := time.Now()
	for i := range 5000 {
		m.put("u", fmt.Sprint(i), idemEntry{at: t0.Add(time.Duration(i) * time.Millisecond)})
	}
	if _, ok := m.get("u", "0", t0.Add(time.Minute)); !ok {
		t.Fatal("an entry within the TTL was evicted")
	}
	m.put("u", "late", idemEntry{at: t0.Add(11 * time.Minute)})
	if _, ok := m.get("u", "0", t0.Add(11*time.Minute)); ok {
		t.Fatal("an expired entry is still served")
	}
	if len(m.entries) != 1 || len(m.order) != 1 {
		t.Fatalf("%d entries (%d in order) kept, want only the late one", len(m.entries), len(m.order))
	}
}

// Finding 10: Drain waits for an activation in flight, and that activation does not
// register an actor or keep the lease.
func TestDrainWaitsForActivations(t *testing.T) {
	h := newHarness(t)
	loading := make(chan struct{})
	var once sync.Once
	e := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true})
	e.hooks = hooks{load: func() error {
		once.Do(func() { close(loading) })
		time.Sleep(300 * time.Millisecond)
		return nil
	}}
	id := h.create(e, "Activating", "games")
	submitted := make(chan error, 1)
	go func() {
		_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
		submitted <- err
	}()
	<-loading
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 200*time.Millisecond {
		t.Fatal("Drain returned before the activation finished")
	}
	if err := <-submitted; !errors.Is(err, ErrUnavailable) {
		t.Fatalf("command during drain: %v", err)
	}
	if len(e.liveActors()) != 0 || !leaseReleased(t, h, id) {
		t.Fatal("an activation finished during drain left an actor or a held lease")
	}
}

// QA BUG-01: the streamer's own participant keeps its name in every auction after the
// first, in the state and in the live ops.
func TestOwnNameInEveryAuction(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	first := h.create(e, "First", "games")
	h.submit(e, first, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "a", Amount: 10}))
	h.submit(e, first, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	waitUntil(t, func() bool { return len(e.liveActors()) == 0 })

	second := h.create(e, "Second", "games")
	sub := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, second, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	res := h.submit(e, second, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "b", Amount: 20}))
	if nick := lotByName(h.state(e, second), "b").Bids[0].Nickname; nick != "Cool_Streamer" {
		t.Fatalf("state nickname in the second auction = %q", nick)
	}
	frames := sub.waitFor(t, "events", func(f []realtime.ServerMessage) bool { return lastSeq(f) == res.Seq })
	found := false
	for _, f := range frames {
		for _, ev := range f.Events {
			for _, op := range ev.Ops {
				if op.Op == dto.OpBidAdd {
					found = true
					if op.Bid.Nickname != "Cool_Streamer" {
						t.Fatalf("bid.add nickname = %q", op.Bid.Nickname)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("no bid.add op")
	}
}

// QA BUG-02: a clear (or load) that went through can always be undone, even when the
// heavy budget and the undo bucket are spent; undo spam stays bounded.
func TestUndoOfClearIsNeverRateLimited(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) {
		o.HeavyBurst, o.HeavyEvery = 2, time.Hour
		o.UndoBurst, o.UndoEvery = 1, time.Hour
	})
	id := h.create(e, "Undo", "games")
	addLot := func(name string) dto.CommandResult { // one event, so undo needs no dependents
		return h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
	}
	undo := func(seq int64) error {
		_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{seq}}))
		return err
	}
	addLot("a")
	c1 := h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	if err := undo(c1.FirstSeq); err != nil { // the undo bucket's only token
		t.Fatalf("undo of the first clear: %v", err)
	}
	c2 := h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{})) // heavy budget now spent
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{})); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("third clear: %v, want rate limited", err)
	}
	if err := undo(c2.FirstSeq); err != nil { // bucket empty: a credit from a clear
		t.Fatalf("undo of the second clear: %v", err)
	}
	if n := len(h.state(e, id).Lots); n != 1 {
		t.Fatalf("%d lots after undoing the clear, want 1", n)
	}
	// Two clears granted two credits; one is left, then undo is limited again.
	if err := undo(addLot("b").FirstSeq); err != nil {
		t.Fatalf("undo with the last credit: %v", err)
	}
	if err := undo(addLot("c").FirstSeq); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("undo past bucket and credits: %v, want rate limited", err)
	}
}

// QA BUG-07: creating and ending an auction is announced to the streamer.
func TestAuctionChangesAreAnnounced(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	var got []string
	e := h.engine("inst-1", func(o *Options) {
		o.OnAuctionChange = func(streamerID, auctionID, status string) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, streamerID+" "+auctionID+" "+status)
		}
	})
	id := h.create(e, "Announced", "games")
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	mu.Lock()
	defer mu.Unlock()
	want := []string{h.user + " " + id + " live", h.user + " " + id + " ended"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("announcements = %v, want %v", got, want)
	}
}

// QA BUG-15: non-domain errors never expose engine internals.
func TestErrorMessagesAreGeneric(t *testing.T) {
	for _, err := range []error{ErrForbidden, ErrNotFound, ErrHandleRequired, ErrBusy, ErrUnavailable, ErrRateLimited,
		&ConflictError{Seq: 3}, &LiveAuctionExistsError{AuctionID: "x"}, errors.New("pq: secret internals")} {
		_, body := ErrorResponse(err)
		if body.Message == "" || strings.Contains(body.Message, "engine") || strings.Contains(body.Message, "secret") {
			t.Errorf("%v → message %q", err, body.Message)
		}
	}
	if _, body := ErrorResponse(badRequest("clientCmdId must match x")); body.Message != "clientCmdId must match x" {
		t.Errorf("bad request message = %q", body.Message)
	}
	if _, body := ErrorResponse(&auction.Error{Code: auction.CodeInvalid, Msg: "name is empty"}); body.Message != "name is empty" {
		t.Errorf("domain message = %q", body.Message)
	}
}

// Ending with pending bids is refused with 409 queue_not_empty and the count.
func TestEndWithPendingBidsIsQueueNotEmpty(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Queue", "games")
	for _, nick := range []string{"one", "two"} {
		h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": nick, "message": "", "amount": 5}))
	}
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	status, body := ErrorResponse(err)
	if status != 409 || body.Code != dto.CodeQueueNotEmpty || body.Count == nil || *body.Count != 2 {
		t.Fatalf("end with 2 pending bids: %d %+v (count %v)", status, body, body.Count)
	}
	if ErrorCode(err) != dto.CodeQueueNotEmpty {
		t.Fatalf("code = %s", ErrorCode(err))
	}
}
