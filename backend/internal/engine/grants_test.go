package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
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

// set grants userID p on streamerID's auctions, keeping the name setNamed gave them.
func (f *fakeGrants) set(streamerID, userID string, p auction.Permission) {
	f.mu.Lock()
	name := f.by[streamerID][userID].Name
	f.mu.Unlock()
	f.setNamed(streamerID, userID, name, p)
}

// setNamed is set with the user's name, as moderators.Store.Active returns it; with userID ==
// streamerID it is the streamer's own row.
func (f *fakeGrants) setNamed(streamerID, userID, name string, p auction.Permission) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.by == nil {
		f.by = map[string]map[string]moderators.Grant{}
	}
	if f.by[streamerID] == nil {
		f.by[streamerID] = map[string]moderators.Grant{}
	}
	f.by[streamerID][userID] = moderators.Grant{UserID: userID, Name: name, Permissions: p, Version: 1}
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

// A moderator without View amounts reads the live auction in the masked audience
// (m4-design §6.3): state, snapshot, live events and a resume carry no bid amount, while lot
// totals stay. Verify, which replays the whole log, stays with View amounts.
func TestModeratorWithoutViewAmountsReadsMasked(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Helpers", "games")
	helper := h.newStreamer("")
	fg.set(h.user, helper, auction.Presets[auction.PresetHelper]&^auction.PermViewAmounts)
	ctx := context.Background()
	first := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "before", Amount: 300}))

	st, err := e.State(ctx, helper, id)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	assertNoAmounts(t, "helper state", mustJSON(t, st))
	if l := lotByName(st, "before"); l.Total != 300 || len(l.Bids) != 1 {
		t.Fatalf("helper lot = %+v, want total 300 and its bid", l)
	}
	if full := lotByName(h.state(e, id), "before"); full.Bids[0].Amount == nil {
		t.Fatal("the streamer's state lost its amounts")
	}
	if _, err := e.Verify(ctx, helper, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("verify: %v", err)
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 1 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want 1 (verify)", n)
	}

	helperSink, streamerSink, resumeSink := newSink(), newSink(), newSink()
	for who, s := range map[string]*sink{helper: helperSink, h.user: streamerSink} {
		cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: who}, id, 0, s)
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		t.Cleanup(cancel)
		s.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	}
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, auction.AddPendingBid{Nickname: "v", Amount: 70}))
	for _, s := range []*sink{helperSink, streamerSink} {
		s.waitFor(t, "events", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	}
	for i, raw := range helperSink.raw() {
		assertNoAmounts(t, fmt.Sprintf("helper frame %d", i), raw)
	}
	if raws := streamerSink.raw(); !hasAmount(t, raws[0]) || !hasAmount(t, raws[1]) {
		t.Fatalf("the streamer's frames lost their amounts: %s", raws)
	}

	// A moderator's resume gets a snapshot (their grant may have changed while away), masked.
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: helper}, id, first.Seq-1, resumeSink)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	t.Cleanup(cancel)
	frames := resumeSink.waitFor(t, "resume", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	if frames[0].Type != realtime.MsgSnapshot {
		t.Fatalf("resume frame = %+v, want a snapshot", frames[0])
	}
	assertNoAmounts(t, "helper resume", resumeSink.raw()[0])

	if _, err := e.Submit(ctx, helper, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by helper"})); err != nil {
		t.Fatalf("helper lot.add: %v", err)
	}
	if lotByName(h.state(e, id), "by helper").ID == "" {
		t.Fatal("the helper's lot is missing")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// amountPaths returns where the JSON document data carries a bid amount field.
func amountPaths(t *testing.T, data []byte) []string {
	t.Helper()
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if k == "amount" || k == "originalAmount" || k == "currency" {
					out = append(out, path+"."+k)
				}
				walk(c, path+"."+k)
			}
		case []any:
			for _, c := range x {
				walk(c, path+"[]")
			}
		}
	}
	walk(doc, "$")
	return out
}

func assertNoAmounts(t *testing.T, what string, data []byte) {
	t.Helper()
	if p := amountPaths(t, data); len(p) > 0 {
		t.Errorf("%s carries amounts at %v: %s", what, p, data)
	}
}

func hasAmount(t *testing.T, data []byte) bool { return len(amountPaths(t, data)) > 0 }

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
	// Activate while the store is up: activation itself needs the grants (TestActivationLoadsGrants).
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"}))
	down := errors.New("grants store down")
	fg.setErr(down)
	ctx := context.Background()

	if got, err := e.access(ctx, h.user, mod); !errors.Is(err, down) {
		t.Fatalf("access = %+v, %v; want the load error", got, err)
	}
	if res, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, down) {
		t.Fatalf("submit with grants unavailable = %+v, %v; want the load error", res, err)
	}
	// The streamer needs no grants.
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by streamer"}))
	// A failed load is not cached.
	fg.setErr(nil)
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "y"})); err != nil {
		t.Fatalf("submit after recovery: %v", err)
	}
}

// The batch decides a moderator's command with their permissions: a Helper (no Delete)
// cannot delete a lot, but can add one.
func TestModeratorWithoutDeleteIsForbidden(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Helpers", "games")
	helper := h.newStreamer("")
	fg.set(h.user, helper, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by streamer"})) // activates
	lot := lotByName(h.state(e, id), "by streamer")
	ctx := context.Background()

	_, err := e.Submit(ctx, helper, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: lot.ID}))
	if auction.CodeOf(err) != auction.CodeForbidden {
		t.Fatalf("helper lot.delete: %v, want the domain forbidden", err)
	}
	if lotByName(h.state(e, id), "by streamer").ID == "" {
		t.Fatal("the helper deleted the lot")
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("command")); n != 1 {
		t.Fatalf("auc_forbidden_total{kind=command} = %v, want 1", n)
	}
	if _, err := e.Submit(ctx, helper, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by helper"})); err != nil {
		t.Fatalf("helper lot.add: %v", err)
	}
}

