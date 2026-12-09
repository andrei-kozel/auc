package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/moderators"
	"auc/backend/internal/realtime"
)

// fakeGrants is an engine.Grants keyed by streamer, then user. block, when set, makes Active
// wait for it after counting the call (and after signalling entered).
type fakeGrants struct {
	mu      sync.Mutex
	by      map[string]map[string]moderators.Grant
	calls   int
	err     error
	entered chan struct{}
	block   chan struct{}
}

func (f *fakeGrants) Active(_ context.Context, streamerID string) (map[string]moderators.Grant, error) {
	f.mu.Lock()
	f.calls++
	out := map[string]moderators.Grant{}
	for k, v := range f.by[streamerID] {
		out[k] = v
	}
	err, entered, block := f.err, f.entered, f.block
	f.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		<-block
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (f *fakeGrants) set(streamerID, userID string, p auction.Permission) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.by == nil {
		f.by = map[string]map[string]moderators.Grant{}
	}
	if f.by[streamerID] == nil {
		f.by[streamerID] = map[string]moderators.Grant{}
	}
	f.by[streamerID][userID] = moderators.Grant{UserID: userID, Permissions: p, Version: 1}
}

func (f *fakeGrants) remove(streamerID, userID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.by[streamerID], userID)
}

func (f *fakeGrants) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeGrants) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// grantsEngine is an engine with no database for the access tests: access never touches it.
func grantsEngine(fg *fakeGrants, mod ...func(*Options)) *Engine {
	opts := Options{Grants: fg}
	for _, m := range mod {
		m(&opts)
	}
	return New(nil, testLogger(), nil, opts)
}

func TestAccessStreamerModeratorStranger(t *testing.T) {
	streamer, mod, stranger := uuid.NewString(), uuid.NewString(), uuid.NewString()
	fg := &fakeGrants{}
	fg.set(streamer, streamer, auction.PermPlaceBids) // the streamer's own row never limits them
	perms := auction.PermPlaceBids | auction.PermDelete | auction.PermViewAmounts
	fg.set(streamer, mod, perms)
	e := grantsEngine(fg)
	ctx := context.Background()

	got, err := e.access(ctx, streamer, streamer)
	if want := (auction.Actor{Kind: auction.ActorStreamer, ID: streamer, Permissions: auction.AllPermissions}); err != nil || got != want {
		t.Fatalf("streamer = %+v, %v; want %+v", got, err, want)
	}
	got, err = e.access(ctx, streamer, mod)
	if want := (auction.Actor{Kind: auction.ActorModerator, ID: mod, Permissions: perms}); err != nil || got != want {
		t.Fatalf("moderator = %+v, %v; want %+v", got, err, want)
	}
	if got, err := e.access(ctx, streamer, stranger); !errors.Is(err, ErrForbidden) || got != (auction.Actor{}) {
		t.Fatalf("stranger = %+v, %v; want ErrForbidden", got, err)
	}
	// A moderator of one streamer is a stranger to another.
	if _, err := e.access(ctx, stranger, mod); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator on another streamer: %v", err)
	}

	// Without Grants only the streamer is admitted, and nothing is loaded.
	plain := New(nil, testLogger(), nil, Options{})
	if got, err := plain.access(ctx, streamer, streamer); err != nil || got.Kind != auction.ActorStreamer {
		t.Fatalf("no Grants, streamer = %+v, %v", got, err)
	}
	if _, err := plain.access(ctx, streamer, mod); !errors.Is(err, ErrForbidden) {
		t.Fatalf("no Grants, moderator: %v", err)
	}
}

func TestAccessCacheTTLAndGrantsChanged(t *testing.T) {
	streamer, mod := uuid.NewString(), uuid.NewString()
	fg := &fakeGrants{}
	fg.set(streamer, mod, auction.PermEditLots)
	clock := &testClock{}
	e := grantsEngine(fg, func(o *Options) { o.Now = clock.now })
	ctx := context.Background()
	reloads := func() float64 { return counterValue(t, e.m.grantsReloads) }

	for range 2 {
		if _, err := e.access(ctx, streamer, mod); err != nil {
			t.Fatal(err)
		}
	}
	if n := fg.callCount(); n != 1 || reloads() != 1 {
		t.Fatalf("two accesses within the TTL: %d loads, %v reloads counted; want 1", n, reloads())
	}
	clock.add(29 * time.Second)
	if _, err := e.access(ctx, streamer, mod); err != nil || fg.callCount() != 1 {
		t.Fatalf("at 29 s: %v, %d loads; want the cached entry", err, fg.callCount())
	}
	clock.add(2 * time.Second) // 31 s after the load
	if _, err := e.access(ctx, streamer, mod); err != nil || fg.callCount() != 2 {
		t.Fatalf("past the TTL: %v, %d loads; want a reload", err, fg.callCount())
	}

	// A revoke is seen at once after GrantsChanged, not after the TTL.
	fg.remove(streamer, mod)
	if _, err := e.access(ctx, streamer, mod); err != nil {
		t.Fatalf("before GrantsChanged the cache still admits: %v", err)
	}
	e.GrantsChanged(streamer)
	if _, err := e.access(ctx, streamer, mod); !errors.Is(err, ErrForbidden) || fg.callCount() != 3 {
		t.Fatalf("after GrantsChanged: %v, %d loads; want ErrForbidden from a reload", err, fg.callCount())
	}
	if reloads() != 3 {
		t.Fatalf("auc_grants_reloads_total = %v, want 3", reloads())
	}
}

