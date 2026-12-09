package auction

import (
	"errors"
	"iter"
	"reflect"
	"slices"
	"testing"
)

// sampleRolledBack is a rollback that renames the auction, removes lot l2, changes l1 (a new
// name; its paid bid goes to the queue), restores l3 and requeues redemption i1.
func sampleRolledBack(lot, other Lot, manual, paid Bid) RolledBack {
	changed := lot.clone()
	changed.Name = "Hades II"
	changed.Bids = []Bid{manual}
	changed.Total = manual.Amount
	restored := Lot{ID: "l3", Number: 3, Name: "Tunic", Bids: []Bid{{ID: "b3", ParticipantID: "p1", Amount: 7,
		Source: SourceManual, CreatedAt: t0, PlacedBy: "s"}}, Total: 7}
	queued := paid
	queued.PlacedBy = ""
	return RolledBack{
		ToSeq: 3, FromSeq: 9,
		Meta:    &MetaChange{From: AuctionMeta{Name: "Friday", Type: "games"}, To: AuctionMeta{Name: "Thursday", Type: "games"}},
		Removed: []Lot{lot, other}, Added: []Lot{changed, restored},
		OrderFrom: []string{"l1", "l2"}, Order: []string{"l1", "l3"},
		Pending:  &PendingChange{From: []Bid{}, To: []Bid{queued}},
		Requeued: []string{"i1"},
	}
}

// rollback runs a rollback to n as actor with the current seq as the seen seq.
func (h *harness) rollback(actor Actor, n int64) ([]Event, error) {
	h.t.Helper()
	return h.try(actor, Rollback{ToSeq: n, SeenSeq: h.state.Seq})
}

func TestRollbackRestoresTheStateAtN(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	b := h.addLot("B", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	n := h.state.Seq
	at := h.state.Clone()

	h.do(streamer, RenameLot{LotID: a.ID, Name: "A2"})
	h.do(streamer, DeleteLot{LotID: b.ID})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	h.addLot("C", 3)
	h.do(streamer, RenameAuction{Name: "Other"})
	h.do(streamer, StartTimer{})
	before := h.state.Clone()

	d, err := DecideCommand(h.state, BindHistory(Rollback{ToSeq: n, SeenSeq: h.state.Seq}, mustPrepare(t, h, n)), h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.Autosave, TableOf(before)) || len(d.Texts) != 0 || len(d.Redemptions) != 0 || len(d.Events) != 1 {
		t.Fatalf("decision: autosave %v, texts %v, redemptions %v, %d events", d.Autosave, d.Texts, d.Redemptions, len(d.Events))
	}
	ev := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})
	if len(ev) != 1 || ev[0].Type != EventRolledBack || ev[0].V != 1 {
		t.Fatalf("events: %+v", ev)
	}
	got, want := normalize(h.state), normalize(at)
	if !reflect.DeepEqual(got.Lots, want.Lots) || !reflect.DeepEqual(got.Pending, want.Pending) || h.state.Name != at.Name {
		t.Fatalf("rollback did not restore seq %d:\n got %s %+v\nwant %s %+v", n, lotNames(h.state), h.state.Pending, lotNames(at), at.Pending)
	}
	if !h.state.Timer.Equal(before.Timer) || h.state.NextLotNumber != before.NextLotNumber {
		t.Fatalf("timer or numbering rolled back: %+v %d", h.state.Timer, h.state.NextLotNumber)
	}
	p := ev[0].Payload.(RolledBack)
	if p.ToSeq != n || p.FromSeq != before.Seq || p.Meta == nil || p.Pending == nil || len(p.Requeued) != 0 || len(p.KeptRemoved) != 0 {
		t.Fatalf("payload: %+v", p)
	}
	jsonRoundTrip(t, ev[0])

	// Described for the log: the rollback, the name, the lots.
	ch := Describe(ev[0])
	if c := changeOf(t, ch, ChangeEntityEvent, "", ChangeFieldRolledBack); string(c.To) != itoa64(n) {
		t.Errorf("rolledBack: %s", c.To)
	}
	if c := changeOf(t, ch, ChangeEntityAuction, "", ChangeFieldName); string(c.From) != `"Other"` || string(c.To) != `"Test"` {
		t.Errorf("auction name: %s → %s", c.From, c.To)
	}
	if c := changeOf(t, ch, ChangeEntityLot, a.ID, ChangeFieldName); string(c.From) != `"A2"` || string(c.To) != `"A"` {
		t.Errorf("lot name: %s → %s", c.From, c.To)
	}
	changeOf(t, ch, ChangeEntityLot, b.ID, ChangeFieldAdded)
	changeOf(t, ch, ChangeEntityLot, h.lotIDNamed(before, "C"), ChangeFieldRemoved)
	if c := changeOf(t, ch, ChangeEntityBid, at.Pending[0].ID, ChangeFieldPlace); string(c.From) != `"`+a.ID+`"` || string(c.To) != "null" {
		t.Errorf("bid place: %s → %s", c.From, c.To)
	}

	// Rolling back to the same seq again changes nothing.
	if again := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq}); len(again) != 0 {
		t.Fatalf("second rollback: %v", eventTypes(again))
	}
	replayEquals(t, h)
}