// A command admitted by the cache and waiting in the mailbox when its sender is revoked is
// decided with the reloaded grants: forbidden. GrantsChanged does not block on a full ctl.
// The refusal is not cached: re-granted, the same clientCmdId is decided again.
func TestRevokeAppliesToTheMailbox(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg; o.Control = 1 })
	id := h.create(e, "Revoke", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})) // activates
	ctx := context.Background()
	a := e.liveActors()[0]
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "before"})); err != nil {
		t.Fatalf("moderator before the revoke: %v", err)
	}

	entered, release := make(chan struct{}), make(chan struct{})
	go func() { _ = a.query(ctx, func(*actor) { close(entered); <-release }) }()
	<-entered
	select {
	case a.ctl <- func(*actor) {}:
	default:
		t.Fatal("ctl is not empty")
	}

	req := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by mod"})
	done := make(chan error, 1)
	go func() { _, err := e.Submit(ctx, mod, id, req); done <- err }()
	waitUntil(t, func() bool { return len(a.mailbox) == 1 })

	fg.remove(h.user, mod)
	changed := make(chan struct{})
	go func() { e.GrantsChanged(h.user); close(changed) }()
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("GrantsChanged blocked on a full ctl")
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrForbidden) {
		t.Fatalf("the queued command: %v, want ErrForbidden", err)
	}
	if lotByName(h.state(e, id), "by mod").ID != "" {
		t.Fatal("the revoked moderator's lot was added")
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("command")); n != 1 {
		t.Fatalf("auc_forbidden_total{kind=command} = %v, want 1", n)
	}

	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	e.GrantsChanged(h.user)
	if _, err := e.Submit(ctx, mod, id, req); err != nil {
		t.Fatalf("the same clientCmdId after a re-grant: %v", err)
	}
	if lotByName(h.state(e, id), "by mod").ID == "" {
		t.Fatal("the re-granted moderator's lot is missing")
	}
}

// With room in ctl the reload is queued there, but the queued command must still not be
// decided before it: the run loop may pick the mailbox first (ledger R5).
func TestRevokeAppliesToTheMailboxWithRoomInCtl(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Revoke", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})) // activates
	ctx := context.Background()
	a := e.liveActors()[0]
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "before"})); err != nil {
		t.Fatalf("moderator before the revoke: %v", err)
	}

	entered, release := make(chan struct{}), make(chan struct{})
	go func() { _ = a.query(ctx, func(*actor) { close(entered); <-release }) }()
	<-entered
	done := make(chan error, 1)
	go func() {
		_, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by mod"}))
		done <- err
	}()
	waitUntil(t, func() bool { return len(a.mailbox) == 1 })
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user)
	if len(a.ctl) != 1 {
		t.Fatalf("ctl holds %d, want the reload queued", len(a.ctl))
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrForbidden) {
		t.Fatalf("the queued command: %v, want ErrForbidden", err)
	}
	if lotByName(h.state(e, id), "by mod").ID != "" {
		t.Fatal("the revoked moderator's lot was added")
	}
}

// A failed reload of the actor's grants fails the batch (never decides with stale grants)
// until a reload succeeds.
func TestGrantsReloadFailureFailsTheBatch(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Flaky", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})) // activates
	ctx := context.Background()
	a := e.liveActors()[0]

	down := errors.New("grants store down")
	fg.setErr(down)
	e.GrantsChanged(h.user)
	if err := a.query(ctx, func(*actor) {}); err != nil { // the reload in ctl has run
		t.Fatal(err)
	}
	if !a.grantsDirty.Load() {
		t.Fatal("a failed reload left grantsDirty unset")
	}
	// The access cache may still admit the moderator (here: loaded while the store was up);
	// the batch must not decide with the actor's stale grants.
	fg.setErr(nil)
	if _, err := e.access(ctx, h.user, mod); err != nil {
		t.Fatal(err)
	}
	fg.setErr(down)
	seq := h.state(e, id).Seq
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("moderator command with grants unavailable: %v, want ErrUnavailable", err)
	}
	if got := h.state(e, id).Seq; got != seq {
		t.Fatalf("seq %d after a failed batch, want %d", got, seq)
	}

	fg.setErr(nil)
	e.GrantsChanged(h.user)
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "y"})); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
}

// Activation loads the grants; when that fails, nothing is registered and the lease is
// released.
func TestActivationLoadsGrants(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Cold", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	down := errors.New("grants store down")
	fg.setErr(down)
	ctx := context.Background()

	if _, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, down) {
		t.Fatalf("submit with grants unavailable at activation: %v, want the load error", err)
	}
	if n := len(e.liveActors()); n != 0 {
		t.Fatalf("%d actors registered after a failed activation", n)
	}
	var released bool
	if err := h.pool.QueryRow(ctx, `SELECT expires_at <= now() FROM auction_leases WHERE auction_id = $1`, id).Scan(&released); err != nil || !released {
		t.Fatalf("lease released = %v, %v", released, err)
	}

	fg.setErr(nil)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "y"}))
	a := e.liveActors()[0]
	var ok bool
	if err := a.query(ctx, func(a *actor) { _, ok = a.actorFor(mod) }); err != nil || !ok {
		t.Fatalf("the actor's grants after activation: moderator admitted %v, %v", ok, err)
	}
}

// A grant change committed while an activation is loading (before the actor is registered,
// so GrantsChanged cannot reach it) is not lost: the actor reloads before its first batch.
func TestGrantsChangedDuringActivationIsNotLost(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{entered: make(chan struct{}, 1), block: make(chan struct{})}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Race", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	ctx := context.Background()

	done := make(chan error, 1)
	go func() {
		_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"}))
		done <- err
	}()
	select {
	case <-fg.entered: // activation is loading the grants, still holding the moderator's
	case <-time.After(5 * time.Second):
		t.Fatal("activation did not load the grants")
	}
	fg.mu.Lock()
	release := fg.block
	fg.entered, fg.block = nil, nil
	fg.mu.Unlock()
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user) // no actor registered yet
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	a := e.liveActors()[0]
	var ok bool
	if err := a.query(ctx, func(a *actor) { _, ok = a.actorFor(mod) }); err != nil || ok {
		t.Fatalf("after the first batch the revoked moderator is admitted: %v, %v", ok, err)
	}
}

// rateAuction is an auction with n moderators holding every permission (the rate tests are
// about buckets, not permissions: ledger R1), activated by the streamer's first lot.
func rateAuction(t *testing.T, n int, mod func(*Options)) (h *harness, e *Engine, fg *fakeGrants, id string, mods []string) {
	t.Helper()
	h = newHarness(t)
	fg = &fakeGrants{}
	e = h.engine("inst-1", func(o *Options) { o.Grants = fg; mod(o) })
	id = h.create(e, "Rates", "games")
	for range n {
		m := h.newStreamer("")
		fg.set(h.user, m, auction.AllPermissions)
		mods = append(mods, m)
	}
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"}))
	return h, e, fg, id, mods
}

