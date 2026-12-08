package auction

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Paid bids (M3, m3-design §2, §10.2 A).

var twitch = Actor{Kind: ActorIntegration, ID: "conn-1"}

// incoming is a paid bid as Deliver hands it over.
func incoming(id string, amount int64, message string) IncomingBid {
	return IncomingBid{
		InboxID: id, ParticipantID: "p-viewer-" + id, Source: SourceTwitch, ExternalID: "redemption-" + id,
		Amount: amount, ReceivedAt: t0, Nickname: "Viewer " + id, Message: message,
	}
}

// receive delivers a paid bid as the integration actor and returns the events.
func (h *harness) receive(in IncomingBid) []Event {
	h.t.Helper()
	return h.do(twitch, ReceiveBidCommand(in))
}

func eventTypes(events []Event) []EventType {
	out := make([]EventType, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}

func wantTypes(t *testing.T, events []Event, want ...EventType) {
	t.Helper()
	if got := eventTypes(events); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// --- receiveBid -----------------------------------------------------------------------------

func TestReceiveBidQueuesAndRecordsTheText(t *testing.T) {
	h := newHarness(t)
	orig := int64(5)
	in := incoming("r1", 300, "Silksong please")
	in.OriginalAmount, in.Currency = &orig, "EUR"
	in.ReceivedAt = t0.Add(-time.Minute + 123*time.Nanosecond)
	ev := h.receive(in)
	wantTypes(t, ev, EventBidQueued)
	if ev[0].Actor != (Actor{Kind: ActorIntegration, ID: "conn-1"}) {
		t.Fatalf("actor = %+v", ev[0].Actor)
	}
	b := h.state.Pending[0]
	want := Bid{ID: "r1", ParticipantID: "p-viewer-r1", InboxID: "r1", Amount: 300, OriginalAmount: &orig, Currency: "EUR",
		Source: SourceTwitch, ExternalID: "redemption-r1", CreatedAt: t0.Add(-time.Minute), FromQueue: true}
	if !reflect.DeepEqual(b, want) {
		t.Fatalf("bid = %+v\nwant %+v", b, want)
	}
	if len(h.texts) != 1 || h.texts[0] != (BidText{BidID: "r1", ParticipantID: "p-viewer-r1", Message: "Silksong please", ReceivedAt: t0.Add(-time.Minute)}) {
		t.Fatalf("texts = %+v", h.texts)
	}
	// The nickname and the message never enter an event (ADR-0013).
	raw, _ := json.Marshal(ev)
	if strings.Contains(string(raw), "Viewer r1") || strings.Contains(string(raw), "Silksong") {
		t.Fatalf("event holds personal data: %s", raw)
	}
	// No message, no text.
	h.receive(incoming("r2", 1, ""))
	if len(h.texts) != 1 {
		t.Fatalf("texts = %+v", h.texts)
	}
}

func TestReceiveBidRejections(t *testing.T) {
	h := newHarness(t)
	h.receive(incoming("dup", 10, ""))
	bad := func(f func(*IncomingBid)) IncomingBid {
		in := incoming("x", 10, "")
		f(&in)
		return in
	}
	cases := []struct {
		name string
		in   IncomingBid
		code Code
	}{
		{"no inbox id", bad(func(in *IncomingBid) { in.InboxID = "" }), CodeInvalid},
		{"no participant", bad(func(in *IncomingBid) { in.ParticipantID = "" }), CodeInvalid},
		{"manual source", bad(func(in *IncomingBid) { in.Source = SourceManual }), CodeInvalid},
		{"no source", bad(func(in *IncomingBid) { in.Source = "" }), CodeInvalid},
		{"no external id", bad(func(in *IncomingBid) { in.ExternalID = "" }), CodeInvalid},
		{"long external id", bad(func(in *IncomingBid) { in.ExternalID = strings.Repeat("x", 129) }), CodeInvalid},
		{"zero amount", bad(func(in *IncomingBid) { in.Amount = 0 }), CodeInvalid},
		{"amount above max", bad(func(in *IncomingBid) { in.Amount = MaxBidAmount + 1 }), CodeInvalid},
		{"no time", bad(func(in *IncomingBid) { in.ReceivedAt = time.Time{} }), CodeInvalid},
		{"already delivered", incoming("dup", 10, ""), CodeConflict},
	}
	for _, c := range cases {
		before := h.state.Clone()
		if _, err := h.try(twitch, ReceiveBidCommand(c.in)); CodeOf(err) != c.code {
			t.Errorf("%s: err = %v, want %s", c.name, err, c.code)
		}
		if !reflect.DeepEqual(before, h.state) {
			t.Errorf("%s: rejected receive changed the state", c.name)
		}
	}
	// M3 review L5: the bound is in characters, like the inbox column: 128 non-ASCII
	// characters (256 bytes) are accepted.
	if _, err := h.try(twitch, ReceiveBidCommand(bad(func(in *IncomingBid) { in.InboxID = "wide"; in.ExternalID = strings.Repeat("é", 128) }))); err != nil {
		t.Fatalf("128-character external id: %v", err)
	}
	h.ent = Entitlements{MaxBids: h.state.BidCount}
	wantLimit(t, h, ReceiveBidCommand(incoming("over", 10, "")), LimitBids)

	h.ent = Entitlements{}
	h.do(streamer, DeletePendingBid{BidID: "dup", PaidBids: PaidAccept})
	h.do(streamer, DeletePendingBid{BidID: "wide", PaidBids: PaidAccept})
	h.do(streamer, EndAuction{})
	if _, err := h.try(twitch, ReceiveBidCommand(incoming("late", 10, ""))); CodeOf(err) != CodeEnded {
		t.Fatalf("after the end: err = %v, want ended", err)
	}
}

func TestReceiveBidAutoAdd(t *testing.T) {
	type want struct {
		types []EventType
		lot   string // name of the lot the bid ends in; "" = queue
	}
	queued := want{types: []EventType{EventBidQueued}}
	joined := func(lot string) want { return want{types: []EventType{EventBidQueued, EventBidMoved}, lot: lot} }
	created := func(lot string) want {
		return want{types: []EventType{EventBidQueued, EventLotAdded, EventBidMoved}, lot: lot}
	}
	cases := []struct {
		name    string
		intake  IntakeRules
		message string
		nick    string
		setup   func(h *harness)
		want    want
	}{
		{"never ignores a match", IntakeRules{AutoAdd: AutoAddNever}, "Silksong", "", nil, queued},
		{"zero rules queue", IntakeRules{}, "Silksong", "", nil, queued},
		{"when matches: name key", IntakeRules{AutoAdd: AutoAddWhenMatches}, "  silksong ", "", nil, joined("Silksong")},
		{"when matches: cyrillic case", IntakeRules{AutoAdd: AutoAddWhenMatches}, "ВЕДЬМАК", "", nil, joined("Ведьмак")},
		{"when matches: no match queues", IntakeRules{AutoAdd: AutoAddWhenMatches}, "Tunic", "", nil, queued},
		{"when matches: empty message queues", IntakeRules{AutoAdd: AutoAddWhenMatches}, "", "", nil, queued},
		{"always: joins a match", IntakeRules{AutoAdd: AutoAddAlways}, "SILKSONG", "", nil, joined("Silksong")},
		{"always: creates a lot", IntakeRules{AutoAdd: AutoAddAlways}, " Tunic ", "", nil, created("Tunic")},
		{"always: multi-line message is one line", IntakeRules{AutoAdd: AutoAddAlways}, "Hollow\nKnight", "", nil, created("Hollow Knight")},
		{"always: empty message queues", IntakeRules{AutoAdd: AutoAddAlways}, "", "", nil, queued},
		{"always: message too long for a lot name queues", IntakeRules{AutoAdd: AutoAddAlways}, strings.Repeat("x", MaxLotNameLength+1), "", nil, queued},
		{"always: invisible message queues", IntakeRules{AutoAdd: AutoAddAlways}, "\u200b", "", nil, queued},
		{"always: lot cap queues", IntakeRules{AutoAdd: AutoAddAlways}, "Tunic", "", func(h *harness) { h.ent = Entitlements{MaxLots: 3} }, queued},
		{"always: overflow queues", IntakeRules{AutoAdd: AutoAddAlways}, "Silksong", "", func(h *harness) {
			h.inject(BidPlaced{LotID: h.lotByName("Silksong").ID, Bid: Bid{ID: "huge", ParticipantID: "v", Amount: 1<<63 - 1 - 200, Source: SourceTwitch, PlacedBy: "auto"}})
		}, queued},
		{"username: joins the viewer's lot", IntakeRules{AutoAdd: AutoAddWhenMatches, NameFrom: NameFromUsername}, "Silksong", "ведьмак", nil, joined("Ведьмак")},
		{"username: creates the viewer's lot", IntakeRules{AutoAdd: AutoAddAlways, NameFrom: NameFromUsername}, "Silksong", "Viewer One", nil, created("Viewer One")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.addLot("Silksong", 0)
			h.addLot("Ведьмак", 5)
			h.addLot("silksong", 0) // a second lot with the same key: the first one wins
			if c.setup != nil {
				c.setup(h)
			}
			h.intake = c.intake
			in := incoming("r1", 300, c.message)
			in.Nickname = c.nick
			lots := len(h.state.Lots)
			ev := h.receive(in)
			wantTypes(t, ev, c.want.types...)
			_, where := h.state.findBid("r1")
			switch {
			case c.want.lot == "" && where != pendingWhere:
				t.Fatalf("bid is in %q, want the queue", where)
			case c.want.lot != "":
				lot, _ := h.state.Lot(where)
				if lot.Name != c.want.lot || lot.ID != h.lotByName(c.want.lot).ID {
					t.Fatalf("bid is in %q (%s), want %q", lot.Name, lotNames(h.state), c.want.lot)
				}
				if b, _ := h.state.findBid("r1"); b.PlacedBy != "auto" {
					t.Fatalf("placedBy = %q, want auto", b.PlacedBy)
				}
			}
			if slices.Contains(c.want.types, EventLotAdded) != (len(h.state.Lots) == lots+1) {
				t.Fatalf("lots %d → %d", lots, len(h.state.Lots))
			}
		})
	}
}

func TestReceiveBidAutoExtends(t *testing.T) {
	h := newHarness(t)
	h.rules = TimerRules{InitialMs: 60_000, ExtendOnBidMs: 5_000, ExtendOnNewLotMs: 20_000, ExtendOnLeaderChangeMs: 10_000}
	h.addLot("A", 10)
	h.do(streamer, StartTimer{})
	ev := h.receive(incoming("r1", 1, "x"))
	wantTypes(t, ev, EventBidQueued, EventTimerChanged)
	if p := ev[1].Payload.(TimerChanged); p.Reason != TimerReasonExtend || ev[1].Actor.Kind != ActorSystem ||
		p.To.EndsAt.Sub(p.From.EndsAt) != 5*time.Second {
		t.Fatalf("extend = %+v by %+v", p, ev[1].Actor)
	}
	h.intake = IntakeRules{AutoAdd: AutoAddAlways}
	ev = h.receive(incoming("r2", 1, "B"))
	if last := ev[len(ev)-1].Payload.(TimerChanged); last.To.EndsAt.Sub(last.From.EndsAt) != 20*time.Second {
		t.Fatalf("new lot: extend by %v, want 20 s", last.To.EndsAt.Sub(last.From.EndsAt))
	}
	ev = h.receive(incoming("r3", 50, "B")) // B (51) overtakes A (10)
	if last := ev[len(ev)-1].Payload.(TimerChanged); last.To.EndsAt.Sub(last.From.EndsAt) != 10*time.Second {
		t.Fatalf("leader change: extend by %v, want 10 s", last.To.EndsAt.Sub(last.From.EndsAt))
	}
	// Removing paid bids never extends.
	ev = h.do(streamer, RemoveBid{LotID: h.lotByName("B").ID, BidID: "r3", PaidBids: PaidAccept})
	wantTypes(t, ev, EventPaidBidsRemoved)
}

func TestReceiveBidUndo(t *testing.T) {
	h := newHarness(t)
	h.addLot("Silksong", 0)
	h.intake = IntakeRules{AutoAdd: AutoAddAlways}

	queued := h.receive(incoming("q", 10, ""))
	if _, err := h.undo(streamer, queued[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a paid arrival: err = %v, want not_invertible", err)
	}

	joined := h.receive(incoming("j", 20, "silksong"))
	// Undoing the integration's events is someone else's: Undo others is needed.
	placer := Actor{Kind: ActorModerator, ID: "m", Permissions: PermPlaceBids}
	if _, err := h.undo(placer, joined[1].Seq); CodeOf(err) != CodeForbidden {
		t.Fatalf("undo of the auto placement without undo others: err = %v, want forbidden", err)
	}
	if _, err := h.undo(streamer, joined[1].Seq); err != nil {
		t.Fatal(err)
	}
	if _, where := h.state.findBid("j"); where != pendingWhere || h.lotByName("Silksong").Total != 0 {
		t.Fatalf("undo of the auto placement: bid in %q", where)
	}

	created := h.receive(incoming("c", 30, "Tunic"))
	wantTypes(t, created, EventBidQueued, EventLotAdded, EventBidMoved)
	if need, _ := undoPermission(created[1], &created[2]); need != PermPlaceBids {
		t.Fatalf("auto lot creation is undone as queue.createLot: need %s", need)
	}
	if _, err := h.undo(streamer, created[1].Seq); !errors.As(err, new(*DependentsError)) {
		t.Fatalf("undo of the auto lot alone: err = %v, want dependents", err)
	}
	if _, err := h.undo(streamer, created[1].Seq, created[2].Seq); err != nil {
		t.Fatal(err)
	}
	if _, where := h.state.findBid("c"); where != pendingWhere || len(h.state.Lots) != 1 {
		t.Fatalf("undo of the auto lot: bid in %q, lots %s", where, lotNames(h.state))
	}
	if h.state.BidCount != 3 {
		t.Fatalf("bid count = %d: undo must never lose a paid bid", h.state.BidCount)
	}
}

// --- removal commands ----------------------------------------------------------------------

// paidBoard builds a board for the five removal commands:
//
//	A: manual 100, paid "r1" (300), queue entry "q" (40)
//	B: manual 10, a part of the split paid "r2" (60)
//	C: the other part of "r2" (40)
//	M: manual 70 only
//	queue: paid "r3" (25), manual queue entry (15)
func paidBoard(t *testing.T) *harness {
	h := newHarness(t)
	a, b, c := h.addLot("A", 100), h.addLot("B", 10), h.addLot("C", 0)
	h.addLot("M", 70)
	h.receive(incoming("r1", 300, ""))
	h.do(streamer, PlacePendingBid{BidID: "r1", LotID: a.ID})
	h.do(streamer, AddPendingBid{Nickname: "q", Amount: 40})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	h.receive(incoming("r2", 100, ""))
	h.do(streamer, SplitBid{BidID: "r2", Parts: []SplitPart{{LotID: b.ID, Amount: 60}, {LotID: c.ID, Amount: 40}}})
	h.receive(incoming("r3", 25, ""))
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 15})
	h.redemptions = nil
	return h
}

