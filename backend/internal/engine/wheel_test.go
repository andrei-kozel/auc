package engine

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// --- auction wheel (m2-design §4, §10.2) --------------------------------------------------

// testClock is the real clock plus an offset tests can move forward (past a spin's end).
type testClock struct{ offset atomic.Int64 }

func (c *testClock) now() time.Time      { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *testClock) add(d time.Duration) { c.offset.Add(int64(d)) }
func (c *testClock) past(sp *dto.Spin) {
	c.add(time.Until(time.UnixMilli(sp.StartAtMs+sp.DurationMs)) + time.Second)
}

// seededRandom is a deterministic Random (a ChaCha8 stream through the production sampler),
// safe for concurrent use.
func seededRandom(seed byte) func(n int64) (int64, error) {
	var mu sync.Mutex
	f := auction.RandomFrom(rand.NewChaCha8([32]byte{seed}))
	return func(n int64) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		return f(n)
	}
}

// wheelAuction creates an auction with lots 100/200/700 and returns its id.
func (h *harness) wheelAuction(e *Engine) string {
	h.t.Helper()
	id := h.create(e, "Wheel", "games")
	for _, l := range []auction.AddLot{{Name: "Silksong", Amount: 100}, {Name: "Hades II", Amount: 200}, {Name: "Celeste", Amount: 700}} {
		h.submit(e, id, cmdReq(auction.CmdLotAdd, l))
	}
	return id
}

func spinOps(frames []realtime.ServerMessage) []*dto.Spin {
	var out []*dto.Spin
	for _, f := range frames {
		for _, ev := range f.Events {
			for _, op := range ev.Ops {
				if op.Op == dto.OpSpin {
					out = append(out, op.Spin)
				}
			}
		}
	}
	return out
}

func wantCode(t *testing.T, what string, err error, status int, code string) dto.ErrorBody {
	t.Helper()
	st, body := ErrorResponse(err)
	if st != status || body.Code != code {
		t.Fatalf("%s: %d %+v (err %v), want %d %s", what, st, body, err, status, code)
	}
	return body
}

// A spin reaches every subscriber as a spin op, changes no lot, and is in the state.
func TestWheelSpinReachesEverySubscriber(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Random = seededRandom(1) })
	id := h.wheelAuction(e)
	before := h.state(e, id)

	var subs []*sink
	for range 2 {
		s := newSink()
		cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, s)
		if err != nil {
			t.Fatal(err)
		}
		defer cancel()
		subs = append(subs, s)
	}
	res := h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	if res.FirstSeq != res.Seq || res.Seq != before.Seq+1 {
		t.Fatalf("spin result = %+v, want one event after seq %d", res, before.Seq)
	}
	after := h.state(e, id)
	if after.Spin == nil || after.Spin.Seq != res.Seq || after.Spin.Total != 1000 || len(after.Spin.Slots) != 3 {
		t.Fatalf("spin in state = %+v", after.Spin)
	}
	if after.Spin.Slots[1].Name != "Hades II" || after.Spin.Slots[1].Weight != 200 || len(after.Spin.Segments) == 0 {
		t.Fatalf("spin slots/segments = %+v / %+v", after.Spin.Slots, after.Spin.Segments)
	}
	for i := range before.Lots {
		if before.Lots[i].LotHeader.Total != after.Lots[i].LotHeader.Total || len(before.Lots[i].Bids) != len(after.Lots[i].Bids) {
			t.Fatalf("lot %d changed by the spin (W2)", i)
		}
	}
	if before.Timer != after.Timer {
		t.Fatalf("timer changed by the spin: %+v → %+v", before.Timer, after.Timer)
	}
	for i, s := range subs {
		frames := s.waitFor(t, "spin op", func(f []realtime.ServerMessage) bool { return len(spinOps(f)) == 1 })
		if sp := spinOps(frames)[0]; sp.ID != after.Spin.ID || sp.StartAtMs != after.Spin.StartAtMs || sp.WinnerIndex != after.Spin.WinnerIndex {
			t.Fatalf("subscriber %d got spin %+v, state has %+v", i, sp, after.Spin)
		}
	}
	h.verify(e, id)

	// A tab that subscribes mid-spin gets the spin in its snapshot, with the same start;
	// one that resumes from before the spin gets the spin op replayed.
	late := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, late)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	snap := late.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })[0]
	if snap.Type != realtime.MsgSnapshot || snap.State.Spin == nil || snap.State.Spin.ID != after.Spin.ID ||
		snap.State.Spin.StartAtMs != after.Spin.StartAtMs || snap.State.Spin.DurationMs != after.Spin.DurationMs {
		t.Fatalf("mid-spin snapshot spin = %+v", snap.State.Spin)
	}
	resumed := newSink()
	cancel2, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, before.Seq, resumed)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel2()
	if sp := spinOps(resumed.waitFor(t, "replayed spin op", func(f []realtime.ServerMessage) bool { return len(spinOps(f)) == 1 })); sp[0].ID != after.Spin.ID {
		t.Fatalf("replayed spin = %+v", sp[0])
	}
}

