package auction

import (
	"reflect"
	"strings"
	"testing"
)

// boardWithQueueBids builds lots with manual bids and two placed queue entries (of 300 and
// 50). Paid bids no longer return to the queue (M3, paid_test.go covers them).
func boardWithQueueBids(t *testing.T) *harness {
	h := newHarness(t)
	a := h.addLot("A", 100)
	h.addLot("B", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Message: "hi", Amount: 300})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	h.do(streamer, AddPendingBid{Nickname: "x", Amount: 50})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	h.do(streamer, LockLot{LotID: h.lotByName("B").ID, LockedBP: ptr(2000)})
	h.do(streamer, PinLot{LotID: a.ID, Pinned: true})
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 7}) // stays pending throughout
	return h
}

func TestClearAllAndUndo(t *testing.T) {
	h := boardWithQueueBids(t)
	before := h.state.Clone()
	table := TableOf(h.state)

	d, err := DecideCommand(h.state, ClearLots{}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.Autosave, table) {
		t.Fatalf("autosave = %+v, want the table before the clear", d.Autosave)
	}
	h.applyAll(d.Events)
	p := d.Events[0].Payload.(LotsReplaced)
	if p.Reason != ReplaceReasonClear || len(p.Removed) != 2 || len(p.Added) != 0 ||
		len(p.ReturnedBidIDs) != 2 || len(p.DiscardedBidIDs) != 1 {
		t.Fatalf("payload = %+v", p)
	}
	if len(h.state.Lots) != 0 || len(h.state.Pending) != 3 || h.state.BidCount != 3 {
		t.Fatalf("after clear: lots %d pending %+v count %d", len(h.state.Lots), h.state.Pending, h.state.BidCount)
	}
	if ev := h.do(streamer, ClearLots{}); len(ev) != 0 {
		t.Fatal("clearing an empty table produced events")
	}

	undo, err := h.undo(streamer, d.Events[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if u := undo[0].Payload.(LotsReplaced); u.Reason != ReplaceReasonUndo || len(u.Added) != 2 || undo[0].Causation != d.Events[0].Seq {
		t.Fatalf("undo payload = %+v", u)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("undo of clear differs:\n got %+v\nwant %+v", normalize(h.state), normalize(before))
	}
	if _, err := h.undo(streamer, undo[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undoing the undo: err = %v, want not_invertible", err)
	}
}

func TestLoadReplaceAndAppend(t *testing.T) {
	h := boardWithQueueBids(t)
	before := h.state.Clone()
	saved := []SavedLot{
		{Name: " Hades ", Amount: 500, Type: "ignored", Pinned: true, LockedBP: ptr(2500),
			Links: []Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1145360"}}},
		{Name: "Celeste"},
	}
	d, err := DecideCommand(h.state, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, SourceName: "Friday", Lots: saved}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.Autosave, TableOf(before)) {
		t.Fatal("load with replace must autosave the table before it")
	}
	h.applyAll(d.Events)
	hades := h.lotByName("Hades")
	if hades.Number != before.NextLotNumber || hades.Type != "games" || !hades.Pinned || *hades.LockedBP != 2500 || len(hades.Links) != 1 {
		t.Fatalf("loaded lot = %+v", hades)
	}
	if len(hades.Bids) != 1 || hades.Bids[0].Source != SourceManual || hades.Bids[0].ParticipantID != "p-streamer-1" || hades.Total != 500 {
		t.Fatalf("loaded amount must be one manual bid by the loader: %+v", hades.Bids)
	}
	if c := h.lotByName("Celeste"); c.Number != before.NextLotNumber+1 || len(c.Bids) != 0 {
		t.Fatalf("Celeste = %+v", c)
	}
	if len(h.state.Lots) != 2 || len(h.state.Pending) != 3 || h.state.BidCount != 4 {
		t.Fatalf("after load: %s pending %d count %d", lotNames(h.state), len(h.state.Pending), h.state.BidCount)
	}

	d2, err := DecideCommand(h.state, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "Tunic", Amount: 1}}}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if d2.Autosave != nil {
		t.Fatal("append must not touch the autosave")
	}
	h.applyAll(d2.Events)
	if len(h.state.Lots) != 3 || h.state.Lots[2].Name != "Tunic" {
		t.Fatalf("after append: %s", lotNames(h.state))
	}

	// Undo the import, then the load: the original board and queue come back.
	if _, err := h.undo(streamer, d2.Events[0].Seq); err != nil {
		t.Fatal(err)
	}
	if _, err := h.undo(streamer, d.Events[0].Seq); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("after undos:\n got %+v\nwant %+v", normalize(h.state), normalize(before))
	}
}

