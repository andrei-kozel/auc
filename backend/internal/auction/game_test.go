package auction

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var formats = []Format{FormatDropout, FormatDropoutClassic, FormatBattle}

func testSlots(weights ...int64) []WheelSlot {
	out := make([]WheelSlot, len(weights))
	for i, w := range weights {
		out[i] = WheelSlot{Key: fmt.Sprint("k", i+1), Weight: w}
	}
	return out
}

func testIDs() func() string {
	n := 0
	return func() string { n++; return fmt.Sprint("id-", n) }
}

func mustStart(t testing.TB, slots []WheelSlot, o GameOptions, seal *Seal, random func(int64) (int64, error)) Game {
	t.Helper()
	g, err := StartGame(slots, o, seal, random, testIDs())
	if err != nil {
		t.Fatal(err)
	}
	if err := checkGame(g, nil); err != nil {
		t.Fatal(err)
	}
	return g
}

// playOn plays g to its end and checks every step.
func playOn(t testing.TB, g Game, random func(int64) (int64, error)) (Game, []Spin) {
	t.Helper()
	var spins []Spin
	var prev *Spin
	now, ids := t0, testIDs()
	for !g.Over() {
		sp, err := g.DrawRound(prev, WheelRules{Dividing: 3}, now, random, ids)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkSpin(sp); err != nil {
			t.Fatal(err)
		}
		if g, err = g.Play(sp); err != nil {
			t.Fatal(err)
		}
		if err := checkGame(g, &sp); err != nil {
			t.Fatal(err)
		}
		spins = append(spins, sp)
		prev, now = &spins[len(spins)-1], sp.EndsAt()
	}
	return g, spins
}

// TestGameOddsExact walks every result of every round, weighted by the slices drawn, and
// wants each lot to win with exactly its share of the total.
func TestGameOddsExact(t *testing.T) {
	for _, format := range formats {
		for _, group := range []int{2, 3, 4} {
			if format != FormatBattle && group > 2 {
				continue
			}
			for _, w := range [][]int64{{1, 1}, {1, 9}, {3, 1, 2}, {5, 1, 1, 13}, {2, 7, 1, 8, 2}, {1, 100, 10, 3, 3, 40}} {
				slots := testSlots(w...)
				g := Game{ID: "g", Format: format, Group: group, Show: 50, Slots: slots, Left: slices.Clone(slots)}
				for _, s := range slots {
					g.Total += s.Weight
				}
				g.Rounds = g.roundsLeft()
				got := map[string]*big.Rat{}
				if format == FormatDropout { // the winner is drawn by weight, then hidden
					for _, s := range slots {
						h := g.clone()
						h.Winner = s.Key
						walkGame(t, h, big.NewRat(s.Weight, g.Total), got)
					}
				} else {
					walkGame(t, g, big.NewRat(1, 1), got)
				}
				for _, s := range slots {
					if want := big.NewRat(s.Weight, g.Total); got[s.Key] == nil || got[s.Key].Cmp(want) != 0 {
						t.Errorf("%s/%d %v: %s wins with %v, want %v", format, group, w, s.Key, got[s.Key], want)
					}
				}
			}
		}
	}
}

func walkGame(t *testing.T, g Game, p *big.Rat, got map[string]*big.Rat) {
	t.Helper()
	if g.Over() {
		k := g.Left[0].Key
		if got[k] == nil {
			got[k] = new(big.Rat)
		}
		got[k].Add(got[k], p)
		return
	}
	slots := g.nextSlots()
	var total int64
	for _, s := range slots {
		if g.Winner == "" || s.Key != g.Winner {
			total += s.Weight
		}
	}
	for i, s := range slots {
		if g.Winner != "" && s.Key == g.Winner {
			continue
		}
		next, err := g.Play(Spin{Game: g.ID, Round: g.Round + 1, Slots: slots, WinnerIndex: i})
		if err != nil {
			t.Fatal(err)
		}
		walkGame(t, next, new(big.Rat).Mul(p, big.NewRat(s.Weight, total)), got)
	}
}