// The refusals of wheel.spin map to their HTTP codes (m2-design §2.1, §11).
func TestWheelSpinRefusals(t *testing.T) {
	h := newHarness(t)
	clock := &testClock{}
	e := h.engine("inst-1", func(o *Options) { o.Now = clock.now; o.Random = seededRandom(2); o.SpinBurst = 100 })
	ctx := context.Background()
	var id string
	spin := func() error {
		_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
		return err
	}

	id = h.create(e, "Empty", "games")
	wantCode(t, "spin without lots", spin(), 409, dto.CodeWheelEmpty)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "zero"}))
	wantCode(t, "spin with only zero lots", spin(), 409, dto.CodeWheelEmpty)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "one", Amount: 1}))

	h.submit(e, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	wantCode(t, "spin with a running timer", spin(), 409, dto.CodeTimerRunning)
	h.submit(e, id, cmdReq(auction.CmdTimerPause, auction.PauseTimer{}))

	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "viewer", "message": "", "amount": 5}))
	body := wantCode(t, "spin with a queued bid", spin(), 409, dto.CodeQueueNotEmpty)
	if body.Count == nil || *body.Count != 1 {
		t.Fatalf("queue_not_empty count = %v", body.Count)
	}
	st := h.state(e, id)
	h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: st.Pending[0].ID}))

	if err := spin(); err != nil {
		t.Fatalf("spin with a paused timer and an empty queue: %v", err)
	}
	wantCode(t, "spin during a spin", spin(), 409, dto.CodeSpinInProgress)
	clock.past(h.state(e, id).Spin)
	if err := spin(); err != nil {
		t.Fatalf("spin after the previous one stopped: %v", err)
	}
	if sp := h.state(e, id).Spin; sp.PrevTotal != 1 || sp.Seq == 0 {
		t.Fatalf("re-spin = %+v, want the previous spin's rest position", sp)
	}
}

// wheel.spin has its own per-auction bucket: SpinBurst at once, then 429 with Retry-After.
// spin_in_progress refusals spend tokens too, so a client cannot hammer the actor.
func TestWheelSpinIsRateLimited(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.SpinEvery = time.Hour; o.Random = seededRandom(3) })
	id := h.wheelAuction(e)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	for range 2 {
		_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
		wantCode(t, "spin within the burst", err, 409, dto.CodeSpinInProgress)
	}
	_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	wantCode(t, "fourth spin", err, 429, dto.CodeRateLimited)
	if secs, ok := RetryAfterSeconds(err); !ok || secs < 3599 || secs > 3600 {
		t.Fatalf("Retry-After = %d (%v), want 3600", secs, ok)
	}
	// Other commands, and the default limit, are unaffected.
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "still fine"}))
	if def := (Options{}).withDefaults(); def.SpinBurst != 3 || def.SpinEvery != 2*time.Second || len(def.SpinCommands) != 1 {
		t.Fatalf("spin limit defaults = %d per %v for %v", def.SpinBurst, def.SpinEvery, def.SpinCommands)
	}
}

// A retried wheel.spin (same clientCmdId) returns the original seq and draws nothing new.
func TestWheelSpinRetryIsIdempotent(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Random = seededRandom(4) })
	id := h.wheelAuction(e)
	req := cmdReq(auction.CmdWheelSpin, auction.WheelSpin{})
	first := h.submit(e, id, req)
	sp := h.state(e, id).Spin
	again := h.submit(e, id, req)
	if again != first {
		t.Fatalf("retry = %+v, want %+v", again, first)
	}
	if st := h.state(e, id); st.Seq != first.Seq || st.Spin.ID != sp.ID {
		t.Fatalf("after retry: seq %d spin %s, want %d %s", st.Seq, st.Spin.ID, first.Seq, sp.ID)
	}
}

// A spin replays identically after a restart: the ticket and duration come from the log
// (WheelSpun), never from a new draw (m2-design W1, §10.2).
func TestWheelSpinReplaysAfterRestart(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1", func(o *Options) { o.Random = seededRandom(5) })
	id := h.wheelAuction(e1)
	h.submit(e1, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	want := h.state(e1, id)
	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	// No snapshot: the next owner replays the whole log, WheelSpun included.
	if _, err := h.pool.Exec(context.Background(), `DELETE FROM auction_snapshots WHERE auction_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_events WHERE auction_id = $1 AND type = 'WheelSpun' AND 'wheel:' = ANY(touches)`, id).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("WheelSpun events in the log = %d (%v)", stored, err)
	}
	failing := func(int64) (int64, error) { return 0, errors.New("a replay must not draw") }
	e2 := h.engine("inst-2", func(o *Options) { o.Random = failing })
	got := h.state(e2, id)
	if got.Spin == nil || got.Spin.ID != want.Spin.ID || got.Spin.StopPos != want.Spin.StopPos ||
		got.Spin.WinnerIndex != want.Spin.WinnerIndex || got.Spin.DurationMs != want.Spin.DurationMs ||
		got.Spin.StartAtMs != want.Spin.StartAtMs || got.Spin.Seq != want.Spin.Seq {
		t.Fatalf("spin after restart = %+v, want %+v", got.Spin, want.Spin)
	}
	h.verify(e2, id)
}

// Wheel settings reach the live actor and are recorded in the next spin.
func TestWheelRulesReachTheActor(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Random = seededRandom(6) })
	id := h.wheelAuction(e)
	e.SettingsChanged(h.user, 1, auction.TimerRules{InitialMs: 600_000}, auction.WheelRules{MinMs: 5000, MaxMs: 5000, Dividing: 4})
	h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	sp := h.state(e, id).Spin
	if sp.DurationMs != 5000 || sp.Dividing != 4 {
		t.Fatalf("spin duration %d dividing %d, want 5000 and 4", sp.DurationMs, sp.Dividing)
	}
	// Every slot has a share of at least 10 %, so each is divided into 4 pieces.
	if len(sp.Segments) != 3*4 {
		t.Fatalf("segments = %+v, want 12", sp.Segments)
	}
}
