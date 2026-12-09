package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/realtime"
)

// --- harness ------------------------------------------------------------------------------

func testLogger() *slog.Logger {
	if os.Getenv("ENGINE_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type harness struct {
	t    *testing.T
	pool *pgxpool.Pool
	user string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := dbtest.New(t)
	h := &harness{t: t, pool: pool}
	h.user = h.newStreamer("streamer_" + uuid.NewString()[:8])
	return h
}

// newStreamer creates a user with a login display name and a handle.
func (h *harness) newStreamer(handle string) string {
	h.t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{
		`INSERT INTO users (id) VALUES ($1)`,
		`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1::text, $1::uuid, 'Cool_Streamer')`,
	} {
		if _, err := h.pool.Exec(ctx, q, id); err != nil {
			h.t.Fatal(err)
		}
	}
	if handle != "" {
		if _, err := h.pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle); err != nil {
			h.t.Fatal(err)
		}
	}
	return id
}

func (h *harness) engine(instance string, mod ...func(*Options)) *Engine {
	h.t.Helper()
	return h.engineHooks(instance, hooks{}, mod...)
}

// engineHooks is engine with test hooks set before the engine starts.
func (h *harness) engineHooks(instance string, hk hooks, mod ...func(*Options)) *Engine {
	h.t.Helper()
	opts := Options{
		InstanceID: instance, CheckInvariants: true,
		LeaseTTL: 2 * time.Second, RenewEvery: 500 * time.Millisecond, AcquireRetry: 300 * time.Millisecond,
	}
	for _, m := range mod {
		m(&opts)
	}
	e := New(h.pool, testLogger(), nil, opts)
	e.hooks = hk
	ctx, cancel := context.WithCancel(context.Background())
	e.Start(ctx)
	h.t.Cleanup(func() {
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dcancel()
		_ = e.Drain(dctx)
		cancel()
	})
	return e
}

func (h *harness) create(e *Engine, name, typ string) string {
	h.t.Helper()
	s, err := e.Create(context.Background(), h.user, dto.CreateAuctionRequest{Name: name, Type: typ})
	if err != nil {
		h.t.Fatalf("create: %v", err)
	}
	return s.ID
}

var cmdCounter atomic.Int64

func cmdReq(typ string, payload any) dto.CommandRequest {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return dto.CommandRequest{ClientCmdID: fmt.Sprintf("c%d", cmdCounter.Add(1)), Type: typ, Payload: raw}
}

func (h *harness) submit(e *Engine, id string, req dto.CommandRequest) dto.CommandResult {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.Submit(ctx, h.user, id, req)
	if err != nil {
		h.t.Fatalf("submit %s %s: %v", req.Type, req.Payload, err)
	}
	return res
}

func (h *harness) state(e *Engine, id string) dto.AuctionState {
	h.t.Helper()
	st, err := e.State(context.Background(), h.user, id)
	if err != nil {
		h.t.Fatalf("state: %v", err)
	}
	return st
}

func (h *harness) verify(e *Engine, id string) {
	h.t.Helper()
	v, err := e.Verify(context.Background(), h.user, id)
	if err != nil {
		h.t.Fatalf("verify: %v", err)
	}
	if !v.OK {
		h.t.Fatalf("verify: %+v", v)
	}
}

func lotByName(st dto.AuctionState, name string) dto.Lot {
	for _, l := range st.Lots {
		if l.Name == name {
			return l
		}
	}
	return dto.Lot{}
}

// sink is a realtime.Subscriber that records frames.
type sink struct {
	mu     sync.Mutex
	frames []realtime.ServerMessage
	raws   [][]byte // the frames as sent, aligned with frames
	ended  []string // auction ids passed to Ended
	signal chan struct{}
}

func newSink() *sink { return &sink{signal: make(chan struct{}, 1024)} }

func (s *sink) Ended(auctionID string) {
	s.mu.Lock()
	s.ended = append(s.ended, auctionID)
	s.mu.Unlock()
}