// paidCase is one removal command on paidBoard.
type paidCase struct {
	name     string
	cmd      func(h *harness, c PaidChoice) Command
	affected []string // inbox ids that must leave; nil = a manual-only removal
	first    EventType
}

func paidCases() []paidCase {
	replace := func(m ReplaceMode) func(h *harness, c PaidChoice) Command {
		return func(_ *harness, c PaidChoice) Command {
			return ReplaceLots{Mode: m, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "S", Amount: 5}}, PaidBids: c}
		}
	}
	part := func(h *harness, lot string) string {
		for _, b := range h.lotByName(lot).Bids {
			if b.InboxID == "r2" {
				return b.ID
			}
		}
		h.t.Fatalf("no part of r2 in %s", lot)
		return ""
	}
	return []paidCase{
		{"queue.delete manual", func(h *harness, c PaidChoice) Command {
			return DeletePendingBid{BidID: pendingWithAmount(h.t.(*testing.T), h, 15), PaidBids: c}
		}, nil, EventBidRemoved},
		{"queue.delete paid", func(h *harness, c PaidChoice) Command { return DeletePendingBid{BidID: "r3", PaidBids: c} }, []string{"r3"}, ""},
		{"bid.remove manual", func(h *harness, c PaidChoice) Command {
			a := h.lotByName("A")
			return RemoveBid{LotID: a.ID, BidID: a.Bids[0].ID, PaidBids: c}
		}, nil, EventBidRemoved},
		{"bid.remove paid", func(h *harness, c PaidChoice) Command {
			return RemoveBid{LotID: h.lotByName("A").ID, BidID: "r1", PaidBids: c}
		}, []string{"r1"}, ""},
		{"bid.remove one part of a split", func(h *harness, c PaidChoice) Command {
			return RemoveBid{LotID: h.lotByName("C").ID, BidID: part(h, "C"), PaidBids: c}
		}, []string{"r2"}, ""},
		{"lot.delete manual only", func(h *harness, c PaidChoice) Command { return DeleteLot{LotID: h.lotByName("M").ID, PaidBids: c} }, nil, EventLotDeleted},
		{"lot.delete mixed", func(h *harness, c PaidChoice) Command { return DeleteLot{LotID: h.lotByName("A").ID, PaidBids: c} }, []string{"r1"}, EventLotDeleted},
		{"lot.delete with a split part", func(h *harness, c PaidChoice) Command { return DeleteLot{LotID: h.lotByName("B").ID, PaidBids: c} }, []string{"r2"}, EventLotDeleted},
		{"lot.delete paid only", func(h *harness, c PaidChoice) Command { return DeleteLot{LotID: h.lotByName("C").ID, PaidBids: c} }, []string{"r2"}, EventLotDeleted},
		{"lots.clear", func(h *harness, c PaidChoice) Command { return ClearLots{PaidBids: c} }, []string{"r1", "r2"}, EventLotsReplaced},
		{"lots.replace replace", replace(ReplaceModeReplace), []string{"r1", "r2"}, EventLotsReplaced},
		{"lots.replace append", replace(ReplaceModeAppend), nil, EventLotsReplaced},
	}
}

