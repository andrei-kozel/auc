package auction

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

// --- touches completeness (m1-design §2.4, §10.1) ----------------------------------------

// checkTouches verifies that e's touches cover everything Apply changed between before and
// after: the auction fields, the timer, every lot whose header or bid list changed and every
// bid that was added, removed, moved or changed. Untouched lots and untouched bids keep their
// relative order, so the client can apply ops by id.
func checkTouches(before, after Auction, e Event) error {
	touched := map[EntityRef]bool{}
	for _, r := range e.Touches() {
		touched[r] = true
	}
	if !reflect.DeepEqual(metaOf(before), metaOf(after)) && !touched[auctionRef] {
		return fmt.Errorf("%s changed the auction fields without touching auction", e.Type)
	}
	if !before.Timer.Equal(after.Timer) && !touched[timerRef] {
		return fmt.Errorf("%s changed the timer without touching it", e.Type)
	}
	if !reflect.DeepEqual(before.Spin, after.Spin) && !touched[wheelRef] {
		return fmt.Errorf("%s changed the wheel spin without touching it", e.Type)
	}

	lotsB, lotsA := lotMap(before), lotMap(after)
	for id := range union(lotsB, lotsA) {
		b, inB := lotsB[id]
		a, inA := lotsA[id]
		same := inB == inA && reflect.DeepEqual(header(b), header(a)) && slices.Equal(bidIDs(b.Bids), bidIDs(a.Bids))
		if !same && !touched[lotRef(id)] {
			return fmt.Errorf("%s changed lot %s without touching it", e.Type, id)
		}
	}
	bidsB, bidsA := bidMap(before), bidMap(after)
	for id := range union(bidsB, bidsA) {
		if !reflect.DeepEqual(bidsB[id], bidsA[id]) && !touched[bidRef(id)] {
			return fmt.Errorf("%s changed bid %s (%+v -> %+v) without touching it", e.Type, id, bidsB[id], bidsA[id])
		}
	}

	untouchedLots := func(s Auction) []string {
		var ids []string
		for _, l := range s.Lots {
			if !touched[lotRef(l.ID)] {
				ids = append(ids, l.ID)
			}
		}
		return ids
	}
	if !slices.Equal(untouchedLots(before), untouchedLots(after)) {
		return fmt.Errorf("%s reordered untouched lots", e.Type)
	}
	untouchedPending := func(s Auction) []string {
		var ids []string
		for _, b := range s.Pending {
			if !touched[bidRef(b.ID)] {
				ids = append(ids, b.ID)
			}
		}
		return ids
	}
	if !slices.Equal(untouchedPending(before), untouchedPending(after)) {
		return fmt.Errorf("%s reordered untouched pending bids", e.Type)
	}
	return nil
}

type bidPlace struct {
	where string
	bid   Bid
}

func metaOf(s Auction) Auction {
	return Auction{ID: s.ID, StreamerID: s.StreamerID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel,
		Status: s.Status, CreatedAt: s.CreatedAt, EndedAt: s.EndedAt, Winner: s.Winner}
}

func header(l Lot) Lot {
	l.Bids = nil
	return l
}

func lotMap(s Auction) map[string]Lot {
	out := map[string]Lot{}
	for _, l := range s.Lots {
		out[l.ID] = l
	}
	return out
}

func bidMap(s Auction) map[string]bidPlace {
	out := map[string]bidPlace{}
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			out[b.ID] = bidPlace{l.ID, b}
		}
	}
	for _, b := range s.Pending {
		out[b.ID] = bidPlace{pendingWhere, b}
	}
	return out
}

func union[V any](a, b map[string]V) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// --- random commands ----------------------------------------------------------------------

type generator struct {
	rng *rand.Rand
	h   *harness
	// withEnd lets the generator end the auction.
	withEnd bool
	paid    int
}

func (g *generator) pickLot() (Lot, bool) {
	lots := g.h.state.Lots
	if len(lots) == 0 {
		return Lot{}, false
	}
	return lots[g.rng.IntN(len(lots))], true
}

