package auction

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeNickname(t *testing.T) {
	cases := []struct {
		raw, display, key string
		bad               bool
	}{
		{"  viewer_one ", "viewer_one", "name:viewer_one", false},
		{"Big \t  Boss\nMan", "Big Boss Man", "name:big boss man", false},
		{"   ", "Anonymous", "name:anonymous", false},
		{"ВЕДЬМАК", "ВЕДЬМАК", "name:ведьмак", false},
		{strings.Repeat("я", MaxNicknameLength), strings.Repeat("я", MaxNicknameLength), "name:" + strings.Repeat("я", MaxNicknameLength), false},
		{strings.Repeat("я", MaxNicknameLength+1), "", "", true},
		{"bad\x00name", "", "", true},
		{"\xff", "", "", true},
	}
	for _, c := range cases {
		display, key, err := NormalizeNickname(c.raw)
		if (err != nil) != c.bad || display != c.display || key != c.key {
			t.Errorf("NormalizeNickname(%q) = %q, %q, %v; want %q, %q, bad=%v", c.raw, display, key, err, c.display, c.key, c.bad)
		}
	}
}

func TestParticipantRefsAndBind(t *testing.T) {
	cmd := AddPendingBid{Nickname: " Viewer  One ", Message: "hi", Amount: 5}
	refs := ParticipantRefs(cmd)
	want := []ParticipantRef{{Source: SourceManual, Key: "name:viewer one", Nickname: "Viewer One"}}
	if !reflect.DeepEqual(refs, want) {
		t.Fatalf("refs = %+v, want %+v", refs, want)
	}
	bound := BindParticipants(cmd, []string{"p-9"}).(AddPendingBid)
	if bound.ParticipantID != "p-9" {
		t.Fatalf("bound = %+v", bound)
	}
	if ParticipantRefs(AddLot{Name: "x", Amount: 5}) != nil || ParticipantRefs(AddPendingBid{Nickname: strings.Repeat("x", 65)}) != nil {
		t.Fatal("refs for a command without (valid) named participants")
	}
	if got := BindParticipants(cmd, nil); !reflect.DeepEqual(got, cmd) {
		t.Fatal("count mismatch changed the command")
	}
}

func TestQueueAddPlaceAndDelete(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("Silksong", 0)
	d, err := DecideCommand(h.state, BindParticipants(AddPendingBid{Nickname: "viewer_one", Message: " silksong pls ", Amount: 300}, []string{"p-v1"}), h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	q := d.Events[0].Payload.(BidQueued)
	if !q.Bid.FromQueue || q.Bid.Source != SourceManual || q.Bid.ParticipantID != "p-v1" || q.Bid.PlacedBy != "" || q.Index != 0 {
		t.Fatalf("queued bid = %+v", q)
	}
	wantText := []BidText{{BidID: q.Bid.ID, ParticipantID: "p-v1", Message: "silksong pls", ReceivedAt: h.now}}
	if !reflect.DeepEqual(d.Texts, wantText) {
		t.Fatalf("texts = %+v, want %+v", d.Texts, wantText)
	}
	h.applyAll(d.Events)

	ev := h.do(streamer, PlacePendingBid{BidID: q.Bid.ID, LotID: lot.ID})
	m := ev[0].Payload.(BidMoved)
	if m.From != (BidLocation{"", 0}) || m.To != (BidLocation{lot.ID, 0}) || m.PlacedByTo != streamer.ID {
		t.Fatalf("moved = %+v", m)
	}
	if got := h.lotByName("Silksong"); got.Total != 300 || got.Bids[0].PlacedBy != streamer.ID || len(h.state.Pending) != 0 {
		t.Fatalf("after place: %+v pending %v", got, h.state.Pending)
	}

	// Deleting the lot returns the queue entry; a manual bid on it is discarded.
	h.do(streamer, AddCost{LotID: lot.ID, Amount: 50})
	del := h.do(streamer, DeleteLot{LotID: lot.ID})[0].Payload.(LotDeleted)
	if len(del.ReturnedBidIDs) != 1 || len(del.DiscardedBidIDs) != 1 || len(h.state.Pending) != 1 || h.state.BidCount != 1 {
		t.Fatalf("delete = %+v, pending %v, count %d", del, h.state.Pending, h.state.BidCount)
	}

	rm := h.do(streamer, DeletePendingBid{BidID: q.Bid.ID})[0].Payload.(BidRemoved)
	if rm.LotID != "" || rm.Index != 0 || len(h.state.Pending) != 0 || h.state.BidCount != 0 {
		t.Fatalf("queue.delete = %+v, state %+v", rm, h.state)
	}
	if got := refStrings(rm.Touches()); !reflect.DeepEqual(got, []string{"bid:" + q.Bid.ID}) {
		t.Fatalf("pending BidRemoved touches = %v", got)
	}
}

func TestQueueAddWithoutMessageHasNoText(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddPendingBid{Nickname: "", Message: "   ", Amount: 1})
	if len(h.texts) != 0 {
		t.Fatalf("texts = %+v", h.texts)
	}
	if h.state.Pending[0].ParticipantID != "p-name:anonymous" {
		t.Fatalf("empty nickname bound to %q", h.state.Pending[0].ParticipantID)
	}
}