func (h *harness) lotIDNamed(s Auction, name string) string {
	h.t.Helper()
	for _, l := range s.Lots {
		if l.Name == name {
			return l.ID
		}
	}
	h.t.Fatalf("no lot %q", name)
	return ""
}

func itoa64(n int64) string { return string(value(n)) }

func mustPrepare(t *testing.T, h *harness, n int64) RollbackInput {
	t.Helper()
	in, err := PrepareRollback(Auction{}, n, eventsOf(h.log))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestRollbackValidation(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 10)
	h.addLot("B", 0)
	cur := h.state.Seq
	in := mustPrepare(t, h, 2)
	decide := func(c Rollback) error {
		_, err := DecideCommand(h.state, c, h.ctx(streamer))
		return err
	}
	bound := func(c Rollback, in RollbackInput) Rollback { return BindHistory(c, in).(Rollback) }
	cases := map[string]Rollback{
		"no history":         {ToSeq: 2, SeenSeq: cur},
		"toSeq 0":            bound(Rollback{ToSeq: 0, SeenSeq: cur}, in),
		"toSeq = seq":        bound(Rollback{ToSeq: cur, SeenSeq: cur}, mustPrepare(t, h, cur)),
		"other target":       bound(Rollback{ToSeq: 3, SeenSeq: cur}, in),
		"seenSeq < toSeq":    bound(Rollback{ToSeq: 2, SeenSeq: 1}, in),
		"seenSeq > seq":      bound(Rollback{ToSeq: 2, SeenSeq: cur + 1}, in),
		"read past the seq":  bound(Rollback{ToSeq: 2, SeenSeq: cur}, RollbackInput{ToSeq: 2, UpToSeq: cur + 1, Target: in.Target}),
		"read before toSeq":  bound(Rollback{ToSeq: 2, SeenSeq: cur}, RollbackInput{ToSeq: 2, UpToSeq: 1, Target: in.Target}),
		"target at 0 (stub)": bound(Rollback{ToSeq: 2, SeenSeq: cur}, RollbackInput{ToSeq: 2, UpToSeq: cur}),
	}
	for name, c := range cases {
		if err := decide(c); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	// Without Roll back or without Undo others: forbidden.
	for _, p := range []Permission{AllPermissions &^ PermRollback, AllPermissions &^ PermUndoOthers} {
		mod := Actor{Kind: ActorModerator, ID: "m", Permissions: p}
		if _, err := h.rollback(mod, 2); CodeOf(err) != CodeForbidden {
			t.Errorf("rollback with %s: err = %v, want forbidden", p, err)
		}
	}
	h.do(streamer, EndAuction{})
	if _, err := h.rollback(streamer, 2); CodeOf(err) != CodeEnded {
		t.Fatalf("rollback after the end: err = %v, want ended", err)
	}
}

// PD-4: a person acting after the preview refuses the rollback with the seq of what they
// did; Twitch and the timer do not.
func TestRollbackSeenSeq(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	n := h.state.Seq
	h.addLot("B", 0)

	// The integration and the system acting since the preview are tolerated.
	h.receive(incoming("i1", 50, ""))
	h.do(streamer, SetTime{RemainingMs: 1000})
	h.do(streamer, StartTimer{})
	seen2 := h.state.Seq
	h.now = h.now.Add(sec(5))
	h.do(system, ExpireTimerCommand())
	h.receive(incoming("i2", 60, ""))
	if _, err := h.try(streamer, Rollback{ToSeq: n, SeenSeq: seen2}); err != nil {
		t.Fatalf("rollback after Twitch and the timer acted: %v", err)
	}
	h.do(streamer, RenameLot{LotID: a.ID, Name: "A2"})
	acted := h.state.Seq
	for _, who := range []Actor{streamer, {Kind: ActorModerator, ID: "m", Permissions: AllPermissions}} {
		h.do(who, RenameLot{LotID: a.ID, Name: "A-" + who.ID})
		_, err := h.try(streamer, Rollback{ToSeq: n, SeenSeq: acted})
		var de *Error
		if !errors.As(err, &de) || de.Code != CodeConflict || de.Seq != h.state.Seq {
			t.Fatalf("rollback after %s acted: err = %#v, want conflict with seq %d", who.Kind, err, h.state.Seq)
		}
		acted = h.state.Seq
	}
}

// The events after what PrepareRollback read must be in the tail; arrivals there count.
func TestRollbackReadsTheGapFromTheTail(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 10)
	n := h.state.Seq
	in := mustPrepare(t, h, n)
	b := h.addLot("B", 0)
	h.receive(incoming("i1", 50, ""))
	h.do(streamer, SplitBid{BidID: "i1", Parts: []SplitPart{{LotID: h.lotByName("A").ID, Amount: 20}, {LotID: b.ID, Amount: 30}}})
	cmd := BindHistory(Rollback{ToSeq: n, SeenSeq: h.state.Seq}, in)

	ctx := h.ctx(streamer)
	ctx.Log = h.log[len(h.log)-1:] // the tail misses the LotAdded of B
	if _, err := DecideCommand(h.state, cmd, ctx); CodeOf(err) != CodeConflict {
		t.Fatalf("gap outside the tail: err = %v, want conflict", err)
	}
	ctx.Log = h.log[n:] // exactly the gap
	d, err := DecideCommand(h.state, cmd, ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Known as an arrival (rule 3), the split parts go back to the queue as the arrival record.
	p := d.Events[0].Payload.(RolledBack)
	if !slices.Equal(p.Requeued, []string{"i1"}) || len(p.KeptRemoved) != 0 || len(p.Pending.To) != 1 ||
		p.Pending.To[0].ID != "i1" || p.Pending.To[0].Amount != 50 {
		t.Fatalf("the arrival in the gap was not requeued: %+v", p)
	}
}

// The P5 carve-outs: an arrival after N goes to the queue, a removal after N stays removed,
// and an exact redemption keeps its place at N.
func TestRollbackPaidCarveOuts(t *testing.T) {
	h := newHarness(t)
	h.intake = IntakeRules{AutoAdd: AutoAddWhenMatches}
	a := h.addLot("A", 0)
	h.receive(incoming("early", 100, "A")) // into A
	h.receive(incoming("gone", 40, "A"))   // into A
	n := h.state.Seq
	h.receive(incoming("late", 70, "A")) // after N, into A
	h.do(streamer, RefundCommand([]string{"gone"}))
	b := h.addLot("B", 0)
	h.do(streamer, MergeLots{TargetLotID: b.ID, SourceLotIDs: []string{a.ID}}) // early moves with A
	ev, err := h.rollback(streamer, n)
	if err != nil {
		t.Fatal(err)
	}
	p := ev[0].Payload.(RolledBack)
	if !slices.Equal(p.Requeued, []string{"late"}) || !slices.Equal(p.KeptRemoved, []string{"gone"}) {
		t.Fatalf("requeued %v, keptRemoved %v", p.Requeued, p.KeptRemoved)
	}
	lot := h.lotByName("A")
	if len(lot.Bids) != 1 || lot.Bids[0].ID != "early" || len(h.state.Pending) != 1 || h.state.Pending[0].ID != "late" ||
		h.state.Pending[0].PlacedBy != "" {
		t.Fatalf("lot A %+v, queue %+v", lot.Bids, h.state.Pending)
	}
	ch := Describe(ev[0])
	if c := changeOf(t, ch, ChangeEntityBid, "", ChangeFieldRequeued); string(c.To) != "1" {
		t.Errorf("requeued: %s", c.To)
	}
	changeOf(t, ch, ChangeEntityBid, "", ChangeFieldKeptRemoved)

	// Undoing the rollback puts everything back; a refund of the requeued bid after the
	// rollback would make that undo impossible (not_invertible).
	before := h.state.Clone()
	if _, err := h.undo(streamer, ev[0].Seq); err != nil {
		t.Fatal(err)
	}
	h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})
	if got := normalize(h.state); !reflect.DeepEqual(got.Lots, normalize(before).Lots) || !reflect.DeepEqual(got.Pending, normalize(before).Pending) {
		t.Fatalf("rollback again differs")
	}
	rb := h.log[len(h.log)-1].Seq
	h.do(streamer, RefundCommand([]string{"late"}))
	if _, err := h.undo(streamer, rb); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a rollback with a refund depending on it: err = %v, want not_invertible", err)
	}
}