func clearAs(e *Engine, userID, id string) error {
	_, err := e.Submit(context.Background(), userID, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	return err
}

// A moderator who spends their heavy bucket does not spend the streamer's (m4-design §6.5).
func TestModeratorBucketDoesNotSlowTheStreamer(t *testing.T) {
	h, e, _, id, mods := rateAuction(t, 1, func(o *Options) { o.HeavyBurst, o.HeavyEvery = 1, time.Hour })
	if err := clearAs(e, mods[0], id); err != nil {
		t.Fatalf("moderator's first clear: %v", err)
	}
	if err := clearAs(e, mods[0], id); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("moderator's second clear: %v, want rate limited", err)
	}
	if err := clearAs(e, h.user, id); err != nil {
		t.Fatalf("streamer's clear after the moderator spent theirs: %v", err)
	}
}

// Moderators together draw from the ceiling, 3× one user's burst: the fourth is refused
// although their own bucket is full. The streamer's bucket is not part of the ceiling.
func TestModeratorsShareTheCeiling(t *testing.T) {
	h, e, _, id, mods := rateAuction(t, 4, func(o *Options) { o.HeavyBurst, o.HeavyEvery = 1, time.Hour })
	for i, m := range mods[:3] {
		if err := clearAs(e, m, id); err != nil {
			t.Fatalf("moderator %d's clear: %v", i, err)
		}
	}
	err := clearAs(e, mods[3], id)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("fourth moderator's clear: %v, want rate limited by the ceiling", err)
	}
	// The ceiling's next token comes in HeavyEvery/3 = 20 minutes.
	if secs, ok := RetryAfterSeconds(err); !ok || secs < 1199 || secs > 1200 {
		t.Fatalf("Retry-After = %d (%v), want 1200", secs, ok)
	}
	if err := clearAs(e, h.user, id); err != nil {
		t.Fatalf("streamer's clear with the ceiling spent: %v", err)
	}
}

// Undo credits are their earner's: a moderator whose undo bucket is empty cannot spend the
// credits the streamer's heavy commands earned.
func TestUndoCreditsArePerUser(t *testing.T) {
	h, e, _, id, mods := rateAuction(t, 1, func(o *Options) {
		o.HeavyBurst, o.HeavyEvery = 2, time.Hour
		o.UndoBurst, o.UndoEvery = 1, time.Hour
	})
	ctx := context.Background()
	mod := mods[0]
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{})) // the streamer earns a credit
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("streamer's credits after a clear = %d, want 1", n)
	}
	addLot := func(name string) int64 {
		res, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
		if err != nil {
			t.Fatalf("moderator lot.add: %v", err)
		}
		return res.FirstSeq
	}
	undo := func(seq int64) error {
		_, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{seq}}))
		return err
	}
	if err := undo(addLot("b")); err != nil { // the moderator's only undo token
		t.Fatalf("moderator's first undo: %v", err)
	}
	if err := undo(addLot("c")); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("moderator's undo with an empty bucket and no credits: %v, want rate limited", err)
	}
	if n := undoCredits(t, e, id); n != 1 {
		t.Fatalf("streamer's credits after the moderator's undos = %d, want 1", n)
	}
}

// A moderator refused by the ceiling keeps their own token: once the ceiling refills (every
// HeavyEvery/3), their next clear goes through without waiting HeavyEvery for their bucket.
// HeavyEvery is 3 s: the four clears must land within the ceiling's 1 s refill, and the
// refill comes well inside waitUntil's 5 s.
func TestCeilingRefusalRefundsTheUserToken(t *testing.T) {
	_, e, _, id, mods := rateAuction(t, 4, func(o *Options) { o.HeavyBurst, o.HeavyEvery = 1, 3*time.Second })
	ctx := context.Background()
	a := e.liveActors()[0]
	for i, m := range mods[:3] {
		if err := clearAs(e, m, id); err != nil {
			t.Fatalf("moderator %d's clear: %v", i, err)
		}
	}
	last := mods[3]
	if err := clearAs(e, last, id); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("fourth moderator's clear: %v, want rate limited by the ceiling", err)
	}
	var own float64
	if err := a.query(ctx, func(a *actor) { own = a.users[last].heavy.Tokens() }); err != nil {
		t.Fatal(err)
	}
	if own < 1 {
		t.Fatalf("the refused moderator's heavy bucket holds %.2f tokens, want 1 (given back)", own)
	}
	waitUntil(t, func() bool {
		var n float64
		if err := a.query(ctx, func(a *actor) { n = a.ceiling.heavy.Tokens() }); err != nil {
			t.Fatal(err)
		}
		return n >= 1
	})
	if err := clearAs(e, last, id); err != nil {
		t.Fatalf("the refused moderator's clear once the ceiling refilled: %v", err)
	}
}

// Buckets exist only for admitted users: a reload drops those of a revoked moderator.
func TestRevokedUserBucketsAreDropped(t *testing.T) {
	h, e, fg, id, mods := rateAuction(t, 2, func(*Options) {})
	ctx := context.Background()
	for _, m := range mods {
		if _, err := e.Submit(ctx, m, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "by " + m})); err != nil {
			t.Fatal(err)
		}
	}
	a := e.liveActors()[0]
	has := func() (streamer, revoked, kept bool, n int) {
		t.Helper()
		if err := a.query(ctx, func(a *actor) {
			_, streamer = a.users[h.user]
			_, revoked = a.users[mods[0]]
			_, kept = a.users[mods[1]]
			n = len(a.users)
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if s, r, k, n := has(); !s || !r || !k || n != 3 {
		t.Fatalf("before the revoke: streamer %v, moderators %v %v, %d buckets; want all 3", s, r, k, n)
	}
	fg.remove(h.user, mods[0])
	e.GrantsChanged(h.user) // the reload runs in ctl, before the query below
	if s, r, k, n := has(); !s || r || !k || n != 2 {
		t.Fatalf("after the revoke: streamer %v, revoked %v, kept %v, %d buckets; want the revoked one dropped", s, r, k, n)
	}
}

// subscribeBoth subscribes a Cohost moderator (named "Cohost") and the streamer (named
// "Streamer") to a fresh auction.
func subscribeBoth(t *testing.T, mods ...func(*Options)) (h *harness, e *Engine, fg *fakeGrants, id, mod string, modSink, streamerSink *sink) {
	t.Helper()
	h = newHarness(t)
	fg = &fakeGrants{}
	e = h.engine("inst-1", func(o *Options) {
		o.Grants = fg
		for _, m := range mods {
			m(o)
		}
	})
	id = h.create(e, "Subs", "games")
	mod = h.newStreamer("")
	// The streamer's own row, as moderators.Store.Active returns it, names the streamer.
	fg.setNamed(h.user, h.user, "Streamer", auction.AllPermissions)
	fg.setNamed(h.user, mod, "Cohost", auction.Presets[auction.PresetCohost])
	ctx := context.Background()
	modSink, streamerSink = newSink(), newSink()
	for who, s := range map[string]*sink{mod: modSink, h.user: streamerSink} {
		cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: who}, id, 0, s)
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		t.Cleanup(cancel)
		s.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	}
	return
}