// A load that started before GrantsChanged is not stored: the next access loads again.
// GrantsChanged does not wait for a load in flight.
func TestAccessLoadRacingGrantsChangedIsNotStored(t *testing.T) {
	streamer, mod := uuid.NewString(), uuid.NewString()
	fg := &fakeGrants{entered: make(chan struct{}, 1), block: make(chan struct{})}
	fg.set(streamer, mod, auction.PermEditLots)
	e := grantsEngine(fg)
	ctx := context.Background()

	done := make(chan error, 1)
	go func() { _, err := e.access(ctx, streamer, mod); done <- err }()
	<-fg.entered // the load is in Active, holding the old grants
	fg.remove(streamer, mod)
	changed := make(chan struct{})
	go func() { e.GrantsChanged(streamer); close(changed) }()
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("GrantsChanged blocked behind a load")
	}
	fg.mu.Lock()
	release := fg.block
	fg.entered, fg.block = nil, nil // later loads run straight through
	fg.mu.Unlock()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("the racing access answers from what it loaded: %v", err)
	}
	if _, err := e.access(ctx, streamer, mod); !errors.Is(err, ErrForbidden) || fg.callCount() != 2 {
		t.Fatalf("after the race: %v, %d loads; want ErrForbidden from a fresh load", err, fg.callCount())
	}
}

func TestModeratorSubmitsAndReads(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Team", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.PermPlaceBids|auction.PermEditLots|auction.PermViewAmounts)
	ctx := context.Background()

	res, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by mod"}))
	if err != nil {
		t.Fatalf("moderator lot.add: %v", err)
	}
	var kind, actorID string
	if err := h.pool.QueryRow(ctx, `SELECT actor_kind, actor_id::text FROM auction_events WHERE auction_id = $1 AND seq = $2`, id, res.Seq).Scan(&kind, &actorID); err != nil {
		t.Fatal(err)
	}
	if kind != string(auction.ActorModerator) || actorID != mod {
		t.Fatalf("event actor = %s %s, want moderator %s", kind, actorID, mod)
	}
	st, err := e.State(ctx, mod, id)
	if err != nil || lotByName(st, "by mod").ID == "" {
		t.Fatalf("moderator state: %v, lots %+v", err, st.Lots)
	}
	s := newSink()
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: mod}, id, 0, s)
	if err != nil {
		t.Fatalf("moderator subscribe: %v", err)
	}
	t.Cleanup(cancel)
	if m := s.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })[0]; m.Type != realtime.MsgSnapshot || m.Seq != res.Seq {
		t.Fatalf("first frame = %+v, want a snapshot at %d", m, res.Seq)
	}
	if v, err := e.Verify(ctx, mod, id); err != nil || !v.OK {
		t.Fatalf("moderator verify: %+v, %v", v, err)
	}
}

func TestModeratorWithoutViewAmountsCannotRead(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Helpers", "games")
	helper := h.newStreamer("")
	fg.set(h.user, helper, auction.Presets[auction.PresetHelper])
	ctx := context.Background()

	if _, err := e.State(ctx, helper, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.Verify(ctx, helper, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("verify: %v", err)
	}
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: helper}, id, 0, newSink()); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("subscribe: %v", err)
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 3 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want 3", n)
	}
	if _, err := e.Submit(ctx, helper, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by helper"})); err != nil {
		t.Fatalf("helper lot.add: %v", err)
	}
	if lotByName(h.state(e, id), "by helper").ID == "" {
		t.Fatal("the helper's lot is missing")
	}
}

func TestStrangerStillForbiddenWithGrants(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Private", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.AllPermissions)
	stranger := h.newStreamer("")
	ctx := context.Background()

	if _, err := e.Submit(ctx, stranger, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("submit: %v", err)
	}
	if _, err := e.State(ctx, stranger, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: stranger}, id, 0, newSink()); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("subscribe: %v", err)
	}
	var leases int
	if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM auction_leases WHERE auction_id = $1`, id).Scan(&leases); err != nil {
		t.Fatal(err)
	}
	if leases != 0 || len(e.liveActors()) != 0 {
		t.Fatalf("a stranger activated the auction (%d leases, %d actors)", leases, len(e.liveActors()))
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("command")); n != 1 {
		t.Fatalf("auc_forbidden_total{kind=command} = %v, want 1", n)
	}

	// Saves and redemptions stay the streamer's own, even for a moderator with every permission.
	if _, _, err := e.Table(ctx, mod, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator table: %v", err)
	}
	if _, err := e.SubmitCommand(ctx, mod, id, "refund-1", auction.RefundCommand([]string{uuid.NewString()})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator SubmitCommand: %v", err)
	}
	if _, _, err := e.RedemptionGroups(ctx, mod, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator RedemptionGroups: %v", err)
	}
	if _, _, err := e.Table(ctx, h.user, id); err != nil {
		t.Fatalf("streamer table: %v", err)
	}
}

func TestGrantsLoadErrorIsNotAdmission(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Flaky", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.AllPermissions)
	down := errors.New("grants store down")
	fg.setErr(down)
	ctx := context.Background()

	if got, err := e.access(ctx, h.user, mod); !errors.Is(err, down) {
		t.Fatalf("access = %+v, %v; want the load error", got, err)
	}
	if res, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); err == nil {
		t.Fatalf("submit succeeded with grants unavailable: %+v", res)
	}
	// The streamer needs no grants.
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by streamer"}))
	// A failed load is not cached.
	fg.setErr(nil)
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "y"})); err != nil {
		t.Fatalf("submit after recovery: %v", err)
	}
}