// A manual negative correction from before N that comes back while the paid bid it corrected
// was removed after N would take the lot below zero: conflict.
func TestRollbackNegativeLotConflict(t *testing.T) {
	h := newHarness(t)
	h.intake = IntakeRules{AutoAdd: AutoAddWhenMatches}
	a := h.addLot("A", 0)
	h.receive(incoming("i1", 100, "A"))
	h.do(streamer, SetLotAmount{LotID: a.ID, Amount: 30}) // −70
	n := h.state.Seq
	h.do(streamer, SetLotAmount{LotID: a.ID, Amount: 100}) // +70
	h.do(streamer, RefundCommand([]string{"i1"}))
	before := h.state.Clone()
	_, err := h.rollback(streamer, n)
	if CodeOf(err) != CodeConflict {
		t.Fatalf("err = %v, want conflict", err)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("a refused rollback changed the state")
	}
	sum, err := DescribeRollback(h.state, mustPrepare(t, h, n), h.log, h.ent)
	if err != nil || sum.Blocked != RollbackBlockedNegativeLot || sum.KeptRemoved != 1 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
}

// Caps: refused only when the result is above a cap and above the current count.
func TestRollbackCaps(t *testing.T) {
	h := newHarness(t)
	for _, name := range []string{"A", "B", "C"} {
		h.addLot(name, 1)
	}
	n := h.state.Seq
	h.do(streamer, DeleteLot{LotID: h.lotByName("C").ID})
	h.do(streamer, DeleteLot{LotID: h.lotByName("B").ID})
	h.ent = Entitlements{MaxLots: 2} // a plan change
	if _, err := h.rollback(streamer, n); CodeOf(err) != CodeLimit {
		t.Fatalf("rollback above the lot cap: err = %v, want limit", err)
	}
	sum, err := DescribeRollback(h.state, mustPrepare(t, h, n), h.log, h.ent)
	if err != nil || sum.Blocked != RollbackBlockedLimit || sum.LotsRestored != 2 {
		t.Fatalf("summary %+v, %v", sum, err)
	}
	h.ent = Entitlements{MaxBids: 2}
	if _, err := h.rollback(streamer, n); CodeOf(err) != CodeLimit {
		t.Fatalf("rollback above the bid cap: err = %v, want limit", err)
	}
	// Above the cap but not above the current count: allowed (decided only; the harness
	// asserts the caps after every command).
	h.ent = Entitlements{}
	h.addLot("D", 1)
	h.addLot("E", 1)
	m := h.state.Seq
	h.do(streamer, RenameLot{LotID: h.lotByName("D").ID, Name: "D2"})
	ctx := h.ctx(streamer)
	ctx.Entitlements = Entitlements{MaxLots: 2, MaxBids: 2}
	if _, err := DecideCommand(h.state, BindHistory(Rollback{ToSeq: m, SeenSeq: h.state.Seq}, mustPrepare(t, h, m)), ctx); err != nil {
		t.Fatalf("rollback at the current count above a cap: %v", err)
	}
}