func (g *generator) pickPending() (Bid, bool) {
	p := g.h.state.Pending
	if len(p) == 0 {
		return Bid{}, false
	}
	return p[g.rng.IntN(len(p))], true
}

func (g *generator) lotIDs(n int) []string {
	ids := bidIDs(nil)
	for _, l := range g.h.state.Lots {
		ids = append(ids, l.ID)
	}
	g.rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	return ids[:min(n, len(ids))]
}

// maybeInject sometimes puts a paid (Twitch) bid into the queue, as the M3 inbox will, so
// the returns-to-queue rules are exercised with non-manual bids too.
func (g *generator) maybeInject() {
	if g.rng.IntN(12) != 0 || g.h.state.Status != StatusLive || g.h.state.BidCount >= g.h.ent.maxBids() {
		return
	}
	g.paid++
	b := Bid{ID: fmt.Sprintf("paid-%d", g.paid), ParticipantID: fmt.Sprint("p-viewer-", g.rng.IntN(4)),
		Amount: int64(g.rng.IntN(900) + 1), Source: SourceTwitch, CreatedAt: g.h.now}
	g.h.inject(BidQueued{Bid: b, Index: len(g.h.state.Pending)})
}

// maybePlacePaid sometimes puts a paid bid straight onto a lot, as a BidPlaced no command
// produced (main's M0 review H9 scenario). It reports the event.
func (g *generator) maybePlacePaid() (Event, bool) {
	s := g.h.state
	if g.rng.IntN(8) != 0 || s.Status != StatusLive || len(s.Lots) == 0 || s.BidCount >= g.h.ent.maxBids() {
		return Event{}, false
	}
	return g.h.placePaid(g.rng, s.Lots[g.rng.IntN(len(s.Lots))].ID), true
}

