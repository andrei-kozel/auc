package auction

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"time"
)

// Wheel games (M7, docs/architecture/m7-wheels-design.md). A game is a chain of ordinary spins
// that ends with one lot, and every lot wins with exactly its share of the total. The server
// draws each round; Game.Play is the only way a game moves on.

// Format is how a wheel game is played.
type Format string

const (
	FormatDropout        Format = "dropout"        // the winner is drawn first, hidden; each spin takes a loser out
	FormatDropoutClassic Format = "dropoutClassic" // each spin takes a lot out with its real chance to go
	FormatBattle         Format = "battle"         // each spin is a duel; the winner takes the others' points
)

// Bounds of a game's options.
const (
	MinGameGroup, MaxGameGroup, DefaultGameGroup = 2, 4, 2
	MinGameShow, MaxGameShow, DefaultGameShow    = 2, 50, 10
	MinRoundMs, MaxRoundMs, DefaultRoundMs       = 2_000, 60_000, 5_000
)

// dropoutScale is the slice of the smallest lot in a dropout; the others are smaller in
// proportion to their weight.
const dropoutScale = 1_000_000

// GameOptions are what a person chooses when a game starts.
type GameOptions struct {
	Format Format
	Group  int // battle: lots per duel
	Show   int // rounds are played at once until this many lots are left (at least one spin stays)
}

func (o GameOptions) validate() (GameOptions, error) {
	switch o.Format {
	case FormatDropout, FormatDropoutClassic, FormatBattle:
	default:
		return o, errorf(CodeInvalid, "unknown wheel format %q", o.Format)
	}
	if o.Group == 0 {
		o.Group = DefaultGameGroup
	}
	if o.Show == 0 {
		o.Show = DefaultGameShow
	}
	if o.Group < MinGameGroup || o.Group > MaxGameGroup {
		return o, errorf(CodeInvalid, "group must be %d..%d", MinGameGroup, MaxGameGroup)
	}
	if o.Show < MinGameShow || o.Show > MaxGameShow {
		return o, errorf(CodeInvalid, "show must be %d..%d", MinGameShow, MaxGameShow)
	}
	return o, nil
}

// Game is a wheel game as it stands after its latest spin.
type Game struct {
	ID     string      `json:"id"`
	Seq    int64       `json:"seq,omitempty"` // auction wheel: seq of its WheelGameStarted (set by Apply)
	Format Format      `json:"format"`
	Group  int         `json:"group"`
	Show   int         `json:"show"`
	Slots  []WheelSlot `json:"slots"` // as the game started, keys unique
	Total  int64       `json:"total"`
	// Winner is the key a dropout drew first. It must never leave the server before the end.
	Winner string      `json:"winner,omitempty"`
	Left   []WheelSlot `json:"left"`             // still in, in the order of Slots, with their current points
	Out    []string    `json:"out"`              // keys out of the game, first to last
	Opened int         `json:"opened"`           // the first Opened of Out went when the game started
	Played []string    `json:"played,omitempty"` // battle: keys that have played in this bracket round
	Round  int         `json:"round"`            // spins played
	Rounds int         `json:"rounds"`           // spins in the whole game
	Seal   *Seal       `json:"seal,omitempty"`   // what the draws come from, when verifiable
}

// Over reports whether one lot is left.
func (g Game) Over() bool { return len(g.Left) == 1 }

func (g Game) clone() Game {
	g.Slots, g.Left = slices.Clone(g.Slots), slices.Clone(g.Left)
	g.Out, g.Played = slices.Clone(g.Out), slices.Clone(g.Played)
	if g.Seal != nil {
		s := *g.Seal
		g.Seal = &s
	}
	return g
}