func (s *sink) endedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ended...)
}

func (s *sink) Enqueue(msg []byte) {
	var m realtime.ServerMessage
	if err := json.Unmarshal(msg, &m); err != nil {
		panic(err)
	}
	s.mu.Lock()
	s.frames = append(s.frames, m)
	s.raws = append(s.raws, append([]byte(nil), msg...))
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// raw returns the frames as sent, for checks on the exact JSON.
func (s *sink) raw() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.raws...)
}

func (s *sink) all() []realtime.ServerMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]realtime.ServerMessage(nil), s.frames...)
}

// waitFor waits until cond holds over the recorded frames.
func (s *sink) waitFor(t *testing.T, what string, cond func([]realtime.ServerMessage) bool) []realtime.ServerMessage {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		if f := s.all(); cond(f) {
			return f
		}
		select {
		case <-s.signal:
		case <-deadline:
			t.Fatalf("timed out waiting for %s; frames: %+v", what, s.all())
		}
	}
}

// clientState folds frames like the browser does: snapshot replaces, events apply ops.
func clientState(t *testing.T, frames []realtime.ServerMessage) dto.AuctionState {
	t.Helper()
	var st dto.AuctionState
	for _, f := range frames {
		switch f.Type {
		case realtime.MsgSnapshot:
			st = cloneState(*f.State)
		case realtime.MsgEvents:
			st = applyOps(t, st, f.Events)
		}
	}
	return st
}

func lastSeq(frames []realtime.ServerMessage) int64 {
	var seq int64
	for _, f := range frames {
		switch f.Type {
		case realtime.MsgSnapshot:
			seq = f.Seq
		case realtime.MsgEvents:
			for _, e := range f.Events {
				seq = max(seq, e.Seq)
			}
		}
	}
	return seq
}

func assertSameState(t *testing.T, got, want dto.AuctionState) {
	t.Helper()
	g, _ := json.Marshal(normState(got))
	w, _ := json.Marshal(normState(want))
	if string(g) != string(w) {
		t.Fatalf("states differ\n got: %s\nwant: %s", g, w)
	}
}

// --- tests --------------------------------------------------------------------------------

func TestCreateCommandsSubscribeAndRestart(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Friday games", "games")

	// A second live auction is refused with the id of the first (M1-12).
	_, err := e1.Create(context.Background(), h.user, dto.CreateAuctionRequest{Name: "Second", Type: "games"})
	var live *LiveAuctionExistsError
	if !errors.As(err, &live) || live.AuctionID != id {
		t.Fatalf("second create: %v", err)
	}
	cur, err := e1.Current(context.Background(), h.user)
	if err != nil || cur == nil || cur.ID != id || cur.Name != "Friday games" || cur.Status != "live" {
		t.Fatalf("current = %+v, %v", cur, err)
	}

	sub := newSink()
	cancel, err := e1.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	sub.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 && f[0].Type == realtime.MsgSnapshot })

	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100}))
	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Hades II"}))
	res := h.submit(e1, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": " viewer_one ", "message": "silksong pls", "amount": 300}))
	if res.FirstSeq == 0 || res.Seq < res.FirstSeq {
		t.Fatalf("queue.add result = %+v", res)
	}
	st := h.state(e1, id)
	if len(st.Pending) != 1 || st.Pending[0].Nickname != "viewer_one" || st.Pending[0].Message != "silksong pls" || !st.Pending[0].FromQueue {
		t.Fatalf("pending = %+v", st.Pending)
	}
	silksong := lotByName(st, "Silksong")
	h.submit(e1, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: st.Pending[0].ID, LotID: silksong.ID}))
	h.submit(e1, id, cmdReq(auction.CmdLotRename, auction.RenameLot{LotID: silksong.ID, Name: "Hollow Knight: Silksong"}))

	st = h.state(e1, id)
	frames := sub.waitFor(t, "events up to the last seq", func(f []realtime.ServerMessage) bool { return lastSeq(f) == st.Seq })
	assertSameState(t, clientState(t, frames), st)
	lot := lotByName(st, "Hollow Knight: Silksong")
	if lot.Total != 400 || len(lot.Bids) != 2 || lot.Bids[0].Nickname != "Cool_Streamer" || lot.Bids[1].Nickname != "viewer_one" {
		t.Fatalf("lot = %+v", lot)
	}
	h.verify(e1, id)

	// A graceful restart: drain writes a snapshot and releases the lease; a new engine on
	// another instance takes over at once and reproduces the state.
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	dcancel()
	var snapSeq int64
	if err := h.pool.QueryRow(context.Background(), `SELECT max(seq) FROM auction_snapshots WHERE auction_id = $1`, id).Scan(&snapSeq); err != nil || snapSeq != st.Seq {
		t.Fatalf("snapshot after drain at %d (%v), want %d", snapSeq, err, st.Seq)
	}
	var released bool
	if err := h.pool.QueryRow(context.Background(), `SELECT expires_at <= now() FROM auction_leases WHERE auction_id = $1`, id).Scan(&released); err != nil || !released {
		t.Fatalf("lease not released after drain (%v)", err)
	}
	if _, err := e1.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "late"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("submit after drain: %v", err)
	}

	e2 := h.engine("inst-2")
	assertSameState(t, h.state(e2, id), st)
	h.verify(e2, id)
}