func TestUndoInsideARollbackIsRefused(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	early := h.do(streamer, RenameLot{LotID: a.ID, Name: "A1"})[0].Seq
	n := h.state.Seq
	inside := h.do(streamer, RenameLot{LotID: a.ID, Name: "A2"})[0].Seq
	h.addLot("B", 0)
	rb := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})[0].Seq

	_, err := h.undo(streamer, inside)
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeRolledBack || de.Seq != rb {
		t.Fatalf("undo inside the rollback: err = %#v, want rolled_back with seq %d", err, rb)
	}
	// Before N: the rollback is a dependent (it touched A), not a refusal.
	if _, err := h.undo(streamer, early); CodeOf(err) != CodeDependents {
		t.Fatalf("undo before N: err = %v, want dependents", err)
	}
	// Together with the rollback, an event in its range is undone too.
	if _, err := h.undo(streamer, inside, rb); err != nil {
		t.Fatalf("undo of the event with its rollback: %v", err)
	}
	if h.lotByName("A1").ID != a.ID {
		t.Fatalf("lots: %s", lotNames(h.state))
	}
	// Once the rollback is undone, its range is free again.
	if _, err := h.undo(streamer, inside); CodeOf(err) != CodeConflict {
		t.Fatalf("undo of an undone event: err = %v, want conflict", err)
	}
}