// StartGame starts a game over slots (unique keys) and plays its opening. With a seal every
// draw of the game comes from it, else from random.
func StartGame(slots []WheelSlot, o GameOptions, seal *Seal, random func(int64) (int64, error), newID func() string) (Game, error) {
	o, err := o.validate()
	if err != nil {
		return Game{}, err
	}
	if len(slots) < 2 {
		return Game{}, errorf(CodeWheelEmpty, "a game needs at least two lots on the wheel")
	}
	total, err := slotsTotal(slots)
	if err != nil {
		return Game{}, err
	}
	if hi, lo := bits.Mul64(uint64(total), uint64(min(len(slots), o.Show)-1)); o.Format == FormatDropoutClassic && (hi > 0 || lo > MaxWheelTotal) {
		return Game{}, errorf(CodeInvalid, "the wheel total is too large for this format")
	}
	if random == nil || newID == nil {
		return Game{}, errors.New("auction: StartGame needs a random source and an id generator")
	}
	g := Game{ID: newID(), Format: o.Format, Group: o.Group, Show: o.Show, Slots: slices.Clone(slots), Total: total,
		Left: slices.Clone(slots), Out: []string{}, Seal: seal}
	if seal != nil {
		random = seal.Random("start", slots)
	}
	if o.Format == FormatDropout {
		ticket, err := drawBelow(random, total)
		if err != nil {
			return Game{}, err
		}
		g.Winner = slots[slotOf(slots, ticket)].Key
	}
	for len(g.Left) > o.Show {
		round := g.nextSlots()
		if len(g.Left)-len(g.losers(round, 0)) < 2 {
			break // a big duel would end the game unseen: it is played as a spin
		}
		ticket, err := g.draw(round, random)
		if err != nil {
			return Game{}, err
		}
		g.settle(round, slotOf(round, ticket))
	}
	g.Opened = len(g.Out)
	g.Rounds = g.roundsLeft()
	return g, nil
}

// DrawRound draws the next spin of the game. The game itself moves on with Play.
func (g Game) DrawRound(prev *Spin, rules WheelRules, now time.Time, random func(int64) (int64, error), newID func() string) (Spin, error) {
	if g.Over() {
		return Spin{}, errorf(CodeSpinStale, "the game is over")
	}
	slots := g.nextSlots()
	src := random
	if g.Seal != nil {
		src = g.Seal.Random("round/"+strconv.Itoa(g.Round+1), g.Slots)
	}
	ticket, err := g.draw(slots, src)
	if err != nil {
		return Spin{}, err
	}
	ms := rules.RoundMs
	if ms == 0 {
		ms = DefaultRoundMs
	}
	rules.MinMs = min(max(ms, MinRoundMs), MaxRoundMs)
	rules.MaxMs = rules.MinMs
	if g.Format != FormatBattle {
		rules.Dividing = 1
	}
	sp, err := drawSpin(slots, prev, rules, now, func(int64) (int64, error) { return ticket, nil }, random, newID)
	if err != nil {
		return Spin{}, err
	}
	sp.Game, sp.Round = g.ID, g.Round+1
	if g.Seal != nil && len(g.Left)-len(g.losers(slots, sp.WinnerIndex)) == 1 {
		s := *g.Seal
		sp.Seal = &s
	}
	return sp, nil
}

// drawn repeats a finished game with its seal and returns every number drawn: those of the
// start (the winner of a dropout, the opening), then one per round.
func (g Game) drawn(seal Seal) []int64 {
	var out []int64
	record := func(random func(int64) (int64, error)) func(int64) (int64, error) {
		return func(n int64) (int64, error) {
			v, err := random(n)
			out = append(out, v)
			return v, err
		}
	}
	o := GameOptions{Format: g.Format, Group: g.Group, Show: g.Show}
	again, err := StartGame(g.Slots, o, nil, record(seal.Random("start", g.Slots)), func() string { return g.ID })
	for err == nil && !again.Over() {
		var ticket int64
		slots := again.nextSlots()
		if ticket, err = again.draw(slots, record(seal.Random("round/"+strconv.Itoa(again.Round+1), g.Slots))); err != nil {
			break
		}
		again, err = again.Play(Spin{Game: g.ID, Round: again.Round + 1, Slots: slots, WinnerIndex: slotOf(slots, ticket)})
	}
	if err != nil || !slices.Equal(again.Out, g.Out) { // not played from this seal
		return nil
	}
	return out
}