func TestReplaceRejections(t *testing.T) {
	h := newHarness(t)
	h.ent = Entitlements{MaxLots: 3, MaxBids: 2}
	a := h.addLot("A", 0)
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(6000)})
	ok := []SavedLot{{Name: "x"}}
	cases := []struct {
		name  string
		cmd   ReplaceLots
		code  Code
		limit string
	}{
		{"bad mode", ReplaceLots{Mode: "merge", Reason: ReplaceReasonLoad, Lots: ok}, CodeInvalid, ""},
		{"reason clear", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonClear, Lots: ok}, CodeInvalid, ""},
		{"reason undo", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonUndo, Lots: ok}, CodeInvalid, ""},
		{"no lots", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad}, CodeInvalid, ""},
		{"long source name", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, SourceName: strings.Repeat("s", 101), Lots: ok}, CodeInvalid, ""},
		{"empty name", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: " "}}}, CodeInvalid, ""},
		{"amount above every bid at the cap", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", Amount: 2*MaxBidAmount + 1}}}, CodeInvalid, ""},
		{"negative amount", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", Amount: -1}}}, CodeInvalid, ""},
		{"bad lock", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", LockedBP: ptr(0)}}}, CodeInvalid, ""},
		{"lock sum with existing (append)", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", LockedBP: ptr(4000)}}}, CodeInvalid, ""},
		{"lock sum of new lots (replace)", ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", LockedBP: ptr(5000)}, {Name: "y", LockedBP: ptr(5000)}}}, CodeInvalid, ""},
		{"javascript link", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", Links: []Link{{Kind: "x", URL: "javascript:alert(1)"}}}}}, CodeInvalid, ""},
		{"too many links", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", Links: make([]Link, MaxLinksPerLot+1)}}}, CodeInvalid, ""},
		{"lot cap (append)", ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x"}, {Name: "y"}, {Name: "z"}}}, CodeLimit, LimitLots},
		{"lot cap (replace)", ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "w"}, {Name: "x"}, {Name: "y"}, {Name: "z"}}}, CodeLimit, LimitLots},
		{"bid cap", ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "x", Amount: 1}, {Name: "y", Amount: 1}, {Name: "z", Amount: 1}}}, CodeLimit, LimitBids},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := h.state.Clone()
			_, err := h.try(streamer, c.cmd)
			if CodeOf(err) != c.code {
				t.Fatalf("code = %q (err %v), want %q", CodeOf(err), err, c.code)
			}
			if c.limit != "" && err.(*Error).Limit != c.limit {
				t.Fatalf("limit = %q, want %q", err.(*Error).Limit, c.limit)
			}
			if !reflect.DeepEqual(before, h.state) {
				t.Fatal("a rejected load changed the state")
			}
		})
	}
	// The replace mode drops the existing locks, so 3 lots at 30 % each fit.
	h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonImport, Lots: []SavedLot{
		{Name: "x", LockedBP: ptr(3000)}, {Name: "y", LockedBP: ptr(3000)}, {Name: "z", LockedBP: ptr(3000)},
	}})
	if len(h.state.Lots) != 3 {
		t.Fatalf("lots = %s", lotNames(h.state))
	}
	appender := Actor{Kind: ActorModerator, ID: "m", Permissions: PermEditLots | PermChangeAmounts}
	if _, err := h.try(appender, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: ok}); CodeOf(err) != CodeForbidden {
		t.Fatalf("replace without Delete: err = %v", err)
	}
}