// grantsApplied waits until the actor has run the reload queued by GrantsChanged.
func grantsApplied(t *testing.T, e *Engine, id, userID string) {
	t.Helper()
	a, _, _, err := e.get(context.Background(), id, userID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.query(context.Background(), func(*actor) {}); err != nil {
		t.Fatal(err)
	}
}

func assertDropped(t *testing.T, h *harness, e *Engine, id string, modSink, streamerSink *sink) {
	t.Helper()
	frames := modSink.waitFor(t, "forbidden frame", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	want := realtime.ServerMessage{Type: realtime.MsgError, AuctionID: id, Code: realtime.ErrCodeForbidden, Message: "not allowed"}
	if len(frames) != 2 || frames[1].Type != want.Type || frames[1].AuctionID != want.AuctionID || frames[1].Code != want.Code || frames[1].Message != want.Message {
		t.Fatalf("moderator frames = %+v, want snapshot then %+v", frames, want)
	}
	before := len(streamerSink.all())
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "after drop"}))
	streamerSink.waitFor(t, "streamer frame", func(f []realtime.ServerMessage) bool { return len(f) > before })
	// The streamer's frame can arrive while the actor is still publishing: let the batch
	// finish (a query runs only between batches) before counting the moderator's frames.
	grantsApplied(t, e, id, h.user)
	if n := len(modSink.all()); n != 2 {
		t.Fatalf("the dropped subscription got %d frames, want 2", n)
	}
	if ids := modSink.endedIDs(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("Ended calls = %v, want one for %s", ids, id)
	}
	if ids := streamerSink.endedIDs(); len(ids) != 0 {
		t.Fatalf("the streamer's subscription was ended: %v", ids)
	}
}

func TestRevokeDropsTheModeratorsSubscription(t *testing.T) {
	h, e, fg, id, mod, modSink, streamerSink := subscribeBoth(t)
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	assertDropped(t, h, e, id, modSink, streamerSink)
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 1 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want 1 (the dropped subscription)", n)
	}
}

// Losing View amounts keeps the subscription and re-snapshots it in the masked audience;
// regaining it re-snapshots in the full one (m4-design §6.2, §6.3).
func TestToggledViewAmountsReSnapshots(t *testing.T) {
	h, e, fg, id, mod, modSink, streamerSink := subscribeBoth(t)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "paid", Amount: 40}))
	modSink.waitFor(t, "events", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	if !hasAmount(t, modSink.raw()[1]) {
		t.Fatal("the co-host's events lack amounts")
	}

	fg.set(h.user, mod, auction.Presets[auction.PresetModerator]&^auction.PermViewAmounts)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	frames := modSink.waitFor(t, "masked snapshot", func(f []realtime.ServerMessage) bool { return len(f) >= 3 })
	if frames[2].Type != realtime.MsgSnapshot {
		t.Fatalf("frame after losing View amounts = %+v, want a snapshot", frames[2])
	}
	assertNoAmounts(t, "masked snapshot", modSink.raw()[2])
	if frames[2].State.Viewer.Role != dto.RoleModerator || slices.Contains(frames[2].State.Viewer.Permissions, string(auction.PermissionNameViewAmounts)) {
		t.Fatalf("masked snapshot viewer = %+v", frames[2].State.Viewer)
	}
	if ids := modSink.endedIDs(); len(ids) != 0 {
		t.Fatalf("the subscription was ended: %v", ids)
	}

	before := len(streamerSink.all())
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, auction.AddPendingBid{Nickname: "v", Amount: 9}))
	streamerSink.waitFor(t, "streamer events", func(f []realtime.ServerMessage) bool { return len(f) > before })
	frames = modSink.waitFor(t, "masked events", func(f []realtime.ServerMessage) bool { return len(f) >= 4 })
	if frames[3].Type != realtime.MsgEvents {
		t.Fatalf("frame = %+v, want events", frames[3])
	}
	assertNoAmounts(t, "masked events", modSink.raw()[3])
	if !hasAmount(t, streamerSink.raw()[len(streamerSink.raw())-1]) {
		t.Fatal("the streamer's events lost their amounts")
	}

	// A change that keeps the audience sends no snapshot.
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper]&^auction.PermViewAmounts)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	if n := len(modSink.all()); n != 4 {
		t.Fatalf("frames after a same-audience change = %d, want 4", n)
	}

	fg.set(h.user, mod, auction.Presets[auction.PresetCohost])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	frames = modSink.waitFor(t, "full snapshot", func(f []realtime.ServerMessage) bool { return len(f) >= 5 })
	if frames[4].Type != realtime.MsgSnapshot || !hasAmount(t, modSink.raw()[4]) {
		t.Fatalf("frame after regaining View amounts = %+v, want a snapshot with amounts", frames[4])
	}
}

// A subscription admitted from the engine's stale cache and added after the reload is
// refused by the actor itself.
func TestSubscribeAdmittedFromStaleCacheIsRefusedByTheActor(t *testing.T) {
	h, e, fg, id, mod, _, _ := subscribeBoth(t)
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	a, _, _, err := e.get(context.Background(), id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	s := newSink()
	sub := &subscription{s: s, userID: mod, audience: audienceFull}
	var subErr error
	if err := a.query(context.Background(), func(a *actor) { subErr = a.subscribe(sub, 0) }); err != nil || subErr != nil {
		t.Fatalf("query %v, subscribe %v", err, subErr)
	}
	frames := s.all()
	if len(frames) != 1 || frames[0].Type != realtime.MsgError || frames[0].Code != realtime.ErrCodeForbidden {
		t.Fatalf("frames = %+v, want one forbidden error", frames)
	}
	if ids := s.endedIDs(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("Ended calls = %v, want one for %s", ids, id)
	}
	_ = a.query(context.Background(), func(a *actor) {
		if _, ok := a.subs[sub]; ok {
			t.Error("the refused subscription was added")
		}
	})
	// One for the subscription the reload dropped, one for the actor's refusal.
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 2 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want 2", n)
	}
}