func TestCreateLotFromBid(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 10)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 70})
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 30})
	bid := h.state.Pending[1]
	ev := h.do(streamer, CreateLotFromBid{BidID: bid.ID, Name: " Hades II "})
	if len(ev) != 2 || ev[0].Type != EventLotAdded || ev[1].Type != EventBidMoved {
		t.Fatalf("events = %+v", ev)
	}
	lot := h.lotByName("Hades II")
	if lot.Number != 2 || lot.Type != "games" || lot.Total != 30 || len(h.state.Pending) != 1 {
		t.Fatalf("lot = %+v, pending %v", lot, h.state.Pending)
	}
}

func TestSetLotAmountAndPin(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 100)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 300})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: lot.ID})

	ev := h.do(streamer, SetLotAmount{LotID: lot.ID, Amount: 120})
	bp := ev[0].Payload.(BidPlaced)
	if bp.Bid.Amount != -280 || bp.Bid.Source != SourceManual || bp.Bid.ParticipantID != "p-streamer-1" {
		t.Fatalf("correction bid = %+v", bp.Bid)
	}
	if got := h.lotByName("A").Total; got != 120 {
		t.Fatalf("total = %d, want 120", got)
	}
	if ev := h.do(streamer, SetLotAmount{LotID: lot.ID, Amount: 120}); len(ev) != 0 {
		t.Fatalf("same amount produced %v", ev)
	}
	// Removing the paid 300 would leave -180: refused, the lot stays ≥ 0.
	paid := h.lotByName("A").Bids[1]
	if _, err := h.try(streamer, RemoveBid{LotID: lot.ID, BidID: paid.ID}); CodeOf(err) != CodeConflict {
		t.Fatalf("remove making total negative: err = %v, want conflict", err)
	}
	h.do(streamer, SetLotAmount{LotID: lot.ID, Amount: 0})
	if got := h.lotByName("A").Total; got != 0 {
		t.Fatalf("total = %d, want 0", got)
	}

	ev = h.do(streamer, PinLot{LotID: lot.ID, Pinned: true})
	if p := ev[0].Payload.(LotPinned); p.From || !p.To || !h.lotByName("A").Pinned {
		t.Fatalf("pin = %+v", p)
	}
	if ev := h.do(streamer, PinLot{LotID: lot.ID, Pinned: true}); len(ev) != 0 {
		t.Fatal("pinning a pinned lot produced events")
	}
}