func TestRestartAfterCrashReplaysTheLog(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1", func(o *Options) { o.SnapshotEvery = 5 })
	id := h.create(e1, "Crash", "other")
	for i := range 12 {
		h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("lot %d", i), Amount: int64(i * 10)}))
	}
	want := h.state(e1, id)
	snapshots := func() int {
		var n int
		if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_snapshots WHERE auction_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Snapshots are written in the background: wait for one before the crash, or the restart
	// replays the whole log and the count below sees none (flaked on slow CI runners).
	waitUntil(t, func() bool { return snapshots() > 0 })

	// kill -9: no drain. The same instance id (a restarted process) re-acquires at once and
	// loads the newest snapshot plus the events after it.
	e2 := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true})
	assertSameState(t, h.state(e2, id), want)
	h.verify(e2, id)
	if n := snapshots(); n == 0 || n > 3 {
		t.Errorf("%d snapshots kept, want 1..3", n)
	}
}

func TestFencingStaleEpochCannotCommit(t *testing.T) {
	h := newHarness(t)
	// e1 never renews (huge RenewEvery), so its 1 s lease expires.
	e1 := h.engine("inst-1", func(o *Options) { o.LeaseTTL = time.Second; o.RenewEvery = time.Hour })
	id := h.create(e1, "Fenced", "games")
	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"}))

	time.Sleep(1200 * time.Millisecond)
	e2 := h.engine("inst-2")
	before := h.state(e2, id) // e2 acquires the expired lease: epoch 2
	var epoch int64
	if err := h.pool.QueryRow(context.Background(), `SELECT epoch FROM auction_leases WHERE auction_id = $1`, id).Scan(&epoch); err != nil {
		t.Fatal(err)
	}
	if epoch != 2 {
		t.Fatalf("epoch after takeover = %d, want 2", epoch)
	}

	// e1's actor still runs with epoch 1: its commit is fenced, nothing is written.
	_, err := e1.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "stale"}))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("stale submit: %v, want unavailable", err)
	}
	// The fenced actor stopped; a retry cannot take the lease from e2 and gives up.
	_, err = e1.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "stale again"}))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("retry on the fenced engine: %v, want unavailable", err)
	}
	after := h.state(e2, id)
	assertSameState(t, after, before)
	if lotByName(after, "stale").ID != "" {
		t.Fatal("a fenced commit reached the log")
	}
	h.submit(e2, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "second"}))
	h.verify(e2, id)
}