func TestUndoRollback(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	n := h.state.Seq
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	h.addLot("B", 1)
	before := h.state.Clone()
	rb := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})[0].Seq

	// Undo permission: Roll back, plus Undo others for someone else's rollback.
	if _, err := h.undo(Actor{Kind: ActorModerator, ID: "m", Permissions: AllPermissions &^ PermRollback}, rb); CodeOf(err) != CodeForbidden {
		t.Fatalf("undo without Roll back: err = %v, want forbidden", err)
	}
	if _, err := h.undo(Actor{Kind: ActorModerator, ID: "m", Permissions: PermRollback}, rb); CodeOf(err) != CodeForbidden {
		t.Fatalf("undo of the streamer's rollback without Undo others: err = %v, want forbidden", err)
	}

	// A lot added after the rollback does not depend on it and keeps its place.
	c := h.addLot("C", 0)
	ev, err := h.undo(Actor{Kind: ActorModerator, ID: "m", Permissions: PermRollback | PermUndoOthers}, rb)
	if err != nil {
		t.Fatal(err)
	}
	if ev[0].Type != EventRollbackReverted || ev[0].Causation != rb || ev[len(ev)-1].Type != EventUndoApplied {
		t.Fatalf("undo events: %v", eventTypes(ev))
	}
	jsonRoundTrip(t, ev[0])
	if Undoable(ev[0]) {
		t.Error("RollbackReverted is not undoable")
	}
	if c := changeOf(t, Describe(ev[0]), ChangeEntityEvent, "", ChangeFieldRolledBack); string(c.From) != itoa64(n) || c.To != nil {
		t.Errorf("reverted: %s → %s", c.From, c.To)
	}
	want := before.Clone()
	want.Lots = append(want.Lots, h.state.Lots[len(h.state.Lots)-1])
	if h.state.Lots[len(h.state.Lots)-1].ID != c.ID || !reflect.DeepEqual(normalize(h.state).Lots, normalize(want).Lots) ||
		!reflect.DeepEqual(normalize(h.state).Pending, normalize(want).Pending) {
		t.Fatalf("undo of the rollback: %s, want %s + C", lotNames(h.state), lotNames(before))
	}
	replayEquals(t, h)
}

// A queue change after a rollback that changed the queue (here a Twitch arrival, which no
// undo can take back) makes the rollback's undo a conflict: roll back again instead.
func TestUndoRollbackConflictsWithANewQueue(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	n := h.state.Seq
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 6})
	rb := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})[0].Seq
	h.receive(incoming("i1", 50, ""))
	before := h.state.Clone()
	if _, err := h.undo(streamer, rb); CodeOf(err) != CodeConflict {
		t.Fatalf("err = %v, want conflict", err)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("a refused undo changed the state")
	}
}

// A dependent covered by a rollback that does not touch the target's footprint refuses with
// rolled_back immediately instead of asking to confirm dependents that would fail with rolled_back.
func TestUndoDependentCoveredByRollbackRefusesImmediately(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 0)
	r1 := h.do(streamer, RenameLot{LotID: lot.ID, Name: "B"})[0].Seq
	h.do(streamer, RenameLot{LotID: lot.ID, Name: "C"})
	h.do(streamer, RenameLot{LotID: lot.ID, Name: "B"})
	h.do(streamer, RenameAuction{Name: "Other"})
	rb := h.do(streamer, Rollback{ToSeq: r1, SeenSeq: h.state.Seq})[0].Seq

	_, err := h.undo(streamer, r1)
	if CodeOf(err) != CodeRolledBack {
		t.Fatalf("err = %v, want rolled_back", err)
	}
	var ae *Error
	if !errors.As(err, &ae) || ae.Seq != rb {
		t.Fatalf("err seq = %v, want %d", err, rb)
	}
}