func TestClearAndReplaceDoNotExtendOnLeaderChange(t *testing.T) {
	h := newHarness(t)
	h.rules = TimerRules{ExtendOnLeaderChangeMs: 30_000, ExtendOnNewLotMs: 30_000}
	h.addLot("A", 10)
	h.do(streamer, StartTimer{})
	ev := h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "B", Amount: 99}}})
	if len(ev) != 1 {
		t.Fatalf("load extended the timer: %+v", ev)
	}
	if ev := h.do(streamer, ClearLots{}); len(ev) != 1 {
		t.Fatalf("clear extended the timer: %+v", ev)
	}
}

func TestUndoClearRefusedWhenQueueBidWasPlacedElsewhere(t *testing.T) {
	h := boardWithQueueBids(t)
	clear := h.do(streamer, ClearLots{})
	c := h.addLot("C", 0)
	h.do(streamer, PlacePendingBid{BidID: pendingWithAmount(t, h, 50), LotID: c.ID})
	_, err := h.undo(streamer, clear[0].Seq)
	if dep, ok := err.(*DependentsError); !ok || len(dep.Seqs) != 1 {
		t.Fatalf("err = %v, want the placement as a dependent", err)
	}
}

// TestTableRoundTripsThroughLoad: a saved table loads back to the same table, also when a
// lot total is above MaxBidAmount (it becomes several manual bids).
func TestTableRoundTripsThroughLoad(t *testing.T) {
	h := newHarness(t)
	big := h.addLot("Big", MaxBidAmount)
	h.do(streamer, AddCost{LotID: big.ID, Amount: MaxBidAmount})
	h.do(streamer, AddCost{LotID: big.ID, Amount: 7})
	small := h.addLot("Small", 3)
	h.do(streamer, LockLot{LotID: small.ID, LockedBP: ptr(1234)})
	h.do(streamer, PinLot{LotID: small.ID, Pinned: true})
	h.addLot("Zero", 0)
	table := TableOf(h.state)
	if table[0].Amount != 2*MaxBidAmount+7 {
		t.Fatalf("table = %+v", table)
	}
	ev := h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: table})
	if got := TableOf(h.state); !reflect.DeepEqual(got, table) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, table)
	}
	loaded := ev[0].Payload.(LotsReplaced).Added[0]
	if len(loaded.Bids) != 3 || loaded.Bids[2].Amount != 7 {
		t.Fatalf("big lot bids = %+v", loaded.Bids)
	}
	// The chunks count against the bid cap.
	h.ent = Entitlements{MaxBids: h.state.BidCount + 2}
	wantLimit(t, h, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: table[:1]}, LimitBids)
}

func TestReplaceOnEmptyBoardKeepsAutosave(t *testing.T) {
	h := newHarness(t)
	d, err := DecideCommand(h.state, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "A"}}}, h.ctx(streamer))
	if err != nil || len(d.Events) != 1 || d.Autosave != nil {
		t.Fatalf("decision = %+v, %v; want no autosave from an empty board", d, err)
	}
	empty := newHarness(t)
	d, err = DecideCommand(empty.state, EndAuction{}, empty.ctx(streamer))
	if err != nil || d.Autosave != nil {
		t.Fatalf("end with no lots: autosave = %+v, %v", d.Autosave, err)
	}
}

func TestReturnedBidsAreNotPlacedByAnyone(t *testing.T) {
	h := boardWithQueueBids(t)
	h.do(streamer, ClearLots{})
	for _, b := range h.state.Pending {
		if b.PlacedBy != "" {
			t.Fatalf("pending bid %s placedBy %q", b.ID, b.PlacedBy)
		}
	}
	a := h.addLot("A", 0)
	ev := h.do(streamer, PlacePendingBid{BidID: pendingWithAmount(t, h, 50), LotID: a.ID})
	if m := ev[0].Payload.(BidMoved); m.PlacedByFrom != "" || m.PlacedByTo != streamer.ID {
		t.Fatalf("moved = %+v", m)
	}
}

// pendingWithAmount is the id of the pending bid with the given amount.
func pendingWithAmount(t *testing.T, h *harness, amount int64) string {
	t.Helper()
	for _, b := range h.state.Pending {
		if b.Amount == amount {
			return b.ID
		}
	}
	t.Fatalf("no pending bid of %d", amount)
	return ""
}