func TestIdempotentRetryAcrossRestart(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Idem", "games")
	req := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "once", Amount: 50})
	first := h.submit(e1, id, req)
	if again := h.submit(e1, id, req); again != first {
		t.Fatalf("retry = %+v, want %+v", again, first)
	}
	// A different command with the same id from another user would be a separate key; the
	// same user with a new id applies again.
	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "other"}))

	// Restart without drain (crash): the map is rebuilt from client_cmd_id in the log.
	e2 := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true})
	if retried := h.submit(e2, id, req); retried != first {
		t.Fatalf("retry after restart = %+v, want %+v", retried, first)
	}
	st := h.state(e2, id)
	n := 0
	for _, l := range st.Lots {
		if l.Name == "once" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d lots named once after retries", n)
	}
	h.verify(e2, id)
}

func TestConcurrentSubmitsFormBatches(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Batch", "games")
	sub := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	// Hold the actor so the commands queue up, then release it: they form one batch.
	a, _, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	hold, release := make(chan struct{}), make(chan struct{})
	go func() { _ = a.query(context.Background(), func(*actor) { close(hold); <-release }) }()
	<-hold

	const n = 40
	var wg sync.WaitGroup
	results := make([]dto.CommandResult, n)
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			results[i], errs[i] = e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("lot %02d", i)}))
		})
	}
	waitUntil(t, func() bool { return len(a.mailbox) == n })
	close(release)
	wg.Wait()

	seqs := map[int64]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("submit %d: %v", i, errs[i])
		}
		if seqs[results[i].Seq] {
			t.Fatalf("seq %d returned twice", results[i].Seq)
		}
		seqs[results[i].Seq] = true
	}
	st := h.state(e, id)
	frames := sub.waitFor(t, "all events", func(f []realtime.ServerMessage) bool { return lastSeq(f) == st.Seq })
	if len(frames) != 2 || len(frames[1].Events) != n {
		t.Fatalf("got %d frames (want snapshot + one batch of %d events)", len(frames), n)
	}
	assertSameState(t, clientState(t, frames), st)
	h.verify(e, id)
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5 s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSubscribeResume(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Resume", "games")
	for i := range 3 {
		h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("lot %d", i)}))
	}
	seq := h.state(e1, id).Seq
	p := realtime.Principal{UserID: h.user}

	first := func(e *Engine, after int64) realtime.ServerMessage {
		t.Helper()
		s := newSink()
		cancel, err := e.Subscribe(context.Background(), p, id, after, s)
		if err != nil {
			t.Fatalf("subscribe after %d: %v", after, err)
		}
		t.Cleanup(cancel)
		return s.waitFor(t, "first frame", func(f []realtime.ServerMessage) bool { return len(f) > 0 })[0]
	}
	if m := first(e1, 0); m.Type != realtime.MsgSnapshot || m.Seq != seq {
		t.Fatalf("afterSeq 0: %+v", m)
	}
	if m := first(e1, seq-2); m.Type != realtime.MsgEvents || len(m.Events) != 2 || m.Events[0].Seq != seq-1 {
		t.Fatalf("inside the tail: %+v", m)
	}
	if m := first(e1, seq); m.Type != realtime.MsgEvents || len(m.Events) != 0 {
		t.Fatalf("up to date: %+v", m)
	}
	if m := first(e1, seq+5); m.Type != realtime.MsgSnapshot {
		t.Fatalf("ahead of the server: %+v", m)
	}

	// Others are refused.
	stranger := h.newStreamer("stranger_" + uuid.NewString()[:6])
	if _, err := e1.Subscribe(context.Background(), realtime.Principal{UserID: stranger}, id, 0, newSink()); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("stranger: %v", err)
	}
	if _, err := e1.Subscribe(context.Background(), p, uuid.NewString(), 0, newSink()); !errors.Is(err, realtime.ErrNotFound) {
		t.Fatalf("unknown auction: %v", err)
	}

	// After a restart the tail holds only events past the snapshot: an older afterSeq gets a
	// fresh snapshot, a current one an empty confirmation, and later events replay again.
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	dcancel()
	e2 := h.engine("inst-1")
	if m := first(e2, seq-1); m.Type != realtime.MsgSnapshot || m.Seq != seq {
		t.Fatalf("before the snapshot after restart: %+v", m)
	}
	if m := first(e2, seq); m.Type != realtime.MsgEvents || len(m.Events) != 0 {
		t.Fatalf("current after restart: %+v", m)
	}
	h.submit(e2, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "after restart"}))
	if m := first(e2, seq); m.Type != realtime.MsgEvents || len(m.Events) != 1 {
		t.Fatalf("replay after restart: %+v", m)
	}
}