func TestLotAndQueueRejections(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	pending := h.state.Pending[0].ID

	cases := []struct {
		name string
		cmd  Command
		code Code
	}{
		{"lot.add amount above max", AddLot{Name: "B", Amount: MaxBidAmount + 1}, CodeInvalid},
		{"addCost above max", AddCost{LotID: lot.ID, Amount: MaxBidAmount + 1}, CodeInvalid},
		{"setAmount negative", SetLotAmount{LotID: lot.ID, Amount: -1}, CodeInvalid},
		{"setAmount unknown lot", SetLotAmount{LotID: "nope", Amount: 1}, CodeNotFound},
		{"pin unknown lot", PinLot{LotID: "nope", Pinned: true}, CodeNotFound},
		{"queue.add zero", AddPendingBid{Nickname: "v", Amount: 0}, CodeInvalid},
		{"queue.add long nickname", AddPendingBid{Nickname: strings.Repeat("n", 65), Amount: 1, ParticipantID: "p"}, CodeInvalid},
		{"queue.add long message", AddPendingBid{Nickname: "v", Message: strings.Repeat("m", 501), Amount: 1}, CodeInvalid},
		{"queue.place unknown bid", PlacePendingBid{BidID: "nope", LotID: lot.ID}, CodeNotFound},
		{"queue.place unknown lot", PlacePendingBid{BidID: pending, LotID: "nope"}, CodeNotFound},
		{"queue.createLot unknown bid", CreateLotFromBid{BidID: "nope", Name: "x"}, CodeNotFound},
		{"queue.createLot empty name", CreateLotFromBid{BidID: pending, Name: " "}, CodeInvalid},
		{"queue.delete unknown", DeletePendingBid{BidID: "nope"}, CodeNotFound},
		{"remove pending bid via bid.remove", RemoveBid{LotID: lot.ID, BidID: pending}, CodeNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := h.try(streamer, c.cmd); CodeOf(err) != c.code {
				t.Fatalf("code = %q (err %v), want %q", CodeOf(err), err, c.code)
			}
		})
	}
	// Without binding, queue.add is refused (the engine must resolve the participant).
	if _, err := Decide(h.state, AddPendingBid{Nickname: "v", Amount: 1}, h.ctx(streamer)); CodeOf(err) != CodeInvalid {
		t.Fatalf("unbound queue.add: err = %v", err)
	}
	// Manual bids need the actor's participant.
	ctx := h.ctx(streamer)
	ctx.ActorParticipantID = ""
	if _, err := Decide(h.state, AddCost{LotID: lot.ID, Amount: 1}, ctx); CodeOf(err) != CodeInvalid {
		t.Fatalf("manual bid without participant: err = %v", err)
	}
}

func TestPermissionsOfNewCommands(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 0)
	placer := Actor{Kind: ActorModerator, ID: "m", Permissions: PermPlaceBids}
	cases := []struct {
		cmd  Command
		need Permission
	}{
		{AddLot{Name: "x"}, PermEditLots},
		{AddLot{Name: "x", Amount: 1}, PermEditLots | PermChangeAmounts},
		{SetLotAmount{LotID: lot.ID, Amount: 1}, PermChangeAmounts},
		{PinLot{LotID: lot.ID, Pinned: true}, PermEditLots},
		{AddPendingBid{Nickname: "v", Amount: 1}, PermChangeAmounts},
		{DeletePendingBid{BidID: "x"}, PermDelete},
		{ReplaceLots{Mode: ReplaceModeAppend}, PermEditLots | PermChangeAmounts},
		{ReplaceLots{Mode: ReplaceModeReplace}, PermEditLots | PermChangeAmounts | PermDelete},
		{MergeLots{}, PermGroupLots},
		{RenameAuction{}, PermEditSettings},
		{EndAuction{}, PermPickWinner},
		{StartTimer{}, PermTimer},
	}
	for _, c := range cases {
		if got := c.cmd.permission(); got != c.need {
			t.Errorf("%T permission = %b, want %b", c.cmd, got, c.need)
		}
		if _, err := Decide(h.state, c.cmd, h.ctx(placer)); CodeOf(err) != CodeForbidden && !placer.Permissions.Has(c.need) {
			t.Errorf("%T by a placer: err = %v, want forbidden", c.cmd, err)
		}
	}
	if !AllPermissions.Has(PermGroupLots | PermEditSettings) {
		t.Fatal("AllPermissions misses the M1 permissions")
	}
}