func TestPrepareRollback(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 10)
	h.addLot("B", 0)
	snap := h.state.Clone()
	h.do(streamer, RenameLot{LotID: h.lotByName("A").ID, Name: "A2"})
	n := h.state.Seq
	h.receive(incoming("i1", 50, ""))
	h.addLot("C", 0)

	fromZero := mustPrepare(t, h, n)
	fromSnap, err := PrepareRollback(snap, n, eventsOf(h.log[snap.Seq:]))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromZero, fromSnap) || fromZero.UpToSeq != h.state.Seq || fromZero.Target.Seq != n {
		t.Fatalf("from a snapshot %+v, from zero %+v", fromSnap, fromZero)
	}
	if arr, ok := fromZero.Arrivals["i1"]; !ok || arr.Amount != 50 || arr.PlacedBy != "" || len(fromZero.Arrivals) != 1 {
		t.Fatalf("arrivals: %+v", fromZero.Arrivals)
	}
	// Up to N only: nothing after it was read.
	upTo, err := PrepareRollback(Auction{}, n, eventsOf(h.log[:n]))
	if err != nil || upTo.UpToSeq != n || len(upTo.Arrivals) != 0 {
		t.Fatalf("up to N: %+v, %v", upTo, err)
	}

	boom := errors.New("boom")
	failing := func(yield func(Event, error) bool) { yield(Event{}, boom) }
	gap := func(yield func(Event, error) bool) {
		for i, e := range h.log {
			if i != 2 && !yield(e, nil) {
				return
			}
		}
	}
	for name, c := range map[string]struct {
		start  Auction
		toSeq  int64
		events iter.Seq2[Event, error]
		want   error
	}{
		"toSeq 0":             {toSeq: 0, events: eventsOf(h.log)},
		"beyond the log":      {toSeq: h.state.Seq + 1, events: eventsOf(h.log)},
		"start after toSeq":   {start: snap, toSeq: 2, events: eventsOf(h.log[snap.Seq:])},
		"gap":                 {toSeq: n, events: gap},
		"iterator error":      {toSeq: n, events: failing, want: boom},
		"events before start": {start: snap, toSeq: n, events: eventsOf(h.log)},
	} {
		_, err := PrepareRollback(c.start, c.toSeq, c.events)
		if c.want != nil {
			if !errors.Is(err, c.want) {
				t.Errorf("%s: err = %v, want %v", name, err, c.want)
			}
		} else if CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
}

func TestDescribeRollbackSummary(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	b := h.addLot("B", 5)
	n := h.state.Seq
	mod := Actor{Kind: ActorModerator, ID: "m", Permissions: AllPermissions}
	h.do(mod, RenameLot{LotID: a.ID, Name: "A2"})
	h.do(streamer, DeleteLot{LotID: b.ID})
	h.addLot("C", 0)
	h.do(streamer, AddCost{LotID: a.ID, Amount: 3})
	h.receive(incoming("i1", 50, ""))
	h.do(streamer, RenameAuction{Name: "X"})
	sum, err := DescribeRollback(h.state, mustPrepare(t, h, n), h.log, h.ent)
	if err != nil {
		t.Fatal(err)
	}
	want := RollbackSummary{ToSeq: n, LotsRestored: 1, LotsRemoved: 1, LotsChanged: 1, ManualBidsRestored: 1,
		ManualBidsRemoved: 1, Requeued: 1, MetaChanged: true,
		People: []Actor{{Kind: ActorModerator, ID: "m"}, {Kind: ActorStreamer, ID: streamer.ID}}}
	if !reflect.DeepEqual(sum, want) {
		t.Fatalf("summary\n got %+v\nwant %+v", sum, want)
	}
	if _, err := DescribeRollback(h.state, RollbackInput{}, h.log, h.ent); CodeOf(err) != CodeInvalid {
		t.Fatalf("no input: %v", err)
	}
}