// A read admitted from the engine's cache is checked again by the actor's own grants: here
// the actor has reloaded (the grant is gone) while the cache, never told, still admits.
func TestReadAdmittedFromStaleCacheIsRefusedByTheActor(t *testing.T) {
	h, e, fg, id, mod, _, _ := subscribeBoth(t)
	ctx := context.Background()
	a, _, _, err := e.get(ctx, id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	fg.remove(h.user, mod)
	var reloaded bool
	if err := a.query(ctx, func(a *actor) { reloaded = a.reloadGrants() }); err != nil || !reloaded {
		t.Fatalf("reload: %v, %v", err, reloaded)
	}
	if _, _, who, err := e.get(ctx, id, mod); err != nil || !canRead(who) {
		t.Fatalf("the cache no longer admits the moderator (%+v, %v): the test proves nothing", who, err)
	}
	before := counterValue(t, e.m.forbidden.WithLabelValues("read"))
	if _, err := e.State(ctx, mod, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("state: %v, want ErrForbidden", err)
	}
	if _, err := e.Verify(ctx, mod, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("verify: %v, want ErrForbidden", err)
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != before+2 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want %v", n, before+2)
	}
	if _, err := e.State(ctx, h.user, id); err != nil {
		t.Fatalf("the streamer's state: %v", err)
	}
}

// A read applies a pending grants change on the actor before its check, as a subscribe does:
// a moderator the actor has not loaded yet is admitted after the reload; a failed reload is
// unavailable, not forbidden. Nothing else reloads the actor here: no ctl message is sent
// (the flag is set directly) and the idle check is an hour away.
func TestReadReloadsStaleActorGrants(t *testing.T) {
	h, e, fg, id, mod, _, _ := subscribeBoth(t, func(o *Options) { o.IdleCheck = time.Hour })
	ctx := context.Background()
	a, _, _, err := e.get(ctx, id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	newMod := h.newStreamer("")
	fg.setNamed(h.user, newMod, "New", auction.Presets[auction.PresetCohost])
	e.grants.mu.Lock()
	delete(e.grants.entries, h.user) // the cache reloads and admits newMod; the actor is not told
	e.grants.mu.Unlock()
	if _, ok := a.actorForQuery(t, newMod); ok {
		t.Fatal("the actor already knows the new moderator: the test proves nothing")
	}
	a.grantsDirty.Store(true)
	if _, err := e.State(ctx, newMod, id); err != nil {
		t.Fatalf("state of the new moderator: %v", err)
	}
	if a.grantsDirty.Load() {
		t.Fatal("grantsDirty still set after the read")
	}

	fg.setErr(errors.New("db down"))
	a.grantsDirty.Store(true)
	if _, err := e.State(ctx, mod, id); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("state with a failed reload: %v, want ErrUnavailable", err)
	}
	// Grants never decide the streamer: their read goes on.
	if _, err := e.State(ctx, h.user, id); err != nil {
		t.Fatalf("the streamer's state with a failed reload: %v", err)
	}
}

// actorForQuery is a.actorFor(userID), asked in the actor goroutine.
func (a *actor) actorForQuery(t *testing.T, userID string) (auction.Actor, bool) {
	t.Helper()
	var (
		who auction.Actor
		ok  bool
	)
	if err := a.query(context.Background(), func(a *actor) { who, ok = a.actorFor(userID) }); err != nil {
		t.Fatal(err)
	}
	return who, ok
}

// A pending grants change is applied before a subscription is admitted; a failed reload
// refuses it.
func TestSubscribeWithDirtyGrantsReloadsOrRefuses(t *testing.T) {
	h, e, fg, id, mod, _, _ := subscribeBoth(t)
	a, _, _, err := e.get(context.Background(), id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	fg.setErr(errors.New("db down"))
	var subErr error
	s := newSink()
	sub := &subscription{s: s, userID: mod, audience: audienceFull}
	_ = a.query(context.Background(), func(a *actor) {
		a.grantsDirty.Store(true)
		subErr = a.subscribe(sub, 0)
	})
	if !errors.Is(subErr, errGrantsStale) || len(s.all()) != 0 {
		t.Fatalf("subscribe = %v, frames %+v; want errGrantsStale and no frames", subErr, s.all())
	}
	fg.setErr(nil)
	fg.remove(h.user, mod)
	_ = a.query(context.Background(), func(a *actor) { subErr = a.subscribe(sub, 0) })
	if subErr != nil {
		t.Fatalf("subscribe after recovery: %v", subErr)
	}
	if f := s.all(); len(f) != 1 || f[0].Code != realtime.ErrCodeForbidden {
		t.Fatalf("frames = %+v, want one forbidden error", f)
	}
}

func TestPermissionChangeKeepsReaders(t *testing.T) {
	h, e, fg, id, mod, modSink, _ := subscribeBoth(t)
	fg.set(h.user, mod, auction.Presets[auction.PresetCohost]&^auction.PermRollback)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "still here"}))
	frames := modSink.waitFor(t, "next frame", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	for _, f := range frames {
		if f.Type == realtime.MsgError {
			t.Fatalf("unexpected error frame %+v", f)
		}
	}
}

// An idle actor applies a grants change that could not reach it through ctl at its idle
// check, without waiting for a batch: the revoked reader is dropped.
func TestIdleActorAppliesDirtyGrants(t *testing.T) {
	h, e, fg, id, mod, modSink, _ := subscribeBoth(t, func(o *Options) {
		o.Control, o.IdleCheck = 1, 20*time.Millisecond
	})
	a, release := hold(t, e, id)
	select {
	case a.ctl <- func(*actor) {}:
	default:
		t.Fatal("ctl is not empty")
	}
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user) // ctl is full: only grantsDirty is set
	release()
	frames := modSink.waitFor(t, "forbidden frame", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	if f := frames[1]; f.Type != realtime.MsgError || f.Code != realtime.ErrCodeForbidden {
		t.Fatalf("moderator frames = %+v, want snapshot then forbidden", frames)
	}
	if err := a.query(context.Background(), func(*actor) {}); err != nil {
		t.Fatal(err)
	}
	if ids := modSink.endedIDs(); len(ids) != 1 {
		t.Fatalf("Ended calls = %v, want one", ids)
	}
	if a.grantsDirty.Load() {
		t.Fatal("grantsDirty still set after the idle reload")
	}
}