// Play moves the game on by its next spin.
func (g Game) Play(sp Spin) (Game, error) {
	if sp.Game != g.ID || sp.Round != g.Round+1 || g.Over() {
		return Game{}, errorf(CodeInvalid, "spin %s is not round %d of game %s", sp.ID, g.Round+1, g.ID)
	}
	if !slices.Equal(sp.Slots, g.nextSlots()) || sp.WinnerIndex < 0 || sp.WinnerIndex >= len(sp.Slots) {
		return Game{}, errorf(CodeInvalid, "spin %s was not drawn on round %d", sp.ID, sp.Round)
	}
	if g.Winner != "" && sp.Slots[sp.WinnerIndex].Key == g.Winner {
		return Game{}, errorf(CodeInvalid, "spin %s takes the winner out", sp.ID)
	}
	next := g.clone()
	next.settle(sp.Slots, sp.WinnerIndex)
	next.Round++
	return next, nil
}

// nextSlots is the wheel of the next round: the lots of the next duel, or every lot that is
// left with its chance (dropoutClassic) or its slice (dropout) to go.
func (g Game) nextSlots() []WheelSlot {
	if g.Format == FormatBattle {
		return g.duel()
	}
	out := slices.Clone(g.Left)
	if g.Format == FormatDropoutClassic {
		var total int64
		for _, s := range g.Left {
			total += s.Weight
		}
		for i := range out {
			out[i].Weight = total - out[i].Weight
		}
		return out
	}
	smallest := g.Left[0].Weight
	for _, s := range g.Left {
		smallest = min(smallest, s.Weight)
	}
	for i := range out {
		hi, lo := bits.Mul64(uint64(smallest), dropoutScale)
		q, _ := bits.Div64(hi, lo, uint64(out[i].Weight)) // hi < weight: smallest ≤ weight and scale < 2^64
		out[i].Weight = max(1, int64(q))
	}
	return out
}

// duel is the next group of a battle: the smallest lots that have not played in this bracket
// round, smallest first. One left over goes through, and a new bracket round starts.
func (g Game) duel() []WheelSlot {
	var waiting []WheelSlot
	for _, s := range g.Left {
		if !slices.Contains(g.Played, s.Key) {
			waiting = append(waiting, s)
		}
	}
	if len(waiting) < 2 {
		waiting = slices.Clone(g.Left)
	}
	slices.SortStableFunc(waiting, func(a, b WheelSlot) int {
		switch {
		case a.Weight < b.Weight:
			return -1
		case a.Weight > b.Weight:
			return 1
		}
		return 0
	})
	return waiting[:min(g.Group, len(waiting))]
}

// draw returns a ticket on slots. A dropout never lands on its winner.
func (g Game) draw(slots []WheelSlot, random func(int64) (int64, error)) (int64, error) {
	var total, from, skip int64
	for _, s := range slots {
		if g.Winner != "" && s.Key == g.Winner {
			from, skip = total, s.Weight
		}
		if s.Weight > 1<<62-total {
			return 0, errorf(CodeInvalid, "the wheel total is too large for this format")
		}
		total += s.Weight
	}
	t, err := drawBelow(random, total-skip)
	if err != nil {
		return 0, err
	}
	if skip > 0 && t >= from {
		t += skip
	}
	return t, nil
}

// losers are the keys that leave when slot hit of the round is hit.
func (g Game) losers(slots []WheelSlot, hit int) []string {
	if g.Format != FormatBattle {
		return []string{slots[hit].Key}
	}
	out := make([]string, 0, len(slots)-1)
	for i, s := range slots {
		if i != hit {
			out = append(out, s.Key)
		}
	}
	return out
}

// settle applies the result of a round in place.
func (g *Game) settle(slots []WheelSlot, hit int) {
	losers := g.losers(slots, hit)
	if g.Format == FormatBattle {
		var pool int64
		waiting := 0
		for _, s := range g.Left {
			if !slices.Contains(g.Played, s.Key) {
				waiting++
			}
		}
		if waiting < 2 {
			g.Played = nil // this duel opened a new bracket round
		}
		for _, s := range slots {
			pool += s.Weight
		}
		for i := range g.Left {
			if g.Left[i].Key == slots[hit].Key {
				g.Left[i].Weight = pool
			}
		}
		g.Played = append(g.Played, slots[hit].Key)
	}
	g.Left = slices.DeleteFunc(g.Left, func(s WheelSlot) bool { return slices.Contains(losers, s.Key) })
	g.Out = append(g.Out, losers...)
}