func TestPaidRemovalNeedsAChoice(t *testing.T) {
	for _, c := range paidCases() {
		t.Run(c.name, func(t *testing.T) {
			h := paidBoard(t)
			before := h.state.Clone()
			cmd := c.cmd(h, "")
			_, err := h.try(streamer, cmd)
			if c.affected == nil {
				if err != nil {
					t.Fatalf("a manual-only removal needs no choice: %v", err)
				}
				return
			}
			var de *Error
			if !errors.As(err, &de) || de.Code != CodePaidChoiceRequired || de.Count != len(c.affected) {
				t.Fatalf("err = %#v, want paid_choice_required with count %d", err, len(c.affected))
			}
			if !reflect.DeepEqual(before, h.state) {
				t.Fatal("a refused removal changed the state")
			}
			if _, err := h.try(streamer, c.cmd(h, "maybe")); CodeOf(err) != CodeInvalid {
				t.Fatalf("paidBids \"maybe\": err = %v, want invalid", err)
			}
		})
	}
}

func TestPaidRemovalManualOnlyIsUnchangedAndUndoable(t *testing.T) {
	for _, c := range paidCases() {
		if c.affected != nil {
			continue
		}
		for _, choice := range []PaidChoice{"", PaidRefund, PaidAccept} {
			t.Run(fmt.Sprint(c.name, "/", choice), func(t *testing.T) {
				h := paidBoard(t)
				before := h.state.Clone()
				ev := h.do(streamer, c.cmd(h, choice))
				if ev[0].Type != c.first || len(h.redemptions) != 0 {
					t.Fatalf("events %v, redemptions %v", eventTypes(ev), h.redemptions)
				}
				for _, e := range ev {
					if e.Type == EventPaidBidsRemoved {
						t.Fatal("a manual-only removal emitted PaidBidsRemoved")
					}
				}
				seqs := make([]int64, len(ev))
				for i, e := range ev {
					seqs[i] = e.Seq
				}
				if _, err := h.undo(streamer, seqs...); err != nil {
					t.Fatalf("undo: %v", err)
				}
				if !reflect.DeepEqual(sortedByNumber(before), sortedByNumber(h.state)) {
					t.Fatalf("undo did not restore the board: %s", lotNames(h.state))
				}
			})
		}
	}
}