// The actor's grants expire after grantsTTL like the cache's, so a change committed on
// another instance (no GrantsChanged here) reaches the actor within 30 s.
func TestActorGrantsExpireAfterTTL(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	clock := &testClock{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg; o.Now = clock.now })
	id := h.create(e, "Elsewhere", "games")
	mod := h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})) // activates
	ctx := context.Background()
	addLot := func(name string) error {
		_, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
		return err
	}
	if err := addLot("before"); err != nil { // also loads the engine's cache
		t.Fatalf("moderator before the revoke: %v", err)
	}

	fg.remove(h.user, mod) // revoked on another instance: nobody calls GrantsChanged here
	clock.add(29 * time.Second)
	if err := addLot("at 29 s"); err != nil {
		t.Fatalf("at 29 s the actor's grants are still current: %v", err)
	}

	clock.add(2 * time.Second)
	// The engine's cache, loaded just before the revoke, still admits the moderator, so the
	// refusal below can only come from the actor's own grants.
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper])
	if _, err := e.access(ctx, h.user, mod); err != nil {
		t.Fatal(err)
	}
	fg.remove(h.user, mod)
	if err := addLot("at 31 s"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("at 31 s: %v, want ErrForbidden from the reloaded grants", err)
	}
	st := h.state(e, id)
	if lotByName(st, "at 29 s").ID == "" || lotByName(st, "at 31 s").ID != "" {
		t.Fatalf("lots = %+v, want the 29 s lot and not the 31 s one", st.Lots)
	}
}

// PD-16: in M4 moderators see the live auction only. An ended auction is the streamer's: a
// moderator, even one who may see amounts, is refused its state, verify and subscribe.
func TestModeratorsCannotReadEndedAuctions(t *testing.T) {
	h := newHarness(t)
	fg := &fakeGrants{}
	e := h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id := h.create(e, "Over", "games")
	cohost, helper := h.newStreamer(""), h.newStreamer("")
	fg.set(h.user, cohost, auction.Presets[auction.PresetCohost])
	fg.set(h.user, helper, auction.Presets[auction.PresetHelper])
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "only"}))
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	ctx := context.Background()

	for _, mod := range []string{cohost, helper} {
		if _, err := e.State(ctx, mod, id); !errors.Is(err, ErrForbidden) {
			t.Fatalf("state of an ended auction: %v, want ErrForbidden", err)
		}
		if _, err := e.Verify(ctx, mod, id); !errors.Is(err, ErrForbidden) {
			t.Fatalf("verify of an ended auction: %v, want ErrForbidden", err)
		}
		s := newSink()
		if _, err := e.Subscribe(ctx, realtime.Principal{UserID: mod}, id, 0, s); !errors.Is(err, realtime.ErrForbidden) {
			t.Fatalf("subscribe to an ended auction: %v, want realtime.ErrForbidden", err)
		}
		if f := s.all(); len(f) != 0 {
			t.Fatalf("a refused subscriber got frames %+v", f)
		}
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 6 {
		t.Fatalf("auc_forbidden_total{kind=read} = %v, want 6", n)
	}
	if _, _, err := e.Table(ctx, cohost, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator table of an ended auction: %v", err)
	}
	if _, err := e.SubmitCommand(ctx, cohost, id, "refund-1", auction.RefundCommand([]string{uuid.NewString()})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("moderator SubmitCommand on an ended auction: %v", err)
	}

	// The streamer still reads it.
	st := h.state(e, id)
	if st.Auction.Status != string(auction.StatusEnded) || lotByName(st, "only").ID == "" {
		t.Fatalf("streamer state = %+v", st.Auction)
	}
	if v, err := e.Verify(ctx, h.user, id); err != nil || !v.OK {
		t.Fatalf("streamer verify: %+v, %v", v, err)
	}
	s := newSink()
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, s); err != nil {
		t.Fatalf("streamer subscribe: %v", err)
	}
	if f := s.waitFor(t, "final snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 }); f[0].Type != realtime.MsgSnapshot {
		t.Fatalf("streamer frames = %+v, want the final snapshot", f)
	}
}

// --- viewer and team (m4-design §6.2, §7.3) ---------------------------------------------

func streamerViewer() dto.Viewer {
	return dto.Viewer{Role: dto.RoleStreamer, Permissions: auction.AllPermissions.Names()}
}

func cohostViewer() dto.Viewer {
	return dto.Viewer{Role: dto.RoleModerator, Permissions: auction.Presets[auction.PresetCohost].Names()}
}

// bothTeam is subscribeBoth's team: the streamer first, then the moderator.
func bothTeam(h *harness, mod string) []dto.TeamMember {
	return []dto.TeamMember{
		{UserID: h.user, Name: "Streamer", Role: dto.RoleStreamer},
		{UserID: mod, Name: "Cohost", Role: dto.RoleModerator},
	}
}

func assertViewerTeam(t *testing.T, what string, st *dto.AuctionState, viewer dto.Viewer, team []dto.TeamMember) {
	t.Helper()
	if st == nil {
		t.Fatalf("%s: no state", what)
	}
	if !reflect.DeepEqual(st.Viewer, viewer) {
		t.Errorf("%s: viewer = %+v, want %+v", what, st.Viewer, viewer)
	}
	if !reflect.DeepEqual(st.Team, team) {
		t.Errorf("%s: team = %+v, want %+v", what, st.Team, team)
	}
}

func teamFrames(frames []realtime.ServerMessage) []realtime.ServerMessage {
	var out []realtime.ServerMessage
	for _, f := range frames {
		if f.Type == realtime.MsgTeam {
			out = append(out, f)
		}
	}
	return out
}