// command returns a random command; it is often invalid in the current state, which the
// properties must survive as well.
func (g *generator) command() (Actor, Command) {
	r := g.rng
	amount := func() int64 { return int64(r.IntN(1000) + 1) }
	switch r.IntN(30) {
	case 0, 1, 2:
		a := int64(0)
		if r.IntN(2) == 0 {
			a = amount()
		}
		return streamer, AddLot{Name: fmt.Sprint("lot ", r.IntN(1000)), Amount: a}
	case 3:
		if l, ok := g.pickLot(); ok {
			return streamer, RenameLot{LotID: l.ID, Name: fmt.Sprint("renamed ", r.IntN(1000))}
		}
	case 4:
		if l, ok := g.pickLot(); ok {
			return streamer, DeleteLot{LotID: l.ID}
		}
	case 5, 6:
		if l, ok := g.pickLot(); ok {
			return streamer, AddCost{LotID: l.ID, Amount: amount()}
		}
	case 7:
		if l, ok := g.pickLot(); ok {
			return streamer, SetLotAmount{LotID: l.ID, Amount: int64(r.IntN(1500))}
		}
	case 8:
		if l, ok := g.pickLot(); ok {
			return streamer, PinLot{LotID: l.ID, Pinned: r.IntN(2) == 0}
		}
	case 9:
		if l, ok := g.pickLot(); ok && len(l.Bids) > 0 {
			return streamer, RemoveBid{LotID: l.ID, BidID: l.Bids[r.IntN(len(l.Bids))].ID}
		}
	case 10, 11, 12:
		return streamer, AddPendingBid{Nickname: fmt.Sprint(" Viewer  ", r.IntN(5)), Message: fmt.Sprint("msg ", r.IntN(3)), Amount: amount()}
	case 13, 14:
		b, ok1 := g.pickPending()
		l, ok2 := g.pickLot()
		if ok1 && ok2 {
			return streamer, PlacePendingBid{BidID: b.ID, LotID: l.ID}
		}
	case 15:
		if b, ok := g.pickPending(); ok {
			return streamer, CreateLotFromBid{BidID: b.ID, Name: fmt.Sprint("from bid ", r.IntN(100))}
		}
	case 16:
		if b, ok := g.pickPending(); ok {
			return streamer, DeletePendingBid{BidID: b.ID}
		}
	case 17:
		if b, ok := g.pickPending(); ok {
			lots := g.lotIDs(2 + r.IntN(2))
			parts := make([]SplitPart, len(lots))
			left := b.Amount
			for i, id := range lots {
				parts[i] = SplitPart{LotID: id, Amount: left / int64(len(lots)-i)}
				left -= parts[i].Amount
			}
			return streamer, SplitBid{BidID: b.ID, Parts: parts}
		}
	case 18:
		if ids := g.lotIDs(1 + r.IntN(3)); len(ids) >= 2 {
			return streamer, MergeLots{TargetLotID: ids[0], SourceLotIDs: ids[1:]}
		}
	case 19, 20:
		if l, ok := g.pickLot(); ok {
			var bp *int
			if r.IntN(4) > 0 {
				bp = ptr(1 + r.IntN(5000))
			}
			return streamer, LockLot{LotID: l.ID, LockedBP: bp}
		}
	case 21:
		if r.IntN(3) == 0 {
			return streamer, ClearLots{}
		}
	case 22:
		if r.IntN(2) == 0 {
			lots := make([]SavedLot, 1+r.IntN(3))
			for i := range lots {
				lots[i] = SavedLot{Name: fmt.Sprint("saved ", i), Amount: int64(r.IntN(3) * 100), Pinned: r.IntN(2) == 0}
				if r.IntN(3) == 0 {
					lots[i].LockedBP = ptr(1000)
				}
			}
			mode := []ReplaceMode{ReplaceModeReplace, ReplaceModeAppend}[r.IntN(2)]
			reason := []ReplaceReason{ReplaceReasonLoad, ReplaceReasonImport}[r.IntN(2)]
			return streamer, ReplaceLots{Mode: mode, Reason: reason, SourceName: "Friday", Lots: lots}
		}
	case 23:
		return streamer, []Command{StartTimer{}, PauseTimer{}, ResetTimer{}}[r.IntN(3)]
	case 24:
		return streamer, AddTime{DeltaMs: int64(r.IntN(240_001) - 120_000)}
	case 25:
		return streamer, SetTime{RemainingMs: int64(r.IntN(300_000))}
	case 26:
		g.h.now = g.h.now.Add(time.Duration(r.IntN(120)) * time.Second)
		return system, ExpireTimerCommand()
	case 27:
		if r.IntN(2) == 0 {
			return streamer, RenameAuction{Name: fmt.Sprint("Auction ", r.IntN(10))}
		}
		if r.IntN(2) == 0 {
			return streamer, SetAuctionType{Type: "custom:board", TypeLabel: "Board games"}
		}
		return streamer, SetAuctionType{Type: BuiltinTypes[r.IntN(len(BuiltinTypes))]}
	case 28:
		if g.withEnd && r.IntN(10) == 0 {
			if lead := Leader(g.h.state); lead != "" {
				return streamer, EndAuction{WinnerLotID: &lead}
			}
			return streamer, EndAuction{}
		}
	}
	return streamer, AddPendingBid{Nickname: "", Message: "", Amount: amount()}
}

func newGenerator(t testing.TB, seed uint64) *generator {
	h := newHarness(t)
	h.rules = TimerRules{InitialMs: 60_000, ExtendOnNewLotMs: 20_000, ExtendOnLeaderChangeMs: 30_000, ExtendOnBidMs: 10_000, SkipAboveMs: 90_000}
	h.ent = Entitlements{MaxBids: 60, MaxLots: 12}
	return &generator{rng: rand.New(rand.NewPCG(seed, 0x5eed)), h: h}
}