func TestPaidRemoval(t *testing.T) {
	for _, c := range paidCases() {
		if c.affected == nil {
			continue
		}
		for _, choice := range []PaidChoice{PaidRefund, PaidAccept} {
			t.Run(fmt.Sprint(c.name, "/", choice), func(t *testing.T) {
				h := paidBoard(t)
				before := h.state.Clone()
				manualBefore := manualIDs(before)
				ev := h.do(streamer, c.cmd(h, choice))

				// Events: the command's own event (if any) marked paidRemoved, then one
				// PaidBidsRemoved with the whole redemptions.
				var removed *PaidBidsRemoved
				for i, e := range ev {
					switch p := e.Payload.(type) {
					case PaidBidsRemoved:
						if removed != nil || i != len(ev)-1 {
							t.Fatalf("events %v: want one PaidBidsRemoved, last", eventTypes(ev))
						}
						removed = &p
					case LotDeleted:
						if !p.PaidRemoved {
							t.Fatal("LotDeleted without paidRemoved")
						}
					case LotsReplaced:
						if !p.PaidRemoved {
							t.Fatal("LotsReplaced without paidRemoved")
						}
					default:
						t.Fatalf("unexpected %s", e.Type)
					}
				}
				if removed == nil || (c.first != "" && ev[0].Type != c.first) || (c.first == "" && len(ev) != 1) {
					t.Fatalf("events = %v", eventTypes(ev))
				}
				wantOutcome := map[PaidChoice]PaidOutcome{PaidRefund: PaidOutcomeRefund, PaidAccept: PaidOutcomeAccept}[choice]
				if removed.Outcome != wantOutcome {
					t.Fatalf("outcome = %s", removed.Outcome)
				}
				var gotIDs []string
				for _, r := range removed.Redemptions {
					gotIDs = append(gotIDs, r.InboxID)
					if len(r.Removed) != countRecords(before, r.InboxID) {
						t.Fatalf("redemption %s: %d records removed, %d existed", r.InboxID, len(r.Removed), countRecords(before, r.InboxID))
					}
				}
				slices.Sort(gotIDs)
				if !slices.Equal(gotIDs, c.affected) {
					t.Fatalf("removed %v, want %v", gotIDs, c.affected)
				}
				for _, id := range c.affected {
					if n := RedemptionCount(h.state, id); n != 0 {
						t.Fatalf("%d records of %s are still in the auction", n, id)
					}
				}
				// Redemption statuses: canceled for a refund, fulfilled otherwise.
				status := map[PaidChoice]RedemptionStatus{PaidRefund: RedemptionCanceled, PaidAccept: RedemptionFulfilled}[choice]
				if len(h.redemptions) != len(c.affected) {
					t.Fatalf("redemptions = %v", h.redemptions)
				}
				for _, r := range h.redemptions {
					if r.Status != status || !slices.Contains(c.affected, r.InboxID) {
						t.Fatalf("redemptions = %v, want %v as %s", h.redemptions, c.affected, status)
					}
				}
				// No paid bid went back to the queue, no unaffected paid bid moved.
				for _, b := range h.state.Pending {
					if isPaid(b) && b.ID != "r3" {
						t.Fatalf("paid bid %s is in the queue", b.ID)
					}
				}
				// Manual queue entries still return to the queue; nothing else manual stays
				// in deleted lots (checked by Check after every event).
				for id := range manualBefore {
					if _, where := h.state.findBid(id); where == "" && !manualDiscarded(ev, id) && !manualRemoved(ev, id) {
						t.Fatalf("manual bid %s vanished", id)
					}
				}
				// Not undoable, as a whole or in part.
				for _, e := range ev {
					if _, err := h.undo(streamer, e.Seq); CodeOf(err) != CodeNotInvertible {
						t.Fatalf("undo of %s: err = %v, want not_invertible", e.Type, err)
					}
				}
			})
		}
	}
}