func TestSnapshotCarriesViewerAndTeam(t *testing.T) {
	h, e, _, id, mod, modSink, streamerSink := subscribeBoth(t)
	team := bothTeam(h, mod)
	assertViewerTeam(t, "moderator snapshot", modSink.all()[0].State, cohostViewer(), team)
	assertViewerTeam(t, "streamer snapshot", streamerSink.all()[0].State, streamerViewer(), team)

	ctx := context.Background()
	for who, viewer := range map[string]dto.Viewer{mod: cohostViewer(), h.user: streamerViewer()} {
		st, err := e.State(ctx, who, id)
		if err != nil {
			t.Fatalf("state as %s: %v", viewer.Role, err)
		}
		assertViewerTeam(t, viewer.Role+" State", &st, viewer, team)
	}
}

// Without Options.Grants the team is the streamer alone, without a name.
func TestViewerAndTeamWithoutGrants(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "Solo", "games")
	team := []dto.TeamMember{{UserID: h.user, Role: dto.RoleStreamer}}
	st := h.state(e, id)
	assertViewerTeam(t, "State", &st, streamerViewer(), team)
	s := newSink()
	cancel, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	f := s.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	assertViewerTeam(t, "snapshot", f[0].State, streamerViewer(), team)
}

// An ended auction's state and final snapshot (the streamer's only, PD-16) carry them too.
func TestEndedStateCarriesViewerAndTeam(t *testing.T) {
	h, e, _, id, mod, _, _ := subscribeBoth(t)
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	team := bothTeam(h, mod)
	st := h.state(e, id)
	if st.Auction.Status != string(auction.StatusEnded) {
		t.Fatalf("status = %s, want ended", st.Auction.Status)
	}
	assertViewerTeam(t, "ended State", &st, streamerViewer(), team)
	s := newSink()
	if _, err := e.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, s); err != nil {
		t.Fatal(err)
	}
	f := s.waitFor(t, "final snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	assertViewerTeam(t, "final snapshot", f[0].State, streamerViewer(), team)
}

// A failed grants load does not fail the streamer's read of an ended auction: the team
// falls back to the streamer alone (without a name: the grants name them).
func TestEndedReadWithoutGrantsShowsTheStreamerAlone(t *testing.T) {
	h, e, fg, id, _, _, _ := subscribeBoth(t)
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	fg.setErr(errors.New("grants down"))
	e.GrantsChanged(h.user) // evicts the cached grants: the next load fails
	team := []dto.TeamMember{{UserID: h.user, Role: dto.RoleStreamer}}
	ctx := context.Background()
	st, err := e.State(ctx, h.user, id)
	if err != nil {
		t.Fatalf("ended State: %v", err)
	}
	if st.Auction.Status != string(auction.StatusEnded) {
		t.Fatalf("status = %s, want ended", st.Auction.Status)
	}
	assertViewerTeam(t, "ended State", &st, streamerViewer(), team)
	s := newSink()
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, s); err != nil {
		t.Fatalf("ended Subscribe: %v", err)
	}
	f := s.waitFor(t, "final snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	assertViewerTeam(t, "final snapshot", f[0].State, streamerViewer(), team)
}

func TestTeamMessageOnGrantChange(t *testing.T) {
	h, e, fg, id, mod, modSink, streamerSink := subscribeBoth(t)
	helper := h.newStreamer("")
	// "Alpha" sorts before "Cohost": moderators are ordered by name, after the streamer.
	fg.setNamed(h.user, helper, "Alpha", auction.Presets[auction.PresetHelper])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	want := []dto.TeamMember{
		{UserID: h.user, Name: "Streamer", Role: dto.RoleStreamer},
		{UserID: helper, Name: "Alpha", Role: dto.RoleModerator},
		{UserID: mod, Name: "Cohost", Role: dto.RoleModerator},
	}
	check := func(when string) {
		t.Helper()
		for name, s := range map[string]*sink{"moderator": modSink, "streamer": streamerSink} {
			got := teamFrames(s.all())
			if len(got) != 1 {
				t.Fatalf("%s: %s got %d team frames, want 1: %+v", when, name, len(got), s.all())
			}
			if got[0].AuctionID != id || !reflect.DeepEqual(got[0].Team, want) {
				t.Fatalf("%s: %s team frame = %+v, want auction %s team %+v", when, name, got[0], id, want)
			}
		}
	}
	check("after the grant")

	// A reload that finds the same team publishes nothing.
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	check("after an unchanged reload")

	// Nor does a permission change of a member: the team is who, not what they may do.
	fg.set(h.user, helper, auction.Presets[auction.PresetModerator])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	check("after a permission change")
}

// A revoked reader is dropped first; the team message goes to those who remain.
func TestTeamMessageSkipsDroppedReaders(t *testing.T) {
	h, e, fg, id, mod, modSink, streamerSink := subscribeBoth(t)
	fg.remove(h.user, mod)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	if got := teamFrames(modSink.all()); len(got) != 0 {
		t.Fatalf("the dropped moderator got team frames %+v", got)
	}
	got := teamFrames(streamerSink.all())
	want := []dto.TeamMember{{UserID: h.user, Name: "Streamer", Role: dto.RoleStreamer}}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Team, want) {
		t.Fatalf("streamer team frames = %+v, want one with %+v", got, want)
	}
}