// TestPropertyRandomCommands runs random command sequences. After every event, applyAll
// checks the invariants (Check), the caps and touches completeness; rejected commands must
// carry a domain error code and leave the state alone.
func TestPropertyRandomCommands(t *testing.T) {
	for seed := range uint64(150) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			g := newGenerator(t, seed)
			g.withEnd = true
			for range 120 {
				g.maybeInject()
				actor, cmd := g.command()
				before := g.h.state.Clone()
				_, err := g.h.try(actor, cmd)
				if _, ending := cmd.(EndAuction); ending && before.Status == StatusLive && len(before.Pending) > 0 {
					var de *Error
					if !errors.As(err, &de) || de.Code != CodeQueueNotEmpty || de.Count != len(before.Pending) {
						t.Fatalf("end with %d pending bids: err = %#v, want queue_not_empty", len(before.Pending), err)
					}
				}
				if err != nil {
					if CodeOf(err) == "" {
						t.Fatalf("%T: error without a domain code: %v", cmd, err)
					}
					if !reflect.DeepEqual(before, g.h.state) {
						t.Fatalf("%T: rejected command changed the state", cmd)
					}
				}
			}
			// Ending needs an empty queue: drain it, then end (refused ends are above).
			if g.h.state.Status == StatusLive {
				for len(g.h.state.Pending) > 0 {
					g.h.do(streamer, DeletePendingBid{BidID: g.h.state.Pending[0].ID})
				}
				end := EndAuction{}
				if lead := Leader(g.h.state); lead != "" {
					end.WinnerLotID = &lead
				}
				g.h.do(streamer, end)
			}
			replayEquals(t, g.h)
		})
	}
}

// replayEquals checks that replaying the JSON-encoded log from scratch reproduces the state.
func replayEquals(t *testing.T, h *harness) {
	t.Helper()
	var s Auction
	for _, e := range h.log {
		back := jsonRoundTrip(t, e)
		var err error
		if s, err = Apply(s, back); err != nil {
			t.Fatalf("replay %s (seq %d): %v", e.Type, e.Seq, err)
		}
	}
	if !reflect.DeepEqual(s, h.state) {
		t.Fatalf("replayed state differs from live state\n got %+v\nwant %+v", s, h.state)
	}
}

// TestPropertyUndoNewestCommand: for random sequences, undoing every event of the newest
// command restores the state before it exactly (Apply(Apply(s, e), Invert(e)) == s), for
// every invertible event type.
func TestPropertyUndoNewestCommand(t *testing.T) {
	var mu sync.Mutex
	undone := map[EventType]int{}
	t.Run("seeds", func(t *testing.T) { undoNewestSeeds(t, &mu, undone) })
	for typ := range eventPermission {
		if typ == EventLotRestored {
			continue // LotRestored is only produced by undo
		}
		if undone[typ] == 0 {
			t.Errorf("no %s was undone by the random runs; widen the generator", typ)
		}
	}
}

func undoNewestSeeds(t *testing.T, mu *sync.Mutex, undone map[EventType]int) {
	for seed := range uint64(200) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			g := newGenerator(t, seed)
			for step := range 60 {
				g.maybeInject()
				if paid, ok := g.maybePlacePaid(); ok {
					// Its placement cannot be undone, and refusing must leave the state alone.
					before := g.h.state.Clone()
					if _, err := g.h.undo(streamer, paid.Seq); CodeOf(err) != CodeNotInvertible {
						t.Fatalf("step %d: undo of a paid BidPlaced: err = %v, want not_invertible", step, err)
					}
					if !reflect.DeepEqual(before, g.h.state) {
						t.Fatalf("step %d: a refused undo changed the state", step)
					}
				}
				actor, cmd := g.command()
				before := g.h.state.Clone()
				events, err := g.h.try(actor, cmd)
				if err != nil || len(events) == 0 || g.rng.IntN(3) == 0 {
					continue
				}
				targets := make([]int64, 0, len(events))
				invertible := true
				for _, e := range events {
					if _, err := Invert(e); err != nil {
						invertible = false
					}
					targets = append(targets, e.Seq)
				}
				if !invertible {
					continue
				}
				undoAt := g.h.now
				if _, err := g.h.undo(streamer, targets...); err != nil {
					t.Fatalf("step %d: undo %T %v: %v", step, cmd, targets, err)
				}
				// A running timer whose deadline passed meanwhile comes back ended.
				if slices.ContainsFunc(events, func(e Event) bool { return e.Type == EventTimerChanged }) {
					before.Timer = restorable(before.Timer, undoAt)
				}
				mu.Lock()
				for _, e := range events {
					undone[e.Type]++
				}
				mu.Unlock()
				if !reflect.DeepEqual(normalize(before), normalize(g.h.state)) {
					t.Fatalf("step %d: undo of %T did not restore the state\n got %+v\nwant %+v",
						step, cmd, normalize(g.h.state), normalize(before))
				}
			}
		})
	}
}

