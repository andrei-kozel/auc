package auction

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// describeSamples holds one event of every type. A new event type fails
// TestDescribeCoversEveryType until it has a sample here, a category and a description.
func describeSamples() map[EventType]Event {
	manual := Bid{ID: "b1", ParticipantID: "p1", Amount: 10, Source: SourceManual, CreatedAt: t0, PlacedBy: "s"}
	paid := Bid{ID: "b2", ParticipantID: "p2", InboxID: "i1", Amount: 500, Source: SourceTwitch, CreatedAt: t0, PlacedBy: "auto"}
	lot := Lot{ID: "l1", Number: 1, Name: "Hades", Bids: []Bid{manual, paid}, Total: 510}
	other := Lot{ID: "l2", Number: 2, Name: "Celeste", Bids: []Bid{}}
	bp := 2500
	timer := Timer{State: TimerStopped, RemainingMs: 60_000}
	running := Timer{State: TimerRunning, EndsAt: t0.Add(90 * time.Second), RunningSince: t0}
	p := map[EventType]Payload{
		EventAuctionCreated:     AuctionCreated{ID: "a", StreamerID: "s", Name: "Friday", Type: "games", CreatedAt: t0, Timer: timer},
		EventAuctionRenamed:     AuctionRenamed{From: "A", To: "B"},
		EventAuctionTypeChanged: AuctionTypeChanged{From: AuctionType{Type: "games"}, To: AuctionType{Type: "movies"}},
		EventLotAdded:           LotAdded{Lot: lot},
		EventLotRenamed:         LotRenamed{LotID: "l1", From: "A", To: "B"},
		EventLotDeleted:         LotDeleted{Lot: lot, ReturnedBidIDs: []string{"b2"}, DiscardedBidIDs: []string{"b1"}},
		EventLotRestored:        LotRestored{Lot: lot},
		EventLotPinned:          LotPinned{LotID: "l1", To: true},
		EventLotLockChanged:     LotLockChanged{LotID: "l1", ToBP: &bp},
		EventBidPlaced:          BidPlaced{LotID: "l1", Bid: manual},
		EventBidRemoved:         BidRemoved{LotID: "l1", Bid: manual},
		EventBidQueued:          BidQueued{Bid: paid},
		EventBidMoved:           BidMoved{BidID: "b2", To: BidLocation{LotID: "l1"}},
		EventBidSplit:           BidSplit{Source: paid, Parts: []SplitPartBid{{LotID: "l1", Bid: paid}, {LotID: "l2", Bid: paid}}},
		EventSplitReverted:      SplitReverted{Source: paid, Parts: []SplitPartBid{{LotID: "l1", Bid: paid}}},
		EventLotsMerged:         LotsMerged{TargetLotID: "l1", Sources: []MergeSource{{Lot: other, Index: 1}}},
		EventMergeReverted:      MergeReverted{TargetLotID: "l1", Sources: []MergeSource{{Lot: other, Index: 1}}},
		EventLotsReplaced:       LotsReplaced{Reason: ReplaceReasonClear, Removed: []Lot{lot}, ReturnedBidIDs: []string{"b2"}, Added: []Lot{}},
		EventTimerChanged:       TimerChanged{Reason: TimerReasonStart, From: timer, To: running},
		EventTimerEnded:         TimerEnded{EndsAt: t0, From: running, To: Timer{State: TimerStopped}},
		EventAuctionEnded:       AuctionEnded{Winner: Winner{LotID: "l1", Total: 510, Method: EndTopBid}},
		EventUndoApplied:        UndoApplied{Targets: []int64{3, 4}},
		EventWheelSpun:          WheelSpun{Spin: Spin{Slots: []WheelSlot{{Key: "l1", Weight: 1}, {Key: "l2", Weight: 1}}, WinnerIndex: 1}},
		EventWheelGameStarted:   WheelGameStarted{Game: Game{ID: "g", Format: FormatBattle}},
		EventWheelGameCancelled: WheelGameCancelled{GameID: "g", Format: FormatDropout},
		EventWheelLotExcluded:   WheelLotExcluded{LotID: "l1", Out: true},
		EventWheelSealed:        WheelSealed{Seal: Seal{ID: "t", N: 1}},
		EventPaidBidsRemoved: PaidBidsRemoved{Outcome: PaidOutcomeRefund, Redemptions: []RemovedRedemption{
			{InboxID: "i1", Removed: []RemovedBid{{LotID: "l1", Bid: paid}}}}},
		EventCheckStarted:     CheckStarted{InboxID: "i1", Item: &hades},
		EventBidChecked:       BidChecked{InboxID: "i1", Check: BidCheck{State: CheckDone, Run: 4, Route: RouteAdd, Score: 9, Item: &hades}},
		EventCheckChanged:     CheckChanged{InboxID: "i1", From: &BidCheck{State: CheckDone, Run: 4, Route: RouteReview, Score: 5}, To: &BidCheck{State: CheckDone, Run: 4, Route: RouteReview, Score: 5, Override: 8}},
		EventRolledBack:       sampleRolledBack(lot, other, manual, paid),
		EventRollbackReverted: RollbackReverted(sampleRolledBack(lot, other, manual, paid)),
	}
	out := map[EventType]Event{}
	for t, pl := range p {
		out[t] = Event{Seq: 5, Type: t, V: 1, At: t0, Actor: streamer, Payload: pl}
	}
	return out
}