func manualIDs(s Auction) map[string]bool {
	out := map[string]bool{}
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			if !isPaid(b) {
				out[b.ID] = true
			}
		}
	}
	for _, b := range s.Pending {
		if !isPaid(b) {
			out[b.ID] = true
		}
	}
	return out
}

func manualDiscarded(ev []Event, id string) bool {
	for _, e := range ev {
		switch p := e.Payload.(type) {
		case LotDeleted:
			if slices.Contains(p.DiscardedBidIDs, id) {
				return true
			}
		case LotsReplaced:
			if slices.Contains(p.DiscardedBidIDs, id) {
				return true
			}
		}
	}
	return false
}

func manualRemoved(ev []Event, id string) bool {
	for _, e := range ev {
		if p, ok := e.Payload.(BidRemoved); ok && p.Bid.ID == id {
			return true
		}
	}
	return false
}

func countRecords(s Auction, inboxID string) int { return RedemptionCount(s, inboxID) }

func TestPaidRemovalPermissions(t *testing.T) {
	for _, c := range paidCases() {
		if c.affected == nil {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			h := paidBoard(t)
			own := c.cmd(h, PaidRefund).permission()
			mod := Actor{Kind: ActorModerator, ID: "m", Permissions: own}
			// PD-5 (m4-design §4.6): either choice needs Refunds.
			for _, choice := range []PaidChoice{PaidRefund, PaidAccept} {
				if _, err := h.try(mod, c.cmd(h, choice)); CodeOf(err) != CodeForbidden {
					t.Fatalf("%s without Refunds: err = %v, want forbidden", choice, err)
				}
			}
			// No choice: the client is told paid bids are affected before anything else.
			if _, err := h.try(mod, c.cmd(h, "")); CodeOf(err) != CodePaidChoiceRequired {
				t.Fatalf("no choice without Refunds: err = %v, want paid_choice_required", err)
			}
			mod.Permissions |= PermRefunds
			if _, err := h.try(mod, c.cmd(h, PaidAccept)); err != nil {
				t.Fatalf("remove without refund with %s: %v", mod.Permissions, err)
			}
		})
	}
	// Refunds is checked only when paid bids are affected.
	h := paidBoard(t)
	mod := Actor{Kind: ActorModerator, ID: "m", Permissions: PermDelete}
	h.do(mod, DeleteLot{LotID: h.lotByName("M").ID, PaidBids: PaidRefund})
}

