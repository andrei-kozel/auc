package auction

import (
	"encoding/json"
	"testing"
)

func paidSum(s Auction) int64 {
	var n int64
	for _, v := range paidPoints(s) {
		n += v
	}
	return n
}

func queuePaid(h *harness, id string, amt int64) Event {
	h.inject(BidQueued{Bid: Bid{ID: id, ParticipantID: "p-v", Amount: amt, Source: SourceTwitch, CreatedAt: t0}, Index: len(h.state.Pending)})
	return h.log[len(h.log)-1]
}

// H1 reproduction from the review.
func TestScratchH1Repro(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 0)
	q := queuePaid(h, "paid-1", 500)
	mod := Actor{Kind: ActorModerator, ID: "m", Permissions: PermChangeAmounts | PermUndoOthers}
	_, err := h.undo(mod, q.Seq)
	t.Logf("mod undo paid queued: %v (%s)", err, CodeOf(err))
	_, err = h.undo(streamer, q.Seq)
	t.Logf("streamer undo paid queued: %v (%s)", err, CodeOf(err))
	// target paid arrival + a dependent by someone else: order
	h.do(streamer, PlacePendingBid{BidID: "paid-1", LotID: h.lotByName("A").ID})
	_, err = h.undo(mod, q.Seq)
	t.Logf("with dependent, mod: %v (%s)", err, CodeOf(err))
}

// Bypass attempts: every path must keep paid points.
func TestScratchH1Bypass(t *testing.T) {
	type step func(h *harness) []Event
	h := newHarness(t)
	a := h.addLot("A", 10)
	b := h.addLot("B", 0)
	queuePaid(h, "paid-1", 500)
	queuePaid(h, "paid-2", 300)
	want := paidSum(h.state)
	check := func(what string) {
		t.Helper()
		if got := paidSum(h.state); got != want {
			t.Fatalf("%s: paid %d want %d", what, got, want)
		}
	}
	// split paid-1 then undo the split
	sp := h.do(streamer, SplitBid{BidID: "paid-1", Parts: []SplitPart{{LotID: a.ID, Amount: 200}, {LotID: b.ID, Amount: 300}}})
	check("split")
	if _, err := h.undo(streamer, sp[0].Seq); err != nil {
		t.Fatal(err)
	}
	check("undo split")
	// place paid-1 into A, merge A into B, undo merge
	pl := h.do(streamer, PlacePendingBid{BidID: "paid-1", LotID: a.ID})
	_ = pl
	mg := h.do(streamer, MergeLots{TargetLotID: b.ID, SourceLotIDs: []string{a.ID}})
	check("merge")
	if _, err := h.undo(streamer, mg[0].Seq); err != nil {
		t.Fatal(err)
	}
	check("undo merge")
	// clear then undo
	cl := h.do(streamer, ClearLots{})
	check("clear")
	if len(h.state.Pending) != 2 {
		t.Fatalf("pending after clear: %+v", h.state.Pending)
	}
	if _, err := h.undo(streamer, cl[0].Seq); err != nil {
		t.Fatal(err)
	}
	check("undo clear")
	// replace removing lot with paid bid, then undo
	rp := h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "R", Amount: 3}}})
	check("replace")
	if h.state.PendingIndex("paid-1") < 0 {
		t.Fatal("paid-1 not returned to the queue by replace")
	}
	// place paid-1 in the new lot R, then undo the replace (needs the move as dependent)
	r := h.lotByName("R")
	mv := h.do(streamer, PlacePendingBid{BidID: "paid-1", LotID: r.ID})
	_, err := h.undo(streamer, rp[0].Seq)
	if _, ok := err.(*DependentsError); !ok {
		t.Fatalf("want dependents, got %v", err)
	}
	if _, err := h.undo(streamer, rp[0].Seq, mv[0].Seq); err != nil {
		t.Fatal(err)
	}
	check("undo replace")
	// append adding lot; paid placed into it; undo append with dep
	ap := h.do(streamer, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "P", Amount: 3}}})
	mv2 := h.do(streamer, PlacePendingBid{BidID: "paid-2", LotID: h.lotByName("P").ID})
	if _, err := h.undo(streamer, ap[0].Seq, mv2[0].Seq); err != nil {
		t.Fatal(err)
	}
	check("undo append")
	// createLot from paid, undo both
	cr := h.do(streamer, CreateLotFromBid{BidID: "paid-2", Name: "N"})
	helper := Actor{Kind: ActorModerator, ID: "helper", Permissions: PermPlaceBids | PermUndoOthers}
	if _, err := h.undo(helper, cr[0].Seq, cr[1].Seq); err != nil {
		t.Fatalf("helper undo createLot: %v", err)
	}
	check("undo createLot")
	_ = step(nil)
}