func TestLimitsAndErrors(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Entitlements = auction.Entitlements{MaxBids: 3, MaxLots: 2} })
	id := h.create(e, "Limits", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "a", Amount: 1}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "b", Amount: 1}))
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "c"}))
	status, body := ErrorResponse(err)
	if status != 409 || body.Code != dto.CodeLimit || body.Limit != dto.LimitLots {
		t.Fatalf("lot cap: %d %+v", status, body)
	}
	a := lotByName(h.state(e, id), "a")
	h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: a.ID, Amount: 5}))
	_, err = e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: a.ID, Amount: 5}))
	if status, body := ErrorResponse(err); status != 409 || body.Limit != dto.LimitBids {
		t.Fatalf("bid cap: %d %+v", status, body)
	}

	cases := []struct {
		req  dto.CommandRequest
		code string
	}{
		{dto.CommandRequest{ClientCmdID: "bad id!", Type: auction.CmdLotAdd, Payload: json.RawMessage(`{"name":"x"}`)}, dto.CodeBadRequest},
		{cmdReq("lot.explode", map[string]any{}), dto.CodeUnknownCommand},
		{cmdReq(auction.CmdLotAdd, map[string]any{"name": "x", "evil": true}), dto.CodeInvalid},
		{cmdReq(auction.CmdLotRename, auction.RenameLot{LotID: uuid.NewString(), Name: "x"}), dto.CodeNotFound},
	}
	for _, c := range cases {
		_, err := e.Submit(context.Background(), h.user, id, c.req)
		if got := ErrorCode(err); got != c.code {
			t.Errorf("%s %s: code %q (%v), want %q", c.req.Type, c.req.Payload, got, err, c.code)
		}
	}
	stale := cmdReq(auction.CmdLotRename, auction.RenameLot{LotID: a.ID, Name: "renamed"})
	stale.ExpectSeq = 1
	_, err = e.Submit(context.Background(), h.user, id, stale)
	if status, body := ErrorResponse(err); status != 409 || body.Code != dto.CodeConflict || body.Seq == nil || *body.Seq != h.state(e, id).Seq {
		t.Fatalf("stale expectSeq: %d %+v", status, body)
	}
	stranger := h.newStreamer("stranger_" + uuid.NewString()[:6])
	if _, err := e.Submit(context.Background(), stranger, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("stranger: %v", err)
	}
	if _, err := e.Submit(context.Background(), h.user, uuid.NewString(), cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown auction: %v", err)
	}
	noHandle := h.newStreamer("")
	if _, err := e.Create(context.Background(), noHandle, dto.CreateAuctionRequest{Name: "x", Type: "games"}); !errors.Is(err, ErrHandleRequired) {
		t.Fatalf("create without handle: %v", err)
	}
	h.verify(e, id)
}