func TestPaidRemovalKeepsSurvivingLotsNonNegative(t *testing.T) {
	h := paidBoard(t)
	// B: manual 10 + part 60 of r2, lowered to 30 by a manual correction of -40.
	h.do(streamer, SetLotAmount{LotID: h.lotByName("B").ID, Amount: 30})
	// Removing r2 from C (or the whole C lot) would take B to -30.
	for _, cmd := range []Command{
		RemoveBid{LotID: h.lotByName("C").ID, BidID: h.lotByName("C").Bids[0].ID, PaidBids: PaidAccept},
		DeleteLot{LotID: h.lotByName("C").ID, PaidBids: PaidRefund},
	} {
		if _, err := h.try(streamer, cmd); CodeOf(err) != CodeConflict {
			t.Fatalf("%T: err = %v, want conflict", cmd, err)
		}
	}
	// Parts in lots the command deletes do not count: deleting B itself is fine, and so is
	// clearing the table.
	h2 := paidBoard(t)
	h2.do(streamer, SetLotAmount{LotID: h2.lotByName("B").ID, Amount: 30})
	ev := h2.do(streamer, DeleteLot{LotID: h2.lotByName("B").ID, PaidBids: PaidAccept})
	wantTypes(t, ev, EventLotDeleted, EventPaidBidsRemoved)
	if RedemptionCount(h2.state, "r2") != 0 || h2.lotByName("C").Total != 0 {
		t.Fatalf("after deleting B: %s", lotNames(h2.state))
	}
	h3 := paidBoard(t)
	h3.do(streamer, SetLotAmount{LotID: h3.lotByName("B").ID, Amount: 30})
	h3.do(streamer, ClearLots{PaidBids: PaidAccept})
	if len(h3.state.Lots) != 0 {
		t.Fatal("clear failed")
	}
}

func TestPaidRemovalAppendNeedsNoChoice(t *testing.T) {
	h := paidBoard(t)
	ev := h.do(streamer, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "S"}}})
	if p := ev[0].Payload.(LotsReplaced); p.PaidRemoved || len(ev) != 1 {
		t.Fatalf("append: %+v", ev)
	}
}

func TestPaidRemovalReplaceCountsLeavingBidsForTheCap(t *testing.T) {
	h := paidBoard(t)
	// 9 records on the board (5 manual, 1 r1, 2 parts of r2, 1 queue entry) + 2 pending.
	h.ent = Entitlements{MaxBids: h.state.BidCount}
	// Replacing removes every lot: the queue entry "q" returns, the rest leaves; the load adds
	// as many manual bids as the cap leaves room for.
	room := h.state.BidCount - len(h.state.Pending) - 1
	lots := make([]SavedLot, room)
	for i := range lots {
		lots[i] = SavedLot{Name: fmt.Sprint("L", i), Amount: 1}
	}
	h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: lots, PaidBids: PaidAccept})
	if h.state.BidCount != h.ent.MaxBids {
		t.Fatalf("bid count = %d, want %d", h.state.BidCount, h.ent.MaxBids)
	}
}

func TestPaidRemovalOfMoneyIsAlwaysAccepted(t *testing.T) {
	h := newHarness(t)
	in := incoming("d1", 500, "")
	in.Source = SourceDonationAlerts
	h.receive(in)
	h.receive(incoming("t1", 10, ""))
	h.do(streamer, DeletePendingBid{BidID: "d1", PaidBids: PaidRefund})
	h.do(streamer, DeletePendingBid{BidID: "t1", PaidBids: PaidRefund})
	want := []RedemptionRequest{{InboxID: "d1", Status: RedemptionFulfilled}, {InboxID: "t1", Status: RedemptionCanceled}}
	if !reflect.DeepEqual(h.redemptions, want) {
		t.Fatalf("redemptions = %v, want %v", h.redemptions, want)
	}
}

// TestPaidBidsRemovedBlocksUndoOfEarlierMoves: undoing an earlier event of a removed paid bid
// (its placement) finds the removal as a dependent and is refused; a removed paid bid never
// comes back.
func TestPaidBidsRemovedBlocksUndoOfEarlierMoves(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 0)
	h.intake = IntakeRules{AutoAdd: AutoAddWhenMatches}
	placed := h.receive(incoming("r1", 10, "a"))
	h.do(streamer, RemoveBid{LotID: h.lotByName("A").ID, BidID: "r1", PaidBids: PaidRefund})
	if _, err := h.undo(streamer, placed[1].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of the placement of a removed bid: err = %v, want not_invertible", err)
	}
	// Other events stay undoable: PaidBidsRemoved is not final.
	other := h.do(streamer, AddLot{Name: "B"})
	if _, err := h.undo(streamer, other[0].Seq); err != nil {
		t.Fatal(err)
	}
}