func jsonRoundTrip(t testing.TB, e Event) Event {
	t.Helper()
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal %s: %v", e.Type, err)
	}
	var back Event
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal %s: %v\n%s", e.Type, err, data)
	}
	if !reflect.DeepEqual(e, back) {
		t.Fatalf("%s JSON round trip differs:\n got %+v\nwant %+v", e.Type, back, e)
	}
	return back
}

// TestPropertyTouchesComplete is the M1-04 property the engine's diff relies on: for random
// commands (and their undo), every lot or bid whose value or location changes is in the
// event's touches, and so are the auction fields and the timer. applyAll runs checkTouches
// after every event; this test drives it with the full generator, including the end.
func TestPropertyTouchesComplete(t *testing.T) {
	for seed := range uint64(100) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			g := newGenerator(t, seed+1000)
			g.withEnd = seed%4 == 0
			for range 100 {
				g.maybeInject()
				actor, cmd := g.command()
				events, err := g.h.try(actor, cmd)
				if err != nil || len(events) == 0 || g.rng.IntN(4) != 0 {
					continue
				}
				// Undo whatever can be undone, so inverse events are checked too.
				_, _ = g.h.undo(streamer, events[0].Seq)
			}
		})
	}
}

// touchlessPayload wraps a payload and reports no touches, to prove checkTouches notices.
type touchlessPayload struct{ Payload }

func (touchlessPayload) Touches() []EntityRef { return nil }

func TestCheckTouchesCatchesMissingTouches(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 10)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	h.do(streamer, StartTimer{})
	cases := map[string]Payload{
		"lot header":  LotRenamed{LotID: lot.ID, From: "A", To: "B"},
		"bid in lot":  BidRemoved{LotID: lot.ID, Bid: h.state.Lots[0].Bids[0], Index: 0},
		"pending bid": BidRemoved{Bid: h.state.Pending[0], Index: 0},
		"auction":     AuctionRenamed{From: "Test", To: "X"},
		"timer":       TimerChanged{Reason: TimerReasonPause, From: h.state.Timer, To: Timer{State: TimerPaused, RemainingMs: 1}},
	}
	for name, p := range cases {
		e := Event{Seq: h.state.Seq + 1, Type: p.EventType(), Payload: p}
		after, err := Apply(h.state, e)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := checkTouches(h.state, after, e); err != nil {
			t.Fatalf("%s: real touches rejected: %v", name, err)
		}
		e.Payload = touchlessPayload{p}
		if err := checkTouches(h.state, after, e); err == nil {
			t.Errorf("%s: missing touches not detected", name)
		}
	}
}

// TestSnapshotJSONRoundTrip: the state is stored as a snapshot (auction_snapshots.state);
// decoding it must give back exactly the same state, live or ended.
func TestSnapshotJSONRoundTrip(t *testing.T) {
	for seed := range uint64(40) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			g := newGenerator(t, seed+2000)
			g.withEnd = seed%2 == 0
			for step := range 120 {
				g.maybeInject()
				actor, cmd := g.command()
				_, _ = g.h.try(actor, cmd)
				if step%10 != 9 {
					continue
				}
				data, err := json.Marshal(g.h.state)
				if err != nil {
					t.Fatal(err)
				}
				var back Auction
				if err := json.Unmarshal(data, &back); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(back, g.h.state) {
					t.Fatalf("step %d: snapshot round trip differs\n got %+v\nwant %+v", step, back, g.h.state)
				}
				if err := Check(back); err != nil {
					t.Fatalf("decoded snapshot: %v", err)
				}
			}
		})
	}
}