func timerEndedCount(t *testing.T, pool *pgxpool.Pool, id string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_events WHERE auction_id = $1 AND type = 'TimerEnded'`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTimerExpiresLiveAndAfterRestart(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Timer", "games")
	p := realtime.Principal{UserID: h.user}

	// Live: the actor's time.Timer fires and the system actor commits TimerEnded.
	sub := newSink()
	cancel, err := e1.Subscribe(context.Background(), p, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	h.submit(e1, id, cmdReq(auction.CmdTimerSet, auction.SetTime{RemainingMs: 300}))
	h.submit(e1, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	frames := sub.waitFor(t, "TimerEnded", func(f []realtime.ServerMessage) bool {
		for _, m := range f {
			for _, ev := range m.Events {
				if ev.Type == "TimerEnded" {
					return true
				}
			}
		}
		return false
	})
	cancel()
	st := h.state(e1, id)
	if st.Timer.State != "stopped" || st.Timer.RemainingMs != 0 || st.Auction.Status != "live" {
		t.Fatalf("timer after expiry = %+v, status %s", st.Timer, st.Auction.Status)
	}
	assertSameState(t, clientState(t, frames), st)

	// Across a restart: the deadline passes while nobody owns the auction; the next owner
	// fires TimerEnded once, as soon as it loads (ADR-0010).
	h.submit(e1, id, cmdReq(auction.CmdTimerSet, auction.SetTime{RemainingMs: 400}))
	h.submit(e1, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	dcancel()
	if n := timerEndedCount(t, h.pool, id); n != 1 {
		t.Fatalf("TimerEnded written %d times before the restart", n)
	}
	time.Sleep(600 * time.Millisecond)

	e2 := h.engine("inst-2")
	sub2 := newSink()
	// Resume from the seq before the restart: TimerEnded arrives as an event whether it is
	// committed before the subscription is served (replayed from the tail) or after it.
	var resumeAt int64
	if err := h.pool.QueryRow(context.Background(), `SELECT max(seq) FROM auction_snapshots WHERE auction_id = $1`, id).Scan(&resumeAt); err != nil {
		t.Fatal(err)
	}
	cancel2, err := e2.Subscribe(context.Background(), p, id, resumeAt, sub2)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel2()
	frames = sub2.waitFor(t, "TimerEnded after restart", func(f []realtime.ServerMessage) bool {
		for _, m := range f {
			for _, ev := range m.Events {
				if ev.Type == "TimerEnded" {
					return true
				}
			}
		}
		return false
	})
	st = h.state(e2, id)
	if st.Timer.State != "stopped" || st.Timer.RemainingMs != 0 {
		t.Fatalf("timer after restart = %+v", st.Timer)
	}
	time.Sleep(200 * time.Millisecond)
	if n := timerEndedCount(t, h.pool, id); n != 2 {
		t.Fatalf("TimerEnded written %d times in total, want 2", n)
	}
	h.verify(e2, id)
}

func TestSettingsChangedReachesTheActor(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Rules", "games")
	h.submit(e, id, cmdReq(auction.CmdTimerReset, auction.ResetTimer{}))
	if st := h.state(e, id); st.Timer.RemainingMs != 600_000 {
		t.Fatalf("default initial time = %d", st.Timer.RemainingMs)
	}
	e.SettingsChanged(h.user, 1, auction.TimerRules{InitialMs: 90_000}, auction.WheelRules{MinMs: 5000, MaxMs: 5000, Dividing: 1}, auction.IntakeRules{})
	h.submit(e, id, cmdReq(auction.CmdTimerReset, auction.ResetTimer{}))
	if st := h.state(e, id); st.Timer.RemainingMs != 90_000 {
		t.Fatalf("initial time after the settings change = %d", st.Timer.RemainingMs)
	}
}

func TestEndAutosaveHistoryAndCustomType(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	e := h.engine("inst-1")

	// A custom type takes its label from the settings (M1-09).
	if _, err := e.Create(ctx, h.user, dto.CreateAuctionRequest{Name: "x", Type: "custom:board-games"}); auction.CodeOf(err) != auction.CodeInvalid {
		t.Fatalf("unknown custom type: %v", err)
	}
	if _, err := h.pool.Exec(ctx, `INSERT INTO streamer_settings (streamer_id, version, settings) VALUES ($1, 1, '{"auctionTypes":[{"id":"board-games","name":"Board games"}]}')`, h.user); err != nil {
		t.Fatal(err)
	}
	sum, err := e.Create(ctx, h.user, dto.CreateAuctionRequest{Name: "Board night", Type: "custom:board-games"})
	if err != nil || sum.TypeLabel != "Board games" {
		t.Fatalf("custom create = %+v, %v", sum, err)
	}
	id := sum.ID
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Catan", Amount: 300}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Azul", Amount: 100}))

	// lots.clear writes the table before it into the autosave slot, in the commit.
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	var lotCount int
	var total int64
	if err := h.pool.QueryRow(ctx, `SELECT lot_count, total FROM saves WHERE streamer_id = $1 AND kind = 'autosave'`, h.user).Scan(&lotCount, &total); err != nil || lotCount != 2 || total != 400 {
		t.Fatalf("autosave after clear: %d lots, total %d, %v", lotCount, total, err)
	}
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Catan", Amount: 300}))
	catan := lotByName(h.state(e, id), "Catan").ID
	sub := newSink()
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	res := h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{WinnerLotID: &catan}))
	sub.waitFor(t, "AuctionEnded", func(f []realtime.ServerMessage) bool { return lastSeq(f) == res.Seq })

	// The row, the final snapshot and the lease are written in the ending commit; the actor
	// unloads, and the auction is read-only from then on (M1-08).
	var status string
	var finalSeq, snaps int64
	var released bool
	if err := h.pool.QueryRow(ctx, `SELECT a.status, a.final_seq, (SELECT count(*) FROM auction_snapshots s WHERE s.auction_id = a.id),
		(SELECT expires_at <= now() FROM auction_leases l WHERE l.auction_id = a.id) FROM auctions a WHERE id = $1`, id).
		Scan(&status, &finalSeq, &snaps, &released); err != nil {
		t.Fatal(err)
	}
	if status != "ended" || finalSeq != res.Seq || snaps != 1 || !released {
		t.Fatalf("after end: status %s, final_seq %d, %d snapshots, released %v", status, finalSeq, snaps, released)
	}
	waitUntil(t, func() bool { return len(e.liveActors()) == 0 })
	if _, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "late"})); auction.CodeOf(err) != auction.CodeEnded {
		t.Fatalf("command after end: %v", err)
	}
	st := h.state(e, id)
	if st.Auction.Status != "ended" || st.Auction.Winner == nil || st.Auction.Winner.LotName != "Catan" || st.Seq != res.Seq {
		t.Fatalf("ended state = %+v", st.Auction)
	}
	h.verify(e, id)
	late := newSink()
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, late); err != nil {
		t.Fatal(err)
	}
	if f := late.all(); len(f) != 1 || f[0].Type != realtime.MsgSnapshot || f[0].Seq != res.Seq {
		t.Fatalf("subscribe to an ended auction: %+v", f)
	}
	if _, table, err := e.Table(ctx, h.user, id); err != nil || len(table) != 1 || table[0].Amount != 300 {
		t.Fatalf("table of an ended auction = %+v, %v", table, err)
	}

	// History: newest first with a cursor; a new live auction is allowed again.
	if cur, _ := e.Current(ctx, h.user); cur != nil {
		t.Fatalf("current after end = %+v", cur)
	}
	second := h.create(e, "Second", "games")
	h.submit(e, second, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	waitUntil(t, func() bool { return len(e.liveActors()) == 0 })
	page, err := e.List(ctx, h.user, "", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != second || page.NextCursor == "" || page.Items[0].Winner == nil || page.Items[0].Winner.Method != "none" {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	page, err = e.List(ctx, h.user, page.NextCursor, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != id || page.NextCursor != "" ||
		page.Items[0].TypeLabel != "Board games" || page.Items[0].Winner.LotName != "Catan" || *page.Items[0].Total != 300 {
		t.Fatalf("second page = %+v, %v", page, err)
	}
	if _, err := e.List(ctx, h.user, "garbage", 1); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad cursor: %v", err)
	}
}