// TestGameDrawsEveryTicket: a ticket hits the slot it falls into, and a dropout's draw skips
// exactly the winner's slice.
func TestGameDrawsEveryTicket(t *testing.T) {
	slots := testSlots(3, 2, 4)
	for _, winner := range []string{"", "k1", "k2", "k3"} {
		g := Game{Winner: winner}
		counts := map[string]int64{}
		n := int64(9)
		if winner != "" {
			n -= slots[slices.IndexFunc(slots, func(s WheelSlot) bool { return s.Key == winner })].Weight
		}
		for v := range n {
			ticket, err := g.draw(slots, func(m int64) (int64, error) {
				if m != n {
					t.Fatalf("winner %q: drew below %d, want %d", winner, m, n)
				}
				return v, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			counts[slots[slotOf(slots, ticket)].Key]++
		}
		for _, s := range slots {
			want := s.Weight
			if s.Key == winner {
				want = 0
			}
			if counts[s.Key] != want {
				t.Errorf("winner %q: %s hit %d times, want %d", winner, s.Key, counts[s.Key], want)
			}
		}
	}
}

// TestGameOddsPlayed plays whole games with an opening, from the default source and from
// seals, and compares the winners with the shares (chi-square, fixed seeds).
func TestGameOddsPlayed(t *testing.T) {
	weights := []int64{100, 50, 25, 25, 10, 5, 300}
	slots := testSlots(weights...)
	for _, format := range formats {
		for _, sealed := range []bool{false, true} {
			t.Run(fmt.Sprint(format, sealed), func(t *testing.T) {
				t.Parallel()
				random := seededRandom(uint64(len(format)))
				counts := make([]int64, len(slots))
				for range 20_000 {
					var seal *Seal
					src := random
					if sealed {
						s, err := NewSeal(1, random, testIDs())
						if err != nil {
							t.Fatal(err)
						}
						seal, src = &s, noRandom(t, random)
					}
					g := mustStart(t, slots, GameOptions{Format: format, Group: 3, Show: 4}, seal, src)
					g, _ = playOn(t, g, src)
					counts[slices.IndexFunc(slots, func(s WheelSlot) bool { return s.Key == g.Left[0].Key })]++
				}
				if x := chiSquare(counts, weights); x > chi2Crit6 {
					t.Errorf("chi-square %.1f > %.1f: %v", x, chi2Crit6, counts)
				}
			})
		}
	}
}

// noRandom allows only the small draws of a spin's look (its duration), never a ticket.
func noRandom(t testing.TB, random func(int64) (int64, error)) func(int64) (int64, error) {
	return func(n int64) (int64, error) {
		if n > 60_000 {
			t.Fatalf("a sealed game drew below %d from the default source", n)
		}
		return random(n)
	}
}

func TestGameShape(t *testing.T) {
	random := seededRandom(4)
	weights := make([]int64, 300)
	for i := range weights {
		weights[i] = int64(i%17)*1_000_000 + 1
	}
	for _, format := range formats {
		for _, show := range []int{2, 10, 50} {
			for _, group := range []int{2, 3, 4} {
				g := mustStart(t, testSlots(weights...), GameOptions{Format: format, Group: group, Show: show}, nil, random)
				if len(g.Left) > max(show, group) || len(g.Left) < 2 || g.Rounds < 1 || g.Opened != 300-len(g.Left) {
					t.Fatalf("%s/%d/%d: %d left after the opening, %d opened", format, group, show, len(g.Left), g.Opened)
				}
				rounds := g.Rounds
				g, spins := playOn(t, g, random)
				if len(spins) != rounds || len(g.Out) != 299 {
					t.Fatalf("%s/%d/%d: %d spins of %d, %d out", format, group, show, len(spins), rounds, len(g.Out))
				}
			}
		}
	}
	// The largest wheel and the largest amounts.
	huge := make([]int64, 2_000)
	for i := range huge {
		huge[i] = MaxWheelTotal / 2_000
	}
	for _, format := range []Format{FormatDropout, FormatBattle} {
		playOn(t, mustStart(t, testSlots(huge...), GameOptions{Format: format}, nil, random), random)
	}
	if _, err := StartGame(testSlots(huge...), GameOptions{Format: FormatDropoutClassic}, nil, random, testIDs()); CodeOf(err) != CodeInvalid {
		t.Errorf("classic dropout with a huge total: %v", err)
	}
	for name, o := range map[string]GameOptions{
		"format": {Format: "x"}, "group": {Format: FormatBattle, Group: 5}, "show": {Format: FormatBattle, Show: 51}, "show low": {Format: FormatBattle, Show: 1},
	} {
		if _, err := StartGame(testSlots(1, 2), o, nil, random, testIDs()); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := StartGame(testSlots(1), GameOptions{Format: FormatBattle}, nil, random, testIDs()); CodeOf(err) != CodeWheelEmpty {
		t.Errorf("one lot: %v", err)
	}
}

// --- in an auction ------------------------------------------------------------------------

func gameHarness(t *testing.T, amounts ...int64) *harness {
	h := newHarness(t)
	for i, a := range amounts {
		h.addLot(fmt.Sprint("L", i+1), a)
	}
	return h
}

// nextRound waits for the last spin and plays the next round.
func nextRound(h *harness) {
	if h.state.Spin != nil && h.now.Before(h.state.Spin.EndsAt()) {
		h.now = h.state.Spin.EndsAt()
	}
	h.do(streamer, WheelSpin{})
}

func TestWheelGameEndsTheAuction(t *testing.T) {
	for _, format := range formats {
		h := gameHarness(t, 100, 200, 300, 400, 0)
		h.do(streamer, WheelStart{Format: string(format), Group: 2})
		if _, err := h.try(streamer, WheelStart{Format: "battle"}); CodeOf(err) != CodeGameRunning {
			t.Fatalf("second start: %v", err)
		}
		nextRound(h)
		if _, err := h.try(streamer, WheelConfirm{SpinSeq: h.state.Spin.Seq}); CodeOf(err) != CodeGameRunning {
			t.Fatalf("confirm mid-game: %v", err)
		}
		for !h.state.Game.Over() {
			nextRound(h)
		}
		if h.state.Game.Round != 3 {
			t.Fatalf("%s: %d rounds", format, h.state.Game.Round)
		}
		key := h.state.Game.Left[0].Key
		lot, _ := h.state.Lot(key)
		h.do(streamer, WheelConfirm{SpinSeq: h.state.Spin.Seq})
		w := h.state.Winner
		method := EndDropout
		if format == FormatBattle {
			method = EndBattle
		}
		if w.Method != method || w.LotID != key || w.Effective != lot.Total || w.PoolTotal != 1000 || w.AtOrBelow < lot.Total {
			t.Fatalf("%s: winner %+v", format, w)
		}
		replayEquals(t, h)
	}
}

// Every small battle leaves at least one spin to watch, whatever the group and the opening.
func TestGameAlwaysHasASpin(t *testing.T) {
	random := seededRandom(8)
	for n := 2; n <= 60; n++ {
		for group := MinGameGroup; group <= MaxGameGroup; group++ {
			for show := MinGameShow; show <= 5; show++ {
				if g := mustStart(t, testSlots(slices.Repeat([]int64{3}, n)...), GameOptions{Format: FormatBattle, Group: group, Show: show}, nil, random); g.Over() || g.Rounds < 1 {
					t.Fatalf("%d lots, group %d, show %d: over at the start", n, group, show)
				}
			}
		}
	}
}

func TestWheelGameAndOtherTabs(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	h.do(streamer, WheelSpin{})
	h.now = h.state.Spin.EndsAt()
	old := h.state.Spin.Seq
	h.do(streamer, WheelStart{Format: "dropout"})
	if _, err := h.try(streamer, WheelConfirm{SpinSeq: old}); CodeOf(err) != CodeGameRunning || SpinCurrent(h.state) {
		t.Fatalf("the spin before the game was confirmed: %v", err)
	}
	if _, err := h.try(streamer, StartTimer{}); CodeOf(err) != CodeGameRunning {
		t.Fatalf("the timer started during a game: %v", err)
	}
	id := h.state.Game.ID
	for !h.state.Game.Over() {
		h.do(streamer, WheelSpin{Game: id})
		h.now = h.state.Spin.EndsAt()
	}
	// A late "next round" does not replace the result.
	if _, err := h.try(streamer, WheelSpin{Game: id}); CodeOf(err) != CodeSpinStale || h.state.Game == nil {
		t.Fatalf("late round: %v", err)
	}
	h.do(streamer, WheelCancel{})
	// Undoing a pause would start the timer inside a game.
	h.do(streamer, StartTimer{})
	pause := h.do(streamer, PauseTimer{})
	h.do(streamer, WheelStart{Format: "battle"})
	if _, err := h.try(streamer, Undo{Seqs: []int64{pause[0].Seq}}); CodeOf(err) != CodeGameRunning {
		t.Fatalf("undo of a pause during a game: %v", err)
	}
	h.do(streamer, WheelCancel{})
	if _, err := h.try(streamer, WheelSpin{Game: id}); CodeOf(err) != CodeSpinStale {
		t.Fatalf("round of a game given up: %v", err)
	}
	h.do(streamer, StartTimer{})
}

func TestWheelGameAndBids(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	h.intake = IntakeRules{AutoAdd: AutoAddAlways, NameFrom: NameFromMessage}
	h.do(streamer, WheelStart{Format: "dropout"})
	h.do(twitch, ReceiveBidCommand(incoming("in-1", 50, "L1")))
	if len(h.state.Pending) != 1 || !GameCurrent(h.state) {
		t.Fatalf("a bid during a game did not wait: %+v", h.state.Pending)
	}
	nextRound(h) // with a bid waiting
	nextRound(h)
	if !h.state.Game.Over() {
		t.Fatal("not over")
	}
	if _, err := h.try(streamer, WheelConfirm{SpinSeq: h.state.Spin.Seq}); CodeOf(err) != CodeQueueNotEmpty {
		t.Fatalf("confirm with a bid waiting: %v", err)
	}
	// Placed after the end, the bid does not change the result.
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: h.lotByName("L1").ID})
	h.do(twitch, ReceiveBidCommand(incoming("in-2", 50, "L2")))
	if len(h.state.Pending) != 0 {
		t.Fatal("a bid after the game did not go to its lot")
	}
	won := h.state.Game.Left[0].Key
	h.do(streamer, WheelConfirm{SpinSeq: h.state.Spin.Seq})
	if h.state.Winner.LotID != won || h.state.Winner.PoolTotal != 600 {
		t.Fatalf("winner %+v, want %s", h.state.Winner, won)
	}
	replayEquals(t, h)
}

func TestWheelGameStopsWhenLotsChange(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	h.do(streamer, WheelStart{Format: "battle"})
	nextRound(h)
	h.now = h.state.Spin.EndsAt()
	ev := h.do(streamer, AddCost{LotID: h.lotByName("L1").ID, Amount: 5})
	if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeSpinStale {
		t.Fatalf("spin after a change: %v", err)
	}
	if _, err := h.undo(streamer, ev[0].Seq); err != nil {
		t.Fatal(err)
	}
	h.do(streamer, WheelSpin{}) // undone: the game goes on
	h.now = h.state.Spin.EndsAt()

	h.do(streamer, WheelStart{Format: "battle"})
	h.do(streamer, AddCost{LotID: h.lotByName("L1").ID, Amount: 5})
	first := h.state.Game.ID
	got := h.do(streamer, WheelStart{Format: "dropoutClassic"}) // starts again
	if got[0].Type != EventWheelGameCancelled || h.state.Game.ID == first || h.state.Game.Total != 605 {
		t.Fatalf("restart: %v, %+v", got[0].Type, h.state.Game)
	}
	h.do(streamer, WheelCancel{})
	if h.state.Game != nil {
		t.Fatal("the game is still there")
	}
	if _, err := h.try(streamer, WheelCancel{}); CodeOf(err) != CodeNotFound {
		t.Fatalf("cancel without a game: %v", err)
	}
	h.do(streamer, WheelSpin{}) // a normal spin
	if h.state.Spin.Game != "" || !SpinCurrent(h.state) {
		t.Fatalf("spin %+v", h.state.Spin)
	}
	replayEquals(t, h)
}

func TestWheelExclude(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	l1 := h.lotByName("L1").ID
	h.do(streamer, WheelSpin{})
	h.now = h.state.Spin.EndsAt()
	h.do(streamer, WheelExclude{LotID: l1, Out: true})
	if SpinCurrent(h.state) {
		t.Fatal("the spin with L1 is still current")
	}
	if s := AuctionSlots(h.state); len(s) != 2 || s[0].Key == l1 {
		t.Fatalf("slots %+v", s)
	}
	if ev := h.do(streamer, WheelExclude{LotID: l1, Out: true}); len(ev) != 0 {
		t.Fatalf("taken off twice: %v", ev)
	}
	h.do(streamer, WheelStart{Format: "dropout"})
	if _, err := h.try(streamer, WheelExclude{LotID: l1}); CodeOf(err) != CodeGameRunning {
		t.Fatalf("back on during a game: %v", err)
	}
	h.do(streamer, WheelCancel{})
	h.do(streamer, WheelExclude{LotID: l1})
	if len(AuctionSlots(h.state)) != 3 || !SpinCurrent(h.state) {
		t.Fatal("L1 is not back")
	}
	if _, err := h.try(streamer, WheelExclude{LotID: "nope", Out: true}); CodeOf(err) != CodeNotFound {
		t.Fatalf("unknown lot: %v", err)
	}
	if l, _ := h.state.Lot(l1); l.Total != 100 {
		t.Fatalf("L1 has %d points", l.Total)
	}
	replayEquals(t, h)
}

func TestSealedSpinsAndGames(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	h.wheel.Verifiable = true
	for _, cmd := range []Command{WheelSpin{}, WheelStart{Format: "dropout"}} {
		if _, err := h.try(streamer, cmd); CodeOf(err) != CodeSealRequired {
			t.Fatalf("%T without a seal: %v", cmd, err)
		}
	}
	h.do(streamer, WheelSeal{})
	first := *h.state.Seal
	if ev := h.do(streamer, WheelSeal{}); len(ev) != 0 || len(first.Seed) != 64 || first.N != 1 {
		t.Fatalf("second seal: %v, first %+v", ev, first)
	}
	slots := AuctionSlots(h.state)
	h.do(streamer, WheelSpin{})
	sp := h.state.Spin
	want, _ := first.Random("spin", slots)(600)
	if sp.Ticket != want || sp.Seal == nil || *sp.Seal != first || h.state.Seal.N != 2 || h.state.Seal.Seed == first.Seed {
		t.Fatalf("sealed spin %+v, want ticket %d; next %+v", sp, want, h.state.Seal)
	}
	h.now = sp.EndsAt()
	second := *h.state.Seal
	h.do(streamer, WheelStart{Format: "dropout"})
	for !h.state.Game.Over() {
		if h.state.Spin.Seal != nil && h.state.Spin.Game != "" {
			t.Fatal("the seed is out before the last round")
		}
		nextRound(h)
	}
	if h.state.Spin.Seal == nil || *h.state.Spin.Seal != second || h.state.Seal.N != 3 {
		t.Fatalf("the last round has seal %+v, want %+v", h.state.Spin.Seal, second)
	}
	replayEquals(t, h)
}

func TestTicketUpdates(t *testing.T) {
	h := gameHarness(t, 100, 200, 300)
	h.wheel.Verifiable = true
	got := func(cmd Command) []TicketUpdate {
		t.Helper()
		if h.state.Spin != nil && h.now.Before(h.state.Spin.EndsAt()) {
			h.now = h.state.Spin.EndsAt()
		}
		d, err := DecideCommand(h.state, cmd, h.ctx(streamer))
		if err != nil {
			t.Fatalf("%T: %v", cmd, err)
		}
		h.applyAll(d.Events)
		return d.Tickets
	}
	if u := got(WheelSeal{}); len(u) != 1 || !u[0].New || !u[0].OpenAt.IsZero() {
		t.Fatalf("seal: %+v", u)
	}
	u := got(WheelSpin{})
	if len(u) != 2 || u[0].Draw == nil || u[0].Draw.Winner == "" || u[0].Draw.Slots[2] != (TicketSlot{Key: h.lotByName("L3").ID, Number: 3, Weight: 300}) ||
		!u[0].OpenAt.Equal(h.state.Spin.EndsAt()) || !u[1].New || u[1].Seal.N != 2 {
		t.Fatalf("spin: %+v", u)
	}
	u = got(WheelStart{Format: "battle"})
	if len(u) != 2 || u[0].Draw.Format != "battle" || u[0].Draw.Winner != "" || u[0].Draw.Group != 2 || !u[0].OpenAt.IsZero() {
		t.Fatalf("start: %+v", u)
	}
	if u = got(WheelSpin{}); len(u) != 0 {
		t.Fatalf("round 1: %+v", u)
	}
	if u = got(WheelSpin{}); len(u) != 1 || len(u[0].Draw.Out) != 2 || u[0].Draw.Winner != h.state.Game.Left[0].Key || u[0].OpenAt.IsZero() {
		t.Fatalf("last round: %+v", u)
	}
	got(WheelStart{Format: "dropout"})
	if u = got(WheelCancel{}); len(u) != 1 || !u[0].Cancelled || u[0].OpenAt.IsZero() {
		t.Fatalf("cancel: %+v", u)
	}
	got(WheelStart{Format: "dropout"})
	if u = got(EndAuction{}); len(u) != 1 || !u[0].Cancelled || u[0].Seal.N != h.state.Game.Seal.N {
		t.Fatalf("end during a game: %+v", u)
	}
}

// TestGameProperties runs random commands with games, seals and lots off the wheel: every
// state holds the invariants (the harness checks them) and replays exactly.
func TestGameProperties(t *testing.T) {
	over := 0
	for seed := range uint64(60) {
		g := newGenerator(t, seed+900)
		g.h.wheel.RoundMs = MinRoundMs
		g.h.wheel.Verifiable = seed%2 == 0
		g.h.intake = IntakeRules{AutoAdd: AutoAddAlways, NameFrom: NameFromMessage}
		n := 0
		g.extra = func() (Actor, Command, bool) {
			r := g.rng
			switch r.IntN(12) {
			case 0:
				return streamer, WheelSeal{}, true
			case 1:
				if l, ok := g.pickLot(); ok {
					return streamer, WheelExclude{LotID: l.ID, Out: r.IntN(3) == 0}, true
				}
			case 2:
				return streamer, WheelStart{Format: string(formats[r.IntN(3)]), Group: 2 + r.IntN(3), Show: 2 + r.IntN(6)}, true
			case 3:
				if r.IntN(8) == 0 {
					return streamer, WheelCancel{}, true
				}
			case 4, 5, 6, 7:
				if s := g.h.state; s.Game != nil && s.Spin != nil && s.Timer.State != TimerRunning {
					if g.h.now.Before(s.Spin.EndsAt()) {
						g.h.now = s.Spin.EndsAt()
					}
					return streamer, WheelSpin{}, true
				}
			case 8:
				n++
				return twitch, ReceiveBidCommand(incoming(fmt.Sprintf("in-%d-%d", seed, n), 1+r.Int64N(500), fmt.Sprint("lot ", r.IntN(5)))), true
			}
			return Actor{}, nil, false
		}
		for range 150 {
			g.maybePrepareSpin()
			before := g.h.state.Clone()
			actor, cmd := g.command()
			_, err := g.h.try(actor, cmd)
			if _, isBid := cmd.(receiveBid); isBid && err == nil && gameOn(&before) && !gameOn(&g.h.state) {
				t.Fatalf("seed %d: a paid bid stopped a game", seed)
			}
			if g.h.state.Game != nil && g.h.state.Game.Over() {
				over++
			}
		}
		replayEquals(t, g.h)
	}
	if over < 50 {
		t.Fatalf("only %d states with a finished game; widen the generator", over)
	}
}

// --- shared vectors -----------------------------------------------------------------------

type gameVector struct {
	Name   string `json:"name"`
	Seed   string `json:"seed"`
	Hash   string `json:"hash"`
	Format string `json:"format"` // normal or a Format
	Group  int    `json:"group"`
	Show   int    `json:"show"`
	Slots  []struct {
		Key    string `json:"key"`
		Weight string `json:"weight"`
	} `json:"slots"`
	Digest string `json:"digest"`
	// Draws are the first numbers of the first step ("spin" or "start") below the total.
	Draws  []string `json:"draws"`
	Out    []string `json:"out"`
	Winner string   `json:"winner"`
	// Drawn are all numbers of the spin or game, in order, as on the ticket.
	Drawn []string `json:"drawn"`
}

// TestGameVectors writes and checks what frontend/src/features/tickets/verify.ts must repeat.
// Regenerate after a deliberate change with -update.
func TestGameVectors(t *testing.T) {
	const dir = "testdata/wheelgame"
	cases := []struct {
		name  string
		w     []int64
		f     string
		group int
		show  int
	}{
		{"normal", []int64{100, 250, 1, 49}, "normal", 0, 0},
		{"normal-huge", []int64{4_000_000_000_000_001, 5_007_199_254_740_981, 9}, "normal", 0, 0},
		{"dropout", []int64{100, 250, 1, 49, 600, 30}, "dropout", 2, 10},
		{"dropout-opening", []int64{5, 9, 1, 49, 600, 30, 30, 30, 2, 77, 4, 1000}, "dropout", 2, 4},
		{"classic", []int64{100, 250, 1, 49, 600, 30}, "dropoutClassic", 2, 10},
		{"classic-opening", []int64{5, 9, 1, 49, 600, 30, 30, 30, 2, 77, 4, 1000}, "dropoutClassic", 2, 4},
		{"battle-2", []int64{100, 250, 1, 49, 600, 30, 30}, "battle", 2, 10},
		{"battle-3-opening", []int64{5, 9, 1, 49, 600, 30, 30, 30, 2, 77, 4, 1000, 8, 8}, "battle", 3, 5},
		{"battle-4", []int64{5, 9, 1, 49, 600, 30, 30, 30, 2, 77, 4}, "battle", 4, 50},
	}
	for i, c := range cases {
		seal := Seal{ID: "t", N: 1, Seed: strings.Repeat(fmt.Sprintf("%02x", 17*i+3), 32)}
		slots := testSlots(c.w...)
		total, _ := slotsTotal(slots)
		v := gameVector{Name: c.name, Seed: seal.Seed, Hash: seal.Hash(), Format: c.f, Group: c.group, Show: c.show, Digest: slotsDigest(slots), Out: []string{}}
		for _, s := range slots {
			v.Slots = append(v.Slots, struct {
				Key    string `json:"key"`
				Weight string `json:"weight"`
			}{s.Key, fmt.Sprint(s.Weight)})
		}
		step := "start"
		if c.f == "normal" {
			step = "spin"
		}
		r := seal.Random(step, slots)
		for range 4 {
			n, err := r(total)
			if err != nil {
				t.Fatal(err)
			}
			v.Draws = append(v.Draws, fmt.Sprint(n))
		}
		if c.f == "normal" {
			sp, err := drawSpin(slots, nil, WheelRules{}, t0, seal.Random("spin", slots), seededRandom(1), testIDs())
			if err != nil {
				t.Fatal(err)
			}
			v.Winner, v.Drawn = slots[sp.WinnerIndex].Key, []string{fmt.Sprint(sp.Ticket)}
		} else {
			g := mustStart(t, slots, GameOptions{Format: Format(c.f), Group: c.group, Show: c.show}, &seal, seededRandom(1))
			g, _ = playOn(t, g, seededRandom(2))
			v.Out, v.Winner = g.Out, g.Left[0].Key
			for _, n := range g.drawn(seal) {
				v.Drawn = append(v.Drawn, fmt.Sprint(n))
			}
			want := g.Rounds + g.Opened // a battle's opening drops several lots per draw
			if g.Winner != "" {
				want++
			}
			if len(v.Drawn) == 0 || g.Format != FormatBattle && len(v.Drawn) != want {
				t.Fatalf("%s: %d numbers, want %d", c.name, len(v.Drawn), want)
			}
		}
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, '\n')
		path := filepath.Join(dir, c.name+".json")
		if *updateVectors {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		had, err := os.ReadFile(path)
		if err != nil || !reflect.DeepEqual(had, raw) {
			t.Errorf("%s is out of date (%v); run with -update", path, err)
		}
	}
}

func TestGameCloneIsDeep(t *testing.T) {
	h := gameHarness(t, 1, 2, 3)
	h.do(streamer, WheelStart{Format: "dropout"})
	c := h.state.Clone()
	c.Game.Left[0].Weight = 99
	if h.state.Game.Left[0].Weight == 99 {
		t.Fatal("Clone shares the game")
	}
}
