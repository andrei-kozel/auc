package auction

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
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

	if (!reflect.DeepEqual(before.Game, after.Game) || !reflect.DeepEqual(before.Seal, after.Seal) ||
		!slices.Equal(before.WheelOut, after.WheelOut)) && !touched[wheelRef] {
		return fmt.Errorf("%s changed the wheel game, seal or lots without touching the wheel", e.Type)
	}

	for id := range union(before.Checks, after.Checks) {
		// A check that leaves with its last bid needs no touch of its own.
		if !reflect.DeepEqual(before.Checks[id], after.Checks[id]) && !touched[checkRef(id)] && after.hasChecked(id) {
			return fmt.Errorf("%s changed the check of %s without touching it", e.Type, id)
		}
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
	// extra, when set, may return a command first (rollback_property_test.go).
	extra func() (Actor, Command, bool)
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
// the returns-to-queue rules are exercised with non-manual bids too. It reports the event.
func (g *generator) maybeInject() (Event, bool) {
	if g.rng.IntN(12) != 0 || g.h.state.Status != StatusLive || g.h.state.BidCount >= g.h.ent.maxBids() {
		return Event{}, false
	}
	g.paid++
	id := fmt.Sprintf("paid-%d", g.paid)
	b := Bid{ID: id, InboxID: id, ParticipantID: fmt.Sprint("p-viewer-", g.rng.IntN(4)),
		Amount: int64(g.rng.IntN(900) + 1), Source: SourceTwitch, CreatedAt: g.h.now, FromQueue: true}
	g.h.inject(BidQueued{Bid: b, Index: len(g.h.state.Pending)})
	return g.h.log[len(g.h.log)-1], true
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

// maybePrepareSpin sometimes pauses the timer and drains the queue, as a streamer does
// before spinning, so random runs reach states where wheel.spin succeeds.
func (g *generator) maybePrepareSpin() {
	if g.rng.IntN(15) != 0 || g.h.state.Status != StatusLive {
		return
	}
	if g.h.state.Timer.State == TimerRunning {
		_, _ = g.h.try(streamer, PauseTimer{})
	}
	for len(g.h.state.Pending) > 0 {
		g.h.do(streamer, DeletePendingBid{BidID: g.h.state.Pending[0].ID, PaidBids: g.decided()})
	}
}

// paidChoice is a random paidBids value: mostly a choice, sometimes none (a stale client,
// refused with paid_choice_required when paid bids are affected).
func (g *generator) paidChoice() PaidChoice {
	return []PaidChoice{"", PaidRefund, PaidAccept, PaidAccept}[g.rng.IntN(4)]
}

// decided is a random choice that is never empty.
func (g *generator) decided() PaidChoice {
	return []PaidChoice{PaidRefund, PaidAccept}[g.rng.IntN(2)]
}

// checkCommand returns a command about the AI check of a queued paid bid: a result for a
// running one, else a person's review.
func (g *generator) checkCommand() (Actor, Command, bool) {
	r := g.rng
	var paid []Bid
	for _, b := range g.h.state.Pending {
		if b.InboxID != "" {
			paid = append(paid, b)
		}
	}
	if len(paid) == 0 {
		return Actor{}, nil, false
	}
	b := paid[r.IntN(len(paid))]
	if c := g.h.state.Checks[b.InboxID]; c.State == CheckRunning {
		return aiActor, ApplyCheckCommand(b.InboxID, c.Run, g.checkResult(), nil), true
	}
	item := checkItems[r.IntN(len(checkItems))].ID
	switch r.IntN(4) {
	case 0:
		return streamer, OverrideCheck{BidID: b.ID, Score: 1 + r.IntN(10)}, true
	case 1:
		return streamer, ChooseCheckItem{BidID: b.ID, ItemID: item}, true
	case 2:
		return streamer, CreateLotFromBid{BidID: b.ID, Name: fmt.Sprint("chosen ", r.IntN(9)), ItemID: item}, true
	}
	return streamer, RecheckBid{BidID: b.ID}, true
}

var checkItems = []CheckItem{hades, stray, {ID: "Q3", Title: "Hades", Type: "movies", Year: 1999}}

func (g *generator) checkResult() BidCheck {
	r := g.rng
	if r.IntN(5) == 0 {
		return BidCheck{State: CheckUnavailable, Reason: ReasonProvider}
	}
	res := result([]CheckRoute{RouteAdd, RouteReview, RouteRejected, RouteLinks}[r.IntN(4)], 1+r.IntN(10), checkItems[r.IntN(3)])
	res.Candidates = checkItems[:r.IntN(4)]
	res.Verdicts = []CheckVerdict{{RuleID: "a", Text: "x", Hard: true, Result: "fail", Estimate: r.IntN(2) == 0}}
	return res
}

// command returns a random command; it is often invalid in the current state, which the
// properties must survive as well.
func (g *generator) command() (Actor, Command) {
	if g.rng.IntN(10) == 0 {
		if actor, cmd, ok := g.checkCommand(); ok {
			return actor, cmd
		}
	}
	if g.extra != nil {
		if a, c, ok := g.extra(); ok {
			return a, c
		}
	}
	r := g.rng
	amount := func() int64 { return int64(r.IntN(1000) + 1) }
	switch r.IntN(34) {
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
			return streamer, DeleteLot{LotID: l.ID, PaidBids: g.paidChoice()}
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
			return streamer, RemoveBid{LotID: l.ID, BidID: l.Bids[r.IntN(len(l.Bids))].ID, PaidBids: g.paidChoice()}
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
			return streamer, DeletePendingBid{BidID: b.ID, PaidBids: g.paidChoice()}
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
			return streamer, ClearLots{PaidBids: g.paidChoice()}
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
			return streamer, ReplaceLots{Mode: mode, Reason: reason, SourceName: "Friday", Lots: lots, PaidBids: g.paidChoice()}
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
	case 29, 30, 31:
		// Steer towards a state where a spin is allowed (timer paused, queue drained), but
		// also try it when it is not.
		s := g.h.state
		if s.Spin != nil && g.h.now.Before(s.Spin.EndsAt()) && r.IntN(2) == 0 {
			return streamer, WheelSpin{}
		}
		if s.Timer.State == TimerRunning && r.IntN(4) > 0 {
			return streamer, PauseTimer{}
		}
		if len(s.Pending) > 0 && r.IntN(5) > 0 {
			return streamer, DeletePendingBid{BidID: s.Pending[0].ID, PaidBids: g.decided()}
		}
		return streamer, WheelSpin{}
	case 32:
		sp := g.h.state.Spin
		switch {
		case sp == nil:
			return streamer, WheelConfirm{SpinSeq: 1 + r.Int64N(g.h.state.Seq)}
		case g.withEnd && r.IntN(2) == 0:
			return streamer, WheelConfirm{SpinSeq: sp.Seq}
		default:
			return streamer, WheelConfirm{SpinSeq: sp.Seq + 1 + r.Int64N(3)} // never the latest
		}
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
	h.wheel = WheelRules{MinMs: 1_000, MaxMs: 1_000 + int64(seed%7)*1_000, Dividing: 1 + int(seed%MaxDividing)}
	h.random = seededRandom(seed)
	h.intake.AI.On = true
	return &generator{rng: rand.New(rand.NewPCG(seed, 0x5eed)), h: h}
}

// TestPropertyRandomCommands runs random command sequences. After every event, applyAll
// checks the invariants (Check), the caps and touches completeness; rejected commands must
// carry a domain error code and leave the state alone.
func TestPropertyRandomCommands(t *testing.T) {
	var mu sync.Mutex
	spins := map[Code]int{}    // outcome of wheel.spin: "" = spun
	confirms := map[Code]int{} // outcome of wheel.confirm: "" = ended
	t.Run("seeds", func(t *testing.T) { randomCommandSeeds(t, &mu, spins, confirms) })
	for _, c := range []Code{"", CodeTimerRunning, CodeQueueNotEmpty, CodeSpinInProgress, CodeWheelEmpty} {
		if spins[c] == 0 {
			t.Errorf("wheel.spin never ended with %q in the random runs; widen the generator", c)
		}
	}
	for _, c := range []Code{"", CodeQueueNotEmpty, CodeSpinStale} {
		if confirms[c] == 0 {
			t.Errorf("wheel.confirm never ended with %q in the random runs; widen the generator", c)
		}
	}
	t.Logf("wheel.spin outcomes: %v; wheel.confirm outcomes: %v", spins, confirms)
}

func randomCommandSeeds(t *testing.T, mu *sync.Mutex, spins, confirms map[Code]int) {
	for seed := range uint64(150) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			g := newGenerator(t, seed)
			g.withEnd = true
			for range 120 {
				g.maybeInject()
				g.maybePrepareSpin()
				actor, cmd := g.command()
				before, now := g.h.state.Clone(), g.h.now
				events, err := g.h.try(actor, cmd)
				if _, spinning := cmd.(WheelSpin); spinning && before.Status == StatusLive {
					checkSpinOutcome(t, before, g.h.state, now, events, err)
					mu.Lock()
					spins[CodeOf(err)]++
					mu.Unlock()
				}
				if c, confirming := cmd.(WheelConfirm); confirming && before.Status == StatusLive {
					checkConfirmOutcome(t, before, g.h.state, c, err)
					mu.Lock()
					confirms[CodeOf(err)]++
					mu.Unlock()
				}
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
			// Ending needs an empty queue: drain it, then end (refused ends are above). Every
			// other seed ends by the wheel: spin unless the latest spin is current, confirm.
			if g.h.state.Status == StatusLive {
				for len(g.h.state.Pending) > 0 {
					g.h.do(streamer, DeletePendingBid{BidID: g.h.state.Pending[0].ID, PaidBids: PaidAccept})
				}
				if seed%2 == 0 && len(AuctionSlots(g.h.state)) > 0 {
					if g.h.state.Timer.State == TimerRunning {
						g.h.do(streamer, PauseTimer{})
					}
					if !SpinCurrent(g.h.state) {
						if sp := g.h.state.Spin; sp != nil && g.h.now.Before(sp.EndsAt()) {
							g.h.now = sp.EndsAt()
						}
						g.h.do(streamer, WheelSpin{})
					}
					before, c := g.h.state.Clone(), WheelConfirm{SpinSeq: g.h.state.Spin.Seq}
					_, err := g.h.try(streamer, c)
					checkConfirmOutcome(t, before, g.h.state, c, err)
					mu.Lock()
					confirms[CodeOf(err)]++
					mu.Unlock()
				}
			}
			if g.h.state.Status == StatusLive {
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

// checkSpinOutcome asserts what wheel.spin must do in state before at now: the refusal the
// rules give, in their order, or exactly one WheelSpun that changes nothing but the spin (W2).
func checkSpinOutcome(t *testing.T, before, after Auction, now time.Time, events []Event, err error) {
	t.Helper()
	var want Code
	switch {
	case before.Timer.State == TimerRunning && before.Timer.EndsAt.After(now):
		want = CodeTimerRunning
	case len(before.Pending) > 0:
		want = CodeQueueNotEmpty
		var de *Error
		if !errors.As(err, &de) || de.Count != len(before.Pending) {
			t.Fatalf("spin with %d pending bids: err = %#v, want queue_not_empty with the count", len(before.Pending), err)
		}
	case before.Spin != nil && now.Before(before.Spin.EndsAt()):
		want = CodeSpinInProgress
	case len(AuctionSlots(before)) == 0:
		want = CodeWheelEmpty
	}
	if CodeOf(err) != want {
		t.Fatalf("wheel.spin: err = %v, want %q", err, want)
	}
	if want != "" {
		return
	}
	if len(events) != 1 || events[0].Type != EventWheelSpun {
		t.Fatalf("wheel.spin produced %+v, want one WheelSpun", events)
	}
	sp := after.Spin
	if sp == nil || sp.Seq != events[0].Seq || !slices.Equal(sp.Slots, AuctionSlots(before)) {
		t.Fatalf("spin %+v does not match the slots %+v", sp, AuctionSlots(before))
	}
	w2 := func(s Auction) Auction { s = s.Clone(); s.Spin, s.Seq = nil, 0; return s }
	if !reflect.DeepEqual(w2(before), w2(after)) {
		t.Fatalf("wheel.spin changed more than the spin (W2)")
	}
}

// checkConfirmOutcome asserts what wheel.confirm must do in state before: the refusal the
// rules give, in their order, or the end with the spin's winner.
func checkConfirmOutcome(t *testing.T, before, after Auction, c WheelConfirm, err error) {
	t.Helper()
	var want Code
	switch {
	case c.SpinSeq <= 0:
		want = CodeInvalid
	case len(before.Pending) > 0:
		want = CodeQueueNotEmpty
	case before.Spin == nil || before.Spin.Seq != c.SpinSeq || !SpinCurrent(before):
		want = CodeSpinStale
	}
	if CodeOf(err) != want {
		t.Fatalf("wheel.confirm %d: err = %v, want %q", c.SpinSeq, err, want)
	}
	if want != "" {
		return
	}
	sp := before.Spin
	w := after.Winner
	if after.Status != StatusEnded || w == nil || w.Method != EndWheel || w.LotID != sp.Slots[sp.WinnerIndex].Key ||
		w.SpinSeq != sp.Seq || w.PoolTotal != sp.Total || w.Effective != sp.Slots[sp.WinnerIndex].Weight {
		t.Fatalf("confirm of spin %+v ended with %+v", sp, w)
	}
}

// replayEquals checks that replaying the JSON-encoded log from scratch reproduces the state.
func replayEquals(t testing.TB, h *harness) {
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
			g.extra = g.rollbackNow(20) // RolledBack is undoable too (m4-design §4.4)
			for step := range 60 {
				if queued, ok := g.maybeInject(); ok {
					// Its arrival in the queue cannot be undone either (M1 review H1).
					before := g.h.state.Clone()
					if _, err := g.h.undo(streamer, queued.Seq); CodeOf(err) != CodeNotInvertible {
						t.Fatalf("step %d: undo of a paid BidQueued: err = %v, want not_invertible", step, err)
					}
					if !reflect.DeepEqual(before, g.h.state) {
						t.Fatalf("step %d: a refused undo changed the state", step)
					}
				}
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
				endChecks(before.Checks, g.h.state.Checks)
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

// TestPropertyUndoNeverLosesPaidBids injects paid bids into the queue and onto lots (as the
// M3 inbox and integrations will) among random commands, then undoes random old events with
// their dependents, by the streamer and by a moderator with Undo others. A paid bid may move
// between lots and the queue or be split, but no undo ever takes paid points out of the
// auction (ADR-0004 "bids
// are never lost"; M1 review H1). Undoing a group that holds a paid arrival is refused.
func TestPropertyUndoNeverLosesPaidBids(t *testing.T) {
	var undos, refused atomicCounter
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(150) {
			t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
				t.Parallel()
				g := newGenerator(t, seed+9_000)
				h := g.h
				for step := range 80 {
					g.maybeInject()
					g.maybePlacePaid()
					actor, cmd := g.command()
					_, _ = h.try(actor, cmd)
					if h.state.Status != StatusLive || g.rng.IntN(3) != 0 {
						continue
					}
					target := h.log[g.rng.IntN(len(h.log))]
					if target.Causation != 0 {
						continue
					}
					group := append([]int64{target.Seq}, dependents(h.log, []int64{target.Seq})...)
					undoer := streamer
					if g.rng.IntN(2) == 0 {
						undoer = Actor{Kind: ActorModerator, ID: "mod-b", Permissions: PermChangeAmounts | PermUndoOthers}
					}
					paidBefore := paidPoints(h.state)
					before := h.state.Clone()
					_, err := h.undo(undoer, group...)
					holdsPaid := slices.ContainsFunc(group, func(seq int64) bool { return isPaidArrival(h.log[seq-1]) })
					if holdsPaid && CodeOf(err) != CodeNotInvertible {
						t.Fatalf("step %d: undo %v holding a paid arrival by %s: err = %v, want not_invertible", step, group, undoer.ID, err)
					}
					if err != nil {
						refused.add(1)
						if !reflect.DeepEqual(before, h.state) {
							t.Fatalf("step %d: a refused undo changed the state", step)
						}
						continue
					}
					undos.add(1)
					// An undo may bring a deleted paid bid back, never take one away.
					after := paidPoints(h.state)
					for k, v := range paidBefore {
						if after[k] < v {
							t.Fatalf("step %d: undo %v lost paid points of %s: %d -> %d", step, group, k, v, after[k])
						}
					}
				}
			})
		}
	})
	if undos.load() == 0 || refused.load() == 0 {
		t.Fatalf("random undos: %d applied, %d refused; widen the generator", undos.load(), refused.load())
	}
}

// paidPoints sums the paid bids in the auction (lots and queue) per payment: the parts of a
// split paid bid count towards the original (TextKey), so undoing a split, which puts the
// original back, keeps the sum.
func paidPoints(s Auction) map[string]int64 {
	out := map[string]int64{}
	add := func(b Bid) {
		if b.Source != SourceManual {
			out[b.TextKey()] += b.Amount
		}
	}
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			add(b)
		}
	}
	for _, b := range s.Pending {
		add(b)
	}
	return out
}

type atomicCounter struct{ n atomic.Int64 }

func (c *atomicCounter) add(d int64) { c.n.Add(d) }
func (c *atomicCounter) load() int64 { return c.n.Load() }

// endChecks allows in want what an undo does to a check that was running when its bid left: it
// comes back as ended, or starts again.
func endChecks(want, got map[string]BidCheck) {
	for key, c := range want {
		if g, ok := got[key]; ok && c.State == CheckRunning && (g.State == CheckRunning || reflect.DeepEqual(g, c.left())) {
			want[key] = g
		}
	}
}