func TestResyncIsPerSubscriber(t *testing.T) {
	h, e, _, id, mod, modSink, streamerSink := subscribeBoth(t)
	a, _, _, err := e.get(context.Background(), id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.query(context.Background(), func(a *actor) { a.resyncSubscribers() }); err != nil {
		t.Fatal(err)
	}
	team := bothTeam(h, mod)
	for name, c := range map[string]struct {
		s      *sink
		viewer dto.Viewer
	}{"moderator": {modSink, cohostViewer()}, "streamer": {streamerSink, streamerViewer()}} {
		f := c.s.all()
		if len(f) != 2 || f[1].Type != realtime.MsgSnapshot {
			t.Fatalf("%s frames = %+v, want two snapshots", name, f)
		}
		assertViewerTeam(t, name+" resync", f[1].State, c.viewer, team)
	}
}

// A subscriber the actor's grants do not know (a broken invariant: a reload drops them
// first) gets no snapshot on a resync: a zero viewer is left out of the frame, and the client
// reads an absent viewer as the streamer. They are dropped like a revoked reader instead.
func TestResyncDropsASubscriberTheGrantsDoNotKnow(t *testing.T) {
	h, e, _, id, mod, modSink, streamerSink := subscribeBoth(t)
	a, _, _, err := e.get(context.Background(), id, h.user)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.query(context.Background(), func(a *actor) {
		grants := maps.Clone(a.grants)
		delete(grants, mod)
		a.grants = grants // without onGrantsReloaded, which would drop the subscriber
		a.resyncSubscribers()
	}); err != nil {
		t.Fatal(err)
	}
	f := modSink.all()
	if len(f) != 2 || f[1].Type != realtime.MsgError || f[1].Code != realtime.ErrCodeForbidden || f[1].AuctionID != id {
		t.Fatalf("moderator frames = %+v, want snapshot then forbidden", f)
	}
	if ids := modSink.endedIDs(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("Ended calls = %v, want one for %s", ids, id)
	}
	if n := counterValue(t, e.m.forbidden.WithLabelValues("read")); n != 1 {
		t.Fatalf("forbidden read count = %v, want 1", n)
	}
	f = streamerSink.all()
	if len(f) != 2 || f[1].Type != realtime.MsgSnapshot {
		t.Fatalf("streamer frames = %+v, want two snapshots", f)
	}
	assertViewerTeam(t, "streamer resync", f[1].State, streamerViewer(), bothTeam(h, mod))
}

// A resumed subscription (afterSeq) gets the events it missed, then the current team: it may
// have missed a team message while away. Without Grants a resume gets the events only.
func TestResumeSendsTeam(t *testing.T) {
	h, e, fg, id, mod, _, streamerSink := subscribeBoth(t)
	ctx := context.Background()
	afterSeq := streamerSink.all()[0].Seq
	helper := h.newStreamer("")
	fg.setNamed(h.user, helper, "Alpha", auction.Presets[auction.PresetHelper])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "while away"}))

	s := newSink()
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, afterSeq, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	frames := s.waitFor(t, "events and team", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	want := []dto.TeamMember{
		{UserID: h.user, Name: "Streamer", Role: dto.RoleStreamer},
		{UserID: helper, Name: "Alpha", Role: dto.RoleModerator},
		{UserID: mod, Name: "Cohost", Role: dto.RoleModerator},
	}
	if len(frames) != 2 || frames[0].Type != realtime.MsgEvents || len(frames[0].Events) == 0 {
		t.Fatalf("frames = %+v, want events then team", frames)
	}
	if f := frames[1]; f.Type != realtime.MsgTeam || f.AuctionID != id || !reflect.DeepEqual(f.Team, want) {
		t.Fatalf("second frame = %+v, want team %+v", f, want)
	}
}

// A moderator's resume always gets a snapshot: their grant may have changed while away (no
// access message reaches a closed socket), so their bids may be in the other audience and
// their viewer stale. Losing View amounts while away resumes masked, regaining it full.
func TestModeratorResumeGetsSnapshotInCurrentAudience(t *testing.T) {
	h, e, fg, id, mod, modSink, _ := subscribeBoth(t)
	ctx := context.Background()
	afterSeq := modSink.all()[0].Seq
	resume := func(name string) (realtime.ServerMessage, json.RawMessage) {
		t.Helper()
		h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name, Amount: 25}))
		s := newSink()
		cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: mod}, id, afterSeq, s)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cancel)
		f := s.waitFor(t, "resume", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
		if f[0].Type != realtime.MsgSnapshot {
			t.Fatalf("%s: moderator resume = %+v, want a snapshot", name, f[0])
		}
		return f[0], s.raw()[0]
	}

	fg.set(h.user, mod, auction.Presets[auction.PresetModerator]&^auction.PermViewAmounts)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	f, raw := resume("revoked while away")
	assertNoAmounts(t, "resume after losing View amounts", raw)
	if slices.Contains(f.State.Viewer.Permissions, string(auction.PermissionNameViewAmounts)) {
		t.Fatalf("resumed viewer = %+v, want no View amounts", f.State.Viewer)
	}

	fg.set(h.user, mod, auction.Presets[auction.PresetCohost])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	f, raw = resume("granted while away")
	if !hasAmount(t, raw) || !slices.Contains(f.State.Viewer.Permissions, string(auction.PermissionNameViewAmounts)) {
		t.Fatalf("resume after regaining View amounts = %+v, want amounts and the permission", f.State.Viewer)
	}
}

// Without Grants a resume gets the events only, as before.
func TestResumeWithoutGrantsSendsNoTeam(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	plain := h.engine("inst-1")
	solo := h.create(plain, "Solo", "games")
	first := newSink()
	cancelFirst, err := plain.Subscribe(ctx, realtime.Principal{UserID: h.user}, solo, 0, first)
	if err != nil {
		t.Fatal(err)
	}
	seq := first.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) > 0 })[0].Seq
	cancelFirst()
	h.submit(plain, solo, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "while away"}))
	resumed := newSink()
	cancelResumed, err := plain.Subscribe(ctx, realtime.Principal{UserID: h.user}, solo, seq, resumed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancelResumed)
	resumed.waitFor(t, "events", func(f []realtime.ServerMessage) bool { return len(f) > 0 })
	grantsApplied(t, plain, solo, h.user) // a barrier: subscribe has finished enqueueing
	if f := resumed.all(); len(f) != 1 || f[0].Type != realtime.MsgEvents {
		t.Fatalf("frames without Grants = %+v, want the events only", f)
	}
}

// The reset op is shared by every subscriber in one events frame: no viewer, no team (the
// client keeps the ones it has).
func TestResetOpCarriesNoViewer(t *testing.T) {
	h, e, _, id, _, _, streamerSink := subscribeBoth(t)
	lots := make([]auction.SavedLot, maxOps+20)
	for i := range lots {
		lots[i] = auction.SavedLot{Name: fmt.Sprintf("Lot %d", i)}
	}
	h.submit(e, id, cmdReq(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeAppend, Reason: auction.ReplaceReasonImport, Lots: lots}))
	frames := streamerSink.waitFor(t, "events", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	ev := frames[1]
	if ev.Type != realtime.MsgEvents || len(ev.Events) != 1 || len(ev.Events[0].Ops) != 1 || ev.Events[0].Ops[0].Op != dto.OpReset {
		t.Fatalf("frame = %+v, want one event with one reset op", ev)
	}
	st := ev.Events[0].Ops[0].State
	if st == nil || !reflect.DeepEqual(st.Viewer, dto.Viewer{}) || st.Team != nil {
		t.Fatalf("reset state %+v, want no viewer and no team", st)
	}
}