func TestDescribeCoversEveryType(t *testing.T) {
	samples := describeSamples()
	for typ := range payloadCodecs {
		e, ok := samples[typ]
		if !ok {
			t.Errorf("%s: no sample in describeSamples", typ)
			continue
		}
		if CategoryOf(typ) == "" {
			t.Errorf("%s: no category", typ)
		}
		ch := Describe(e)
		if len(ch) == 0 {
			t.Errorf("%s: no changes", typ)
		}
		for _, c := range ch {
			if c.Entity == "" || c.Field == "" {
				t.Errorf("%s: change without entity or field: %+v", typ, c)
			}
			for _, v := range []json.RawMessage{c.From, c.To} {
				if v != nil && !json.Valid(v) {
					t.Errorf("%s: invalid JSON value %q", typ, v)
				}
			}
		}
	}
	for typ := range categories {
		if _, ok := payloadCodecs[typ]; !ok {
			t.Errorf("category for unknown type %s", typ)
		}
	}
}

func changeOf(t *testing.T, ch []Change, entity, id, field string) Change {
	t.Helper()
	for _, c := range ch {
		if c.Entity == entity && c.ID == id && c.Field == field {
			return c
		}
	}
	t.Fatalf("no %s %q %s in %+v", entity, id, field, ch)
	return Change{}
}

func TestDescribeValues(t *testing.T) {
	s := describeSamples()

	ch := Describe(s[EventBidQueued])
	if got := string(changeOf(t, ch, "bid", "b2", "added").To); got != `{"lot":null,"participant":"p2","source":"twitch"}` {
		t.Errorf("queued bid: %s", got)
	}
	if got := string(changeOf(t, ch, "bid", "b2", "amount").To); got != "500" {
		t.Errorf("queued amount: %s", got)
	}

	ch = Describe(s[EventBidMoved])
	if c := changeOf(t, ch, "bid", "b2", "place"); string(c.From) != "null" || string(c.To) != `"l1"` {
		t.Errorf("move from the queue: %s → %s", c.From, c.To)
	}

	// A deleted lot: its paid bid goes back to the queue, its manual bid is dropped with its amount.
	ch = Describe(s[EventLotDeleted])
	if c := changeOf(t, ch, "lot", "l1", "removed"); string(c.From) != `{"number":1,"name":"Hades","total":510,"bids":2}` {
		t.Errorf("deleted lot: %s", c.From)
	}
	if c := changeOf(t, ch, "bid", "b2", "place"); string(c.From) != `"l1"` || string(c.To) != "null" {
		t.Errorf("returned bid: %s → %s", c.From, c.To)
	}
	if c := changeOf(t, ch, "bid", "b1", "amount"); string(c.From) != "10" || c.To != nil {
		t.Errorf("discarded amount: %s → %s", c.From, c.To)
	}

	ch = Describe(s[EventLotLockChanged])
	if c := changeOf(t, ch, "lot", "l1", "lock"); string(c.From) != "null" || string(c.To) != "2500" {
		t.Errorf("lock: %s → %s", c.From, c.To)
	}

	// A running timer shows the time left at the event, not its deadline.
	ch = Describe(s[EventTimerChanged])
	if c := changeOf(t, ch, "timer", "", "state"); string(c.To) != `{"state":"running","remainingMs":90000}` {
		t.Errorf("timer: %s", c.To)
	}

	ch = Describe(s[EventWheelSpun])
	if c := changeOf(t, ch, "wheel", "", "outcome"); string(c.To) != `"l2"` {
		t.Errorf("spin winner: %s", c.To)
	}
}