func TestPaidRemovalIndexesAcrossLists(t *testing.T) {
	// Two redemptions crossing in two lots: A = [r1-part, r2-part], B = [r2-part, r1-part],
	// plus manual bids in between. Each index is the position at removal time.
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	h.receive(incoming("r1", 10, ""))
	h.receive(incoming("r2", 20, ""))
	h.do(streamer, SplitBid{BidID: "r1", Parts: []SplitPart{{LotID: a.ID, Amount: 4}, {LotID: b.ID, Amount: 6}}})
	h.do(streamer, AddCost{LotID: a.ID, Amount: 1})
	h.do(streamer, AddCost{LotID: b.ID, Amount: 1})
	h.do(streamer, SplitBid{BidID: "r2", Parts: []SplitPart{{LotID: b.ID, Amount: 5}, {LotID: a.ID, Amount: 15}}})
	ev := h.do(streamer, ClearLots{PaidBids: PaidAccept})
	wantTypes(t, ev, EventLotsReplaced, EventPaidBidsRemoved)
	if len(h.state.Pending) != 0 || h.state.BidCount != 0 {
		t.Fatalf("after clear: pending %+v count %d", h.state.Pending, h.state.BidCount)
	}
	// And straight from the lots (bid.remove, nothing deleted).
	h2 := newHarness(t)
	a, b = h2.addLot("A", 0), h2.addLot("B", 0)
	h2.receive(incoming("r1", 10, ""))
	h2.do(streamer, SplitBid{BidID: "r1", Parts: []SplitPart{{LotID: a.ID, Amount: 4}, {LotID: b.ID, Amount: 6}}})
	h2.do(streamer, AddCost{LotID: a.ID, Amount: 1})
	h2.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID}}) // both parts in A
	ev = h2.do(streamer, RemoveBid{LotID: a.ID, BidID: h2.state.Lots[0].Bids[0].ID, PaidBids: PaidRefund})
	p := ev[0].Payload.(PaidBidsRemoved)
	if len(p.Redemptions) != 1 || len(p.Redemptions[0].Removed) != 2 || h2.lotByName("A").Total != 1 {
		t.Fatalf("payload %+v, A %+v", p, h2.lotByName("A"))
	}
}

// --- refundBids and twitchCanceled ---------------------------------------------------------