func TestRollbackSampleDescribeAndJSON(t *testing.T) {
	s := describeSamples()
	for _, typ := range []EventType{EventRolledBack, EventRollbackReverted} {
		e := s[typ]
		e.Actor = e.Actor.recorded()
		jsonRoundTrip(t, e)
		if CategoryOf(typ) != CategoryRollback {
			t.Errorf("%s: category %s", typ, CategoryOf(typ))
		}
	}
	ch := Describe(s[EventRolledBack])
	changeOf(t, ch, ChangeEntityLot, "l2", ChangeFieldRemoved)
	changeOf(t, ch, ChangeEntityLot, "l3", ChangeFieldAdded)
	if c := changeOf(t, ch, ChangeEntityLot, "l1", ChangeFieldName); string(c.To) != `"Hades II"` {
		t.Errorf("lot name: %s", c.To)
	}
	if c := changeOf(t, ch, ChangeEntityBid, "b2", ChangeFieldPlace); string(c.From) != `"l1"` || string(c.To) != "null" {
		t.Errorf("paid bid: %s → %s", c.From, c.To)
	}
	// The reverted one describes the other direction.
	ch = Describe(s[EventRollbackReverted])
	changeOf(t, ch, ChangeEntityLot, "l2", ChangeFieldAdded)
	changeOf(t, ch, ChangeEntityLot, "l3", ChangeFieldRemoved)
	if c := changeOf(t, ch, ChangeEntityBid, "b2", ChangeFieldPlace); string(c.From) != "null" || string(c.To) != `"l1"` {
		t.Errorf("reverted paid bid: %s → %s", c.From, c.To)
	}
	// Touches: the lots of both lists, the moved bid, the auction; not the unchanged manual bid.
	refs := refStrings(s[EventRolledBack].Touches())
	for _, want := range []string{"auction:", "lot:l1", "lot:l2", "lot:l3", "bid:b2", "bid:b3"} {
		if !slices.Contains(refs, want) {
			t.Errorf("touches %v lack %s", refs, want)
		}
	}
	if slices.Contains(refs, "bid:b1") {
		t.Errorf("touches %v hold the unchanged bid b1", refs)
	}
}

// Apply refuses a RolledBack that does not fit the state (replay of a corrupt log).
func TestApplyRollbackVerifies(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	h.addLot("B", 0)
	n := h.state.Seq
	h.do(streamer, RenameLot{LotID: a.ID, Name: "A2"})
	d, err := DecideCommand(h.state, BindHistory(Rollback{ToSeq: n, SeenSeq: h.state.Seq}, mustPrepare(t, h, n)), h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	e := d.Events[0]
	p := e.Payload.(RolledBack)
	bad := map[string]func(p *RolledBack){
		"removed lot differs": func(p *RolledBack) { p.Removed[0].Name = "other" },
		"order from differs":  func(p *RolledBack) { p.OrderFrom = slices.Clone(p.OrderFrom[:1]) },
		"order not a permutation": func(p *RolledBack) {
			p.Order = []string{p.Order[0], p.Order[0]}
		},
		"queue differs": func(p *RolledBack) { p.Pending = &PendingChange{From: []Bid{{ID: "x"}}, To: []Bid{}} },
		"meta differs":  func(p *RolledBack) { p.Meta = &MetaChange{From: AuctionMeta{Name: "nope"}} },
		"added lot exists": func(p *RolledBack) {
			p.Added = append(p.Added, h.state.Lots[1])
			p.Order = append(p.Order, h.state.Lots[1].ID)
		},
	}
	for name, mutate := range bad {
		q := p
		q.Removed, q.Added = cloneLots(p.Removed), cloneLots(p.Added)
		mutate(&q)
		e2 := e
		e2.Payload = q
		if _, err := Apply(h.state, e2); CodeOf(err) != CodeConflict {
			t.Errorf("%s: err = %v, want conflict", name, err)
		}
	}
	if _, err := Apply(h.state, e); err != nil {
		t.Fatalf("the real event: %v", err)
	}
}

// With the undo footprint (PR 9), a rename of a lot the rollback rewrote depends on the
// rollback; a bid into a lot it left alone does not.
func TestUndoRollbackFootprintDependents(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 10)
	b := h.addLot("B", 1)
	n := h.state.Seq
	h.do(streamer, RenameLot{LotID: a.ID, Name: "A2"})
	rb := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})[0].Seq

	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: b.ID})
	rename := h.do(streamer, RenameLot{LotID: a.ID, Name: "A3"})[0].Seq

	_, err := h.undo(streamer, rb)
	var de *DependentsError
	if !errors.As(err, &de) || !reflect.DeepEqual(de.Seqs, []int64{rename}) {
		t.Fatalf("err = %#v, want dependents [%d]", err, rename)
	}
	if _, err := h.undo(streamer, rb, rename); err != nil {
		t.Fatalf("undo of the rollback with its dependent: %v", err)
	}
	if h.lotByName("A2").ID != a.ID {
		t.Fatalf("lots: %s", lotNames(h.state))
	}
	replayEquals(t, h)
}