func TestDescribeIsBounded(t *testing.T) {
	var lots []Lot
	for i := range 40 {
		lots = append(lots, Lot{ID: fmt.Sprint("l", i), Number: i + 1, Name: "x", Bids: []Bid{}})
	}
	ch := Describe(Event{Type: EventLotsReplaced, Payload: LotsReplaced{Reason: ReplaceReasonLoad, Removed: lots, Added: lots}})
	if len(ch) != MaxDescribedChanges+1 {
		t.Fatalf("changes: %d", len(ch))
	}
	last := ch[len(ch)-1]
	// 1 replace + 80 lot changes = 81; 50 kept, 31 left out.
	if last.Field != ChangeFieldMore || string(last.To) != "31" {
		t.Errorf("more: %+v", last)
	}
}

// TestDescribeHasNoNamesOfPeople: the generator's typed nicknames never reach a change; only
// participant ids do (P4).
func TestDescribeHasNoNamesOfPeople(t *testing.T) {
	for seed := range uint64(10) {
		g := newGenerator(t, seed)
		g.withEnd = true
		for range 150 {
			_, cmd := g.command()
			_, _ = g.h.try(streamer, cmd)
		}
		for _, e := range g.h.log {
			data, err := json.Marshal(Describe(e))
			if err != nil {
				t.Fatal(err)
			}
			lower := strings.ToLower(string(data))
			for _, banned := range []string{"\"viewer ", "msg "} {
				if strings.Contains(lower, banned) {
					t.Fatalf("seed %d %s: %s contains %q", seed, e.Type, data, banned)
				}
			}
			if CategoryOf(e.Type) == "" {
				t.Fatalf("%s has no category", e.Type)
			}
		}
	}
}

func TestCommandTargetsSkipsAutoExtend(t *testing.T) {
	events := []Event{
		{Seq: 7, Type: EventBidMoved, Payload: BidMoved{BidID: "b"}},
		{Seq: 8, Type: EventTimerChanged, Payload: TimerChanged{Reason: TimerReasonExtend}},
		{Seq: 9, Type: EventTimerChanged, Payload: TimerChanged{Reason: TimerReasonAdd}},
	}
	if got := CommandTargets(events); !slices.Equal(got, []int64{7, 9}) {
		t.Errorf("targets: %v", got)
	}
}

func TestTypesIn(t *testing.T) {
	got := TypesIn([]Category{CategoryTimer, CategoryPaid})
	want := []EventType{EventPaidBidsRemoved, EventTimerChanged, EventTimerEnded}
	if !slices.Equal(got, want) {
		t.Errorf("types: %v", got)
	}
	if got := TypesIn([]Category{CategoryRollback}); !slices.Equal(got, []EventType{EventRollbackReverted, EventRolledBack}) {
		t.Errorf("rollback types: %v", got)
	}
	if _, ok := ParseCategory("lots"); !ok {
		t.Error("lots")
	}
	if _, ok := ParseCategory("nope"); ok {
		t.Error("nope")
	}
}

func TestLotsIn(t *testing.T) {
	s := describeSamples()
	if got := LotsIn(s[EventLotsMerged]); len(got) != 1 || got[0].ID != "l2" {
		t.Errorf("merge: %+v", got)
	}
	if got := LotsIn(s[EventLotRenamed]); got != nil {
		t.Errorf("rename: %+v", got)
	}
}