func TestRefundBids(t *testing.T) {
	h := paidBoard(t)
	if _, err := h.try(streamer, RefundCommand(nil)); CodeOf(err) != CodeInvalid {
		t.Fatalf("no ids: err = %v", err)
	}
	if _, err := h.try(streamer, RefundCommand([]string{"r1", "r1"})); CodeOf(err) != CodeInvalid {
		t.Fatalf("duplicate ids: err = %v", err)
	}
	if _, err := h.try(streamer, RefundCommand(make([]string, MaxRefundIDs+1))); CodeOf(err) != CodeInvalid {
		t.Fatalf("too many ids: err = %v", err)
	}
	deleter := Actor{Kind: ActorModerator, ID: "m", Permissions: PermDelete}
	if _, err := h.try(deleter, RefundCommand([]string{"r1"})); CodeOf(err) != CodeForbidden {
		t.Fatalf("without Refunds: err = %v", err)
	}

	ev := h.do(streamer, RefundCommand([]string{"r2", "gone", "r3"}))
	wantTypes(t, ev, EventPaidBidsRemoved)
	if p := ev[0].Payload.(PaidBidsRemoved); p.Outcome != PaidOutcomeRefund || len(p.Redemptions) != 2 {
		t.Fatalf("payload = %+v", p)
	}
	if RedemptionCount(h.state, "r2") != 0 || RedemptionCount(h.state, "r3") != 0 || RedemptionCount(h.state, "r1") != 1 {
		t.Fatalf("after refund: %s pending %v", lotNames(h.state), h.state.Pending)
	}
	want := map[string]RedemptionStatus{"r2": RedemptionCanceled, "r3": RedemptionCanceled, "gone": RedemptionCanceled}
	if len(h.redemptions) != 3 {
		t.Fatalf("redemptions = %v", h.redemptions)
	}
	for _, r := range h.redemptions {
		if want[r.InboxID] != r.Status {
			t.Fatalf("redemptions = %v", h.redemptions)
		}
	}
	if _, err := h.undo(streamer, ev[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a refund: err = %v", err)
	}

	// Ids without bids: no events, only the redemptions.
	h.redemptions = nil
	d, err := DecideCommand(h.state, RefundCommand([]string{"gone", "r2"}), h.ctx(streamer))
	if err != nil || len(d.Events) != 0 || len(d.Redemptions) != 2 {
		t.Fatalf("decision = %+v, %v", d, err)
	}

	// A surviving lot may not go negative.
	h.do(streamer, SetLotAmount{LotID: h.lotByName("A").ID, Amount: 50})
	if _, err := h.try(streamer, RefundCommand([]string{"r1"})); CodeOf(err) != CodeConflict {
		t.Fatalf("refund below zero: err = %v, want conflict", err)
	}
}

func TestTwitchCanceled(t *testing.T) {
	h := paidBoard(t)
	if _, err := h.try(twitch, CanceledOnTwitchCommand("")); CodeOf(err) != CodeInvalid {
		t.Fatalf("no id: err = %v", err)
	}
	// Unknown or gone: nothing to do.
	if ev := h.do(twitch, CanceledOnTwitchCommand("nope")); len(ev) != 0 {
		t.Fatal("canceled unknown id produced events")
	}
	// B holds r2's 60-part over a -40 correction: that part stays, C's part goes.
	h.do(streamer, SetLotAmount{LotID: h.lotByName("B").ID, Amount: 30})
	ev := h.do(twitch, CanceledOnTwitchCommand("r2"))
	wantTypes(t, ev, EventPaidBidsRemoved)
	if p := ev[0].Payload.(PaidBidsRemoved); p.Outcome != PaidOutcomeTwitch || len(p.Redemptions[0].Removed) != 1 || p.Redemptions[0].Removed[0].LotID != h.lotByName("C").ID {
		t.Fatalf("payload = %+v", p)
	}
	if RedemptionCount(h.state, "r2") != 1 || len(h.redemptions) != 0 {
		t.Fatalf("after cancel: %d records, redemptions %v", RedemptionCount(h.state, "r2"), h.redemptions)
	}
	if ev[0].Actor != (Actor{Kind: ActorIntegration, ID: "conn-1"}) {
		t.Fatalf("actor = %+v", ev[0].Actor)
	}
	// Pending and placed bids go entirely.
	h.do(twitch, CanceledOnTwitchCommand("r3"))
	h.do(twitch, CanceledOnTwitchCommand("r1"))
	if RedemptionCount(h.state, "r1")+RedemptionCount(h.state, "r3") != 0 {
		t.Fatal("canceled bids are still counted")
	}
}

func TestPaidBidsRemovedRoundTrip(t *testing.T) {
	h := paidBoard(t)
	ev := h.do(streamer, DeleteLot{LotID: h.lotByName("A").ID, PaidBids: PaidRefund})
	for _, e := range ev {
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var back Event
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(back, e) {
			t.Fatalf("round trip of %s:\n got %+v\nwant %+v", e.Type, back, e)
		}
	}
	if !strings.Contains(string(mustJSON(t, ev[0])), `"paidRemoved":true`) {
		t.Fatal("paidRemoved missing from the JSON")
	}
	// paidRemoved is omitted when false, so older readers see the M1 shape.
	plain := h.do(streamer, DeleteLot{LotID: h.lotByName("M").ID})
	if strings.Contains(string(mustJSON(t, plain[0])), "paidRemoved") {
		t.Fatal("paidRemoved present on a manual-only delete")
	}
	replayEquals(t, h)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestApplyPaidBidsRemovedVerifiesIndexes(t *testing.T) {
	h := paidBoard(t)
	bad := PaidBidsRemoved{Outcome: PaidOutcomeAccept, Redemptions: []RemovedRedemption{{InboxID: "r3",
		Removed: []RemovedBid{{LotID: "", Bid: Bid{ID: "r3"}, Index: 0}}}}} // r3 is at index 0? no: the queue is [r3, w]
	if _, err := Apply(h.state, Event{Seq: h.state.Seq + 1, Payload: bad}); err != nil {
		t.Fatalf("r3 is first in the queue: %v", err)
	}
	bad.Redemptions[0].Removed[0].Index = 1
	if _, err := Apply(h.state, Event{Seq: h.state.Seq + 1, Payload: bad}); CodeOf(err) != CodeConflict {
		t.Fatalf("wrong index: err = %v, want conflict", err)
	}
}

// TestPaidRemovalOfALotWithANegativeCorrection is the case behind the event order of
// m3-design §2.2 rule 4: a lot [paid 100, manual −50] (total 50) is deleted, cleared or
// replaced. Taking the paid bid out first would leave the lot at −50 between two events;
// instead the lot's own event goes first (its paid record passes through the queue) and
// PaidBidsRemoved follows. The harness runs Check after every event.
func TestPaidRemovalOfALotWithANegativeCorrection(t *testing.T) {
	cmds := map[string]func(h *harness) Command{
		"lot.delete": func(h *harness) Command { return DeleteLot{LotID: h.lotByName("A").ID, PaidBids: PaidRefund} },
		"lots.clear": func(*harness) Command { return ClearLots{PaidBids: PaidAccept} },
		"lots.replace": func(*harness) Command {
			return ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "S", Amount: 5}}, PaidBids: PaidAccept}
		},
	}
	for name, cmd := range cmds {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			a := h.addLot("A", 0)
			h.receive(incoming("r1", 100, ""))
			h.do(streamer, PlacePendingBid{BidID: "r1", LotID: a.ID})
			h.do(streamer, SetLotAmount{LotID: a.ID, Amount: 50}) // [paid 100, manual −50]
			if l := h.lotByName("A"); len(l.Bids) != 2 || l.Bids[1].Amount != -50 {
				t.Fatalf("lot = %+v", l)
			}
			ev := h.do(streamer, cmd(h))
			if len(ev) != 2 || ev[1].Type != EventPaidBidsRemoved {
				t.Fatalf("events = %v", eventTypes(ev))
			}
			switch p := ev[0].Payload.(type) {
			case LotDeleted:
				if !p.PaidRemoved || !slices.Contains(p.ReturnedBidIDs, "r1") || len(p.DiscardedBidIDs) != 1 {
					t.Fatalf("LotDeleted = %+v", p)
				}
			case LotsReplaced:
				if !p.PaidRemoved || !slices.Contains(p.ReturnedBidIDs, "r1") || len(p.DiscardedBidIDs) != 1 {
					t.Fatalf("LotsReplaced = %+v", p)
				}
			default:
				t.Fatalf("first event %s", ev[0].Type)
			}
			if rb := ev[1].Payload.(PaidBidsRemoved).Redemptions[0].Removed[0]; rb.LotID != "" || rb.Bid.ID != "r1" {
				t.Fatalf("removed %+v, want r1 from the queue", rb)
			}
			if RedemptionCount(h.state, "r1") != 0 || len(h.state.Pending) != 0 {
				t.Fatalf("after: %s pending %v", lotNames(h.state), h.state.Pending)
			}
			replayEquals(t, h)
		})
	}
}