// Regression probes.
func TestScratchRegressions(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 10)
	// own createLot by a PlaceBids-only helper
	helper := Actor{Kind: ActorModerator, ID: "helper", Permissions: PermPlaceBids | PermChangeAmounts}
	h.do(helper, AddPendingBid{Nickname: "v", Amount: 5})
	cr := h.do(Actor{Kind: ActorModerator, ID: "helper", Permissions: PermPlaceBids}, CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "N"})
	if _, err := h.undo(Actor{Kind: ActorModerator, ID: "helper", Permissions: PermPlaceBids}, cr[0].Seq, cr[1].Seq); err != nil {
		t.Errorf("own createLot undo: %v", err)
	}
	// undo of only the LotAdded of createLot (BidMoved is dependent) -> dependents, not forbidden
	h.do(helper, AddPendingBid{Nickname: "v", Amount: 5})
	cr = h.do(helper, CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "N2"})
	_, err := h.undo(Actor{Kind: ActorModerator, ID: "helper", Permissions: PermPlaceBids}, cr[0].Seq)
	t.Logf("undo LotAdded alone of createLot: %v", err)
	// clear by moderator with Delete only, then undo (own)
	del := Actor{Kind: ActorModerator, ID: "deleter", Permissions: PermDelete}
	cl := h.do(del, ClearLots{})
	if _, err := h.undo(del, cl[0].Seq); err != nil {
		t.Errorf("own clear undo with Delete: %v", err)
	}
	// streamer's clear undone by moderator Delete+UndoOthers
	cl = h.do(streamer, ClearLots{})
	if _, err := h.undo(Actor{Kind: ActorModerator, ID: "deleter", Permissions: PermDelete | PermUndoOthers}, cl[0].Seq); err != nil {
		t.Errorf("others' clear undo with Delete+UndoOthers: %v", err)
	}
}

// Same-batch heuristic: lot.add then queue.place into that lot with the same actor and time.
func TestScratchSameBatchHeuristic(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	h.step = 0 // same Now for the next commands, like one engine batch
	mod := Actor{Kind: ActorModerator, ID: "m", Permissions: PermEditLots | PermPlaceBids}
	added := h.do(mod, AddLot{Name: "L"})
	placed := h.do(mod, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: added[0].Payload.(LotAdded).Lot.ID})
	need, _ := undoPermission(added[0], &placed[0])
	t.Logf("LotAdded(lot.add)+BidMoved(queue.place) same actor+time: need %s", need)
}

// Old stored event JSON (as main wrote it) still decodes and replays; DecodeCommand strictness.
func TestScratchDecode(t *testing.T) {
	for _, c := range []struct{ typ, p string }{
		{"lot.lock", `{"lotId":"l","lockedBp":null}`},
		{"lot.lock", `{"lotId":"l"}`},
		{"lot.lock", `{"lotId":"l","lockedBP":5}`},
		{"lot.lock", `{"LotId":"l","lockedBp":5}`},
		{"lot.lock", `{"lotId":"l","lockedBp":5,"lockedBp":null}`},
		{"auction.end", `null`},
		{"lots.clear", `{}`},
		{"lots.clear", ``},
		{"timer.start", `null`},
		{"lots.replace", `{"mode":"append","reason":"load","lots":[{"Name":"x","amount":1}]}`},
		{"lot.add", `{"name":1}`},
		{"lot.add", `[]`},
		{"lot.add", `{"name":"a"} x`},
		{"queue.add", `{"nickname":"a","message":"","amount":1,"ParticipantID":"p"}`},
		{"lot.add", `{"name":"a","amount":1e100}`},
		{"undo", `{"seqs":[1,"x"]}`},
		{"lot.lock", `{"lotId":"l","lockedBp":null,"lotıd":"x"}`},
	} {
		cmd, err := DecodeCommand(c.typ, json.RawMessage(c.p))
		t.Logf("%s %s -> %#v / %v", c.typ, c.p, cmd, err)
	}
}

func TestScratchDependentsThenForbidden(t *testing.T) {
	h := newHarness(t)
	mod := Actor{Kind: ActorModerator, ID: "m", Permissions: PermEditLots}
	added := h.do(mod, AddLot{Name: "L"})
	ren := h.do(streamer, RenameLot{LotID: added[0].Payload.(LotAdded).Lot.ID, Name: "Z"})
	_, err := h.undo(mod, added[0].Seq)
	t.Logf("first: %v", err)
	_, err = h.undo(mod, added[0].Seq, ren[0].Seq)
	t.Logf("after confirming: %v", err)
}

func TestScratchMissingKeys(t *testing.T) {
	h := newHarness(t)
	l := h.addLot("A", 500)
	for _, c := range []struct{ typ, p string }{
		{"lot.setAmount", `{"lotId":"` + l.ID + `"}`},
		{"lot.pin", `{"lotId":"` + l.ID + `"}`},
		{"timer.set", `{}`},
	} {
		cmd, err := DecodeCommand(c.typ, json.RawMessage(c.p))
		if err != nil {
			t.Logf("%s: decode err %v", c.typ, err)
			continue
		}
		ev, err := h.try(streamer, cmd)
		t.Logf("%s %s -> %d events, err %v; lot total now %d", c.typ, c.p, len(ev), err, h.state.Lots[0].Total)
	}
}