// roundsLeft counts the spins until the end; it does not depend on who wins them.
func (g Game) roundsLeft() int {
	left := len(g.Left)
	if g.Format != FormatBattle {
		return left - 1
	}
	waiting, n := 0, 0
	for _, s := range g.Left {
		if !slices.Contains(g.Played, s.Key) {
			waiting++
		}
	}
	for left > 1 {
		if waiting < 2 {
			waiting = left
		}
		size := min(g.Group, waiting)
		waiting -= size
		left -= size - 1
		n++
	}
	return n
}

// result is the winner of a finished game with its points and chance as the game started.
func (g Game) result() (key string, weight, atOrBelowSum int64) {
	key = g.Left[0].Key
	for _, s := range g.Slots {
		if s.Key == key {
			weight = s.Weight
		}
	}
	return key, weight, atOrBelow(g.Slots, weight)
}

// GameCurrent reports whether the auction's game still counts: until its end, while the wheel
// is as it was when the game started; after its end, while the winning lot exists (bids that
// waited during the game may be placed then, and the result stands).
func GameCurrent(s Auction) bool { return GameCurrentIn(&s, Effective(s.Lots)) }

// GameCurrentIn is GameCurrent with eff = Effective(s.Lots); it does not allocate.
func GameCurrentIn(s *Auction, eff []int64) bool {
	if s.Game == nil || s.Status != StatusLive {
		return false
	}
	if s.Game.Over() {
		return s.LotIndex(s.Game.Left[0].Key) >= 0
	}
	return wheelIs(s, eff, s.Game.Slots)
}

// wheelIs reports whether AuctionSlots(s) equals slots, without building it.
func wheelIs(s *Auction, eff []int64, slots []WheelSlot) bool {
	j := 0
	for i := range s.Lots {
		id := s.Lots[i].ID
		if eff[i] <= 0 || slices.Contains(s.WheelOut, id) {
			continue
		}
		if j >= len(slots) || slots[j].Key != id || slots[j].Weight != eff[i] {
			return false
		}
		j++
	}
	return j == len(slots)
}

// gameOn reports a game that is being played: paid bids wait in the queue until its end.
func gameOn(s *Auction) bool {
	return s.Game != nil && !s.Game.Over() && GameCurrent(*s)
}

func checkGame(g Game, sp *Spin) error {
	total, err := slotsTotal(g.Slots)
	if err != nil {
		return fmt.Errorf("game %s: %w", g.ID, err)
	}
	keys := make(map[string]bool, len(g.Slots))
	for _, s := range g.Slots {
		keys[s.Key] = true
	}
	var left int64
	for _, s := range g.Left {
		if !keys[s.Key] {
			return fmt.Errorf("game %s: %s is left but was not in, or is twice", g.ID, s.Key)
		}
		delete(keys, s.Key)
		left += s.Weight
	}
	for _, k := range g.Out {
		if !keys[k] {
			return fmt.Errorf("game %s: %s is out but was not in, or is twice", g.ID, k)
		}
		delete(keys, k)
	}
	switch {
	case g.ID == "" || total != g.Total || len(g.Left) == 0 || len(keys) != 0:
		return fmt.Errorf("game %s: %d left, %d out of %d, total %d", g.ID, len(g.Left), len(g.Out), len(g.Slots), g.Total)
	case g.Format == FormatBattle && left != g.Total:
		return fmt.Errorf("game %s: %d points left of %d", g.ID, left, g.Total)
	case g.Round+g.roundsLeft() != g.Rounds:
		return fmt.Errorf("game %s: round %d of %d with %d left", g.ID, g.Round, g.Rounds, len(g.Left))
	case g.Winner != "" && !slices.ContainsFunc(g.Left, func(s WheelSlot) bool { return s.Key == g.Winner }):
		return fmt.Errorf("game %s: the winner is out", g.ID)
	case g.Round > 0 && (sp == nil || sp.Game != g.ID || sp.Round != g.Round):
		return fmt.Errorf("game %s: round %d is not the latest spin", g.ID, g.Round)
	}
	return nil
}
