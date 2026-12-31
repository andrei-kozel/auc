package auction

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"slices"
	"time"
)

// The wheel (M2, m2-design §2). A wheel is a list of slots with integer weights; a ticket
// drawn uniformly from [0, Σweights) picks the winner, so every slot wins with exactly its
// share of the total. The domain never reads a random source: DrawSpin gets one injected
// (W1), and the spin it returns records the ticket and the duration, so replay never re-draws.

// Wheel limits.
const (
	SpinLeadMs       = 500       // StartAt = decide time + lead, so all tabs start together
	MinSpinMs        = 1_000     // shortest spin
	MaxSpinMs        = 60_000    // longest spin
	DefaultSpinMs    = 12_000    // fixed duration when the rules are unset (settings default)
	MaxDividing      = 8         // 1 = off
	DivideMinShareBP = 1_000     // a slot is divided only if its share is ≥ 10 %
	MaxWheelTotal    = 1<<53 - 1 // Σ weights; tickets and positions are exact integers in a JS number
	// (the rendered angle is a float64 in degrees and resolves a single position only up to
	// about 10^14 positions; beyond that the drawing is approximate, the result stays exact)
	MaxWheelItems = DefaultMaxLots // own list size (2,000)
)

// WheelSlot is one slot of a wheel. The auction wheel keys slots by lot id and leaves Name
// empty (clients show the current lot names); the own list has no keys and carries names.
type WheelSlot struct {
	Key    string `json:"key"`            // lot id (auction wheel) or "" (own list)
	Name   string `json:"name,omitempty"` // own list only
	Weight int64  `json:"weight"`         // > 0
}

// Spin is one drawn spin: everything a client needs to animate it identically, and
// everything the server needs to confirm its winner later.
type Spin struct {
	ID          string      `json:"id"`            // NewID
	Seq         int64       `json:"seq,omitempty"` // auction wheel: seq of its WheelSpun (set by Apply)
	Slots       []WheelSlot `json:"slots"`
	Total       int64       `json:"total"`       // Σ weights ≤ MaxWheelTotal
	Ticket      int64       `json:"ticket"`      // uniform in [0, Total)
	WinnerIndex int         `json:"winnerIndex"` // PickWinner(weights, ticket)
	AtOrBelow   int64       `json:"atOrBelow"`   // Σ weights of slots with weight ≤ the winner's
	Dividing    int         `json:"dividing"`    // 1..MaxDividing, from the rules at spin time
	PrevStopPos int64       `json:"prevStopPos"` // rest position of the previous spin on this wheel
	PrevTotal   int64       `json:"prevTotal"`   // 0 = no previous spin (rest angle 0)
	StartAt     time.Time   `json:"startAt"`     // decide time (ms precision) + SpinLeadMs
	DurationMs  int64       `json:"durationMs"`
	// A round of a game (game.go): the slot hit drops out (dropout) or takes the others'
	// points (battle).
	Game  string `json:"game,omitempty"`
	Round int    `json:"round,omitempty"`
	// Seal is what the ticket came from, shown with the spin: a normal spin's own seal, or the
	// game's with its last round.
	Seal *Seal `json:"seal,omitempty"`
}

// Segment is one drawn piece of a slot on the wheel (m2-design §2.3). Segments tile
// [0, Total) in drawing order; the pieces of slot i have lengths summing to its weight.
type Segment struct {
	Slot  int   `json:"slot"`  // index into Spin.Slots
	Piece int   `json:"piece"` // 0-based piece of that slot
	From  int64 `json:"from"`  // first wheel position of the segment
	Len   int64 `json:"len"`   // > 0
}

// WheelRules are the streamer's wheel settings at spin time. A fixed duration has
// MinMs == MaxMs. The zero value means the defaults (DefaultSpinMs, no dividing).
type WheelRules struct {
	MinMs, MaxMs int64
	Dividing     int
	RoundMs      int64 // a round of a game; 0 = DefaultRoundMs
	Verifiable   bool  // draw from a seal
}

// EndsAt is when the spin stops: StartAt + DurationMs.
func (s Spin) EndsAt() time.Time {
	return s.StartAt.Add(time.Duration(s.DurationMs) * time.Millisecond)
}

// Segments returns the wheel layout of the spin (m2-design §2.3): segments in drawing
// order, tiling [0, Total); see layout. At most len(Slots) + 10·(Dividing−1) segments.
func (s Spin) Segments() []Segment {
	return layout(s.Slots, s.Dividing)
}

// StopPos returns the wheel position the pointer stops at (m2-design §2.3): the ticket's
// offset o inside the winning slot, mapped into the piece of that slot that holds o. It is
// 0 for a spin that is not valid (see Check).
func (s Spin) StopPos() int64 {
	if len(s.Slots) == 0 || s.Ticket < 0 || s.Ticket >= s.Total {
		return 0
	}
	return stopPosIn(s.Segments(), s.Slots, s.Ticket)
}

// layout lays the slots out as segments (m2-design §2.3):
//
//  1. slot i is cut into k_i = d pieces if d > 1, its share is ≥ DivideMinShareBP and
//     w_i ≥ d (so no piece is empty); otherwise k_i = 1;
//  2. piece j of slot i covers the slot-local offsets [⌊j·w_i/k_i⌋, ⌊(j+1)·w_i/k_i⌋);
//  3. if no slot is cut, segments are the slots in order; otherwise piece j of a cut slot
//     gets round j and an uncut slot gets round r mod d (r = its rank among uncut slots), and
//     segments are sorted by (round, slot, piece), which spreads the big slots around the
//     wheel;
//  4. segments are laid end to end from 0.
//
// Every slot keeps exactly w_i positions, so dividing never changes a chance.
func layout(slots []WheelSlot, d int) []Segment {
	var total int64
	for _, sl := range slots {
		total += sl.Weight
	}
	type piece struct {
		round int
		seg   Segment
	}
	pieces := make([]piece, 0, len(slots))
	divided, rank := false, 0
	for i, sl := range slots {
		if d > 1 && sl.Weight >= int64(d) && shareAtLeast(sl.Weight, total, DivideMinShareBP) {
			divided = true
			w := sl.Weight
			for j := range d {
				start, end := int64(j)*w/int64(d), int64(j+1)*w/int64(d)
				pieces = append(pieces, piece{round: j, seg: Segment{Slot: i, Piece: j, Len: end - start}})
			}
			continue
		}
		round := 0
		if d > 1 {
			round = rank % d
		}
		rank++
		pieces = append(pieces, piece{round: round, seg: Segment{Slot: i, Len: sl.Weight}})
	}
	if divided {
		// Pieces were appended in (slot, piece) order, so a stable sort by round gives
		// (round, slot, piece).
		slices.SortStableFunc(pieces, func(a, b piece) int { return a.round - b.round })
	}
	out := make([]Segment, len(pieces))
	var from int64
	for k, p := range pieces {
		out[k] = p.seg
		out[k].From = from
		from += p.seg.Len
	}
	return out
}

// shareAtLeast reports w·10000 ≥ bp·total, in 128 bits (w·10000 can exceed int64 for a
// wheel near MaxWheelTotal).
func shareAtLeast(w, total int64, bp int64) bool {
	hi1, lo1 := bits.Mul64(uint64(w), MaxBP)
	hi2, lo2 := bits.Mul64(uint64(bp), uint64(total))
	return hi1 > hi2 || (hi1 == hi2 && lo1 >= lo2)
}

// stopPosIn maps ticket to its wheel position in segs: the winning slot's pieces appear in
// segs in piece order and cover consecutive slot-local offsets, so the offset is walked
// through them.
func stopPosIn(segs []Segment, slots []WheelSlot, ticket int64) int64 {
	win, o := 0, ticket
	for win < len(slots)-1 && o >= slots[win].Weight {
		o -= slots[win].Weight
		win++
	}
	for _, sg := range segs {
		if sg.Slot != win {
			continue
		}
		if o < sg.Len {
			return sg.From + o
		}
		o -= sg.Len
	}
	return 0 // unreachable for a valid spin
}

// DrawSpin draws a spin over slots: ticket = random(Total); duration = MinMs +
// random(MaxMs−MinMs+1) (no draw when equal). It validates the slots (at least one, weights
// > 0, Total ≤ MaxWheelTotal: CodeWheelEmpty / CodeInvalid); random and newID are called only
// after every check passed. prev (the previous spin on this wheel) may be nil. An error from
// random is returned as is (not a domain error).
func DrawSpin(slots []WheelSlot, prev *Spin, rules WheelRules, now time.Time,
	random func(n int64) (int64, error), newID func() string) (Spin, error) {
	return drawSpin(slots, prev, rules, now, random, random, newID)
}

// drawSpin is DrawSpin with a source of its own for the ticket (a seal, or a game's draw).
func drawSpin(slots []WheelSlot, prev *Spin, rules WheelRules, now time.Time,
	tickets, random func(n int64) (int64, error), newID func() string) (Spin, error) {
	if len(slots) == 0 {
		return Spin{}, errorf(CodeWheelEmpty, "the wheel has no slot with weight > 0")
	}
	total, err := slotsTotal(slots)
	if err != nil {
		return Spin{}, err
	}
	if tickets == nil || random == nil || newID == nil {
		return Spin{}, errors.New("auction: DrawSpin needs a random source and an id generator")
	}
	rules = rules.normalized()
	ticket, err := drawBelow(tickets, total)
	if err != nil {
		return Spin{}, err
	}
	duration := rules.MinMs
	if rules.MaxMs > rules.MinMs {
		extra, err := drawBelow(random, rules.MaxMs-rules.MinMs+1)
		if err != nil {
			return Spin{}, err
		}
		duration += extra
	}
	winner := slotOf(slots, ticket)
	sp := Spin{
		ID:          newID(),
		Slots:       slices.Clone(slots),
		Total:       total,
		Ticket:      ticket,
		WinnerIndex: winner,
		AtOrBelow:   atOrBelow(slots, slots[winner].Weight),
		Dividing:    rules.Dividing,
		StartAt:     now.UTC().Truncate(time.Millisecond).Add(SpinLeadMs * time.Millisecond),
		DurationMs:  duration,
	}
	if prev != nil && prev.Total > 0 {
		sp.PrevStopPos, sp.PrevTotal = prev.StopPos(), prev.Total
	}
	return sp, nil
}

// normalized fills unset rules with the defaults and clamps the rest into range, so a spin
// always records a valid duration range and dividing (settings validate them already).
func (r WheelRules) normalized() WheelRules {
	if r.MinMs == 0 && r.MaxMs == 0 {
		r.MinMs, r.MaxMs = DefaultSpinMs, DefaultSpinMs
	}
	r.MinMs = min(max(r.MinMs, MinSpinMs), MaxSpinMs)
	r.MaxMs = min(max(r.MaxMs, r.MinMs), MaxSpinMs)
	r.Dividing = min(max(r.Dividing, 1), MaxDividing)
	return r
}

// slotsTotal is Σ weights; every weight must be > 0 and the total ≤ MaxWheelTotal.
func slotsTotal(slots []WheelSlot) (int64, error) {
	var total int64
	for i, sl := range slots {
		if sl.Weight <= 0 {
			return 0, errorf(CodeInvalid, "wheel slot %d has weight %d (must be > 0)", i, sl.Weight)
		}
		if sl.Weight > MaxWheelTotal-total {
			return 0, errorf(CodeInvalid, "the wheel total exceeds %d", int64(MaxWheelTotal))
		}
		total += sl.Weight
	}
	return total, nil
}

// drawBelow calls random(n) and refuses a value outside [0, n): a broken source must never
// produce a spin that Check would reject.
func drawBelow(random func(n int64) (int64, error), n int64) (int64, error) {
	v, err := random(n)
	if err != nil {
		return 0, err
	}
	if v < 0 || v >= n {
		return 0, fmt.Errorf("auction: random source returned %d outside [0, %d)", v, n)
	}
	return v, nil
}

// slotOf is PickWinner over slots whose weights are known to be > 0 with ticket < total.
func slotOf(slots []WheelSlot, ticket int64) int {
	for i, sl := range slots {
		if ticket < sl.Weight {
			return i
		}
		ticket -= sl.Weight
	}
	return len(slots) - 1 // unreachable for a valid ticket
}

// atOrBelow is Σ weights of the slots whose weight is ≤ w.
func atOrBelow(slots []WheelSlot, w int64) int64 {
	var sum int64
	for _, sl := range slots {
		if sl.Weight <= w {
			sum += sl.Weight
		}
	}
	return sum
}

// RandomFrom returns a uniform sampler over [0, n) that reads r, via crypto/rand.Int
// (rejection sampling, no modulo bias). Production passes crypto/rand.Reader; tests pass a
// seeded math/rand/v2 ChaCha8 (an io.Reader). Errors from r are returned; n ≤ 0 is
// CodeInvalid. The sampler is safe for concurrent use only if r is: crypto/rand.Reader is, a
// ChaCha8 is not, so a seeded source shared between goroutines (actors) needs a mutex.
func RandomFrom(r io.Reader) func(n int64) (int64, error) {
	return func(n int64) (int64, error) {
		if n <= 0 {
			return 0, errorf(CodeInvalid, "random range [0, %d) is empty", n)
		}
		v, err := rand.Int(r, big.NewInt(n))
		if err != nil {
			return 0, err
		}
		return v.Int64(), nil
	}
}

// AuctionSlots returns the slots of the auction wheel: the lots with effective amount > 0,
// in table order, keyed by lot id, weighted by their effective amounts, without the lots taken
// off the wheel.
func AuctionSlots(s Auction) []WheelSlot {
	eff := Effective(s.Lots)
	out := []WheelSlot{}
	for i, l := range s.Lots {
		if eff[i] > 0 && !slices.Contains(s.WheelOut, l.ID) {
			out = append(out, WheelSlot{Key: l.ID, Weight: eff[i]})
		}
	}
	return out
}

// SpinCurrent reports whether the auction's latest spin may still be confirmed: the auction
// is live and its slots (keys and weights, in order) equal AuctionSlots now.
//
// Staleness is derived, never stored: renaming or pinning a lot keeps a spin current; any
// change of an effective amount or a lot with weight > 0 added or removed makes it stale (a
// lock change does when it changes a weight); any later change that restores the exact
// weights — an undo, or edits that happen to restore them — makes it current again, since
// the spin was drawn on exactly those weights (fair, and intended).
//
// A round of a game is current while its game is.
func SpinCurrent(s Auction) bool { return SpinCurrentIn(&s, Effective(s.Lots)) }

// SpinCurrentIn is SpinCurrent with eff = Effective(s.Lots); it does not allocate.
func SpinCurrentIn(s *Auction, eff []int64) bool {
	if s.Spin == nil || s.Status != StatusLive {
		return false
	}
	if s.Spin.Game == "" && s.Game != nil && !s.Game.Over() {
		return false // a game started since
	}
	if s.Spin.Game != "" {
		return s.Game != nil && s.Game.ID == s.Spin.Game && GameCurrentIn(s, eff)
	}
	return wheelIs(s, eff, s.Spin.Slots)
}

// ValidateWheelItems cleans an own wheel list: names follow the lot-name rules, 1 ≤ amount ≤
// MaxBidAmount, at most MaxWheelItems items, Σ amounts ≤ MaxWheelTotal. Errors are
// CodeInvalid. The result is never nil.
func ValidateWheelItems(items []WheelItem) ([]WheelItem, error) {
	if len(items) > MaxWheelItems {
		return nil, errorf(CodeInvalid, "the wheel list has %d items, at most %d", len(items), MaxWheelItems)
	}
	out := make([]WheelItem, len(items))
	var total int64
	for i, it := range items {
		name, err := CleanText("name", it.Name, MaxLotNameLength)
		if err != nil {
			return nil, itemError(i, err)
		}
		if err := checkAmount(it.Amount, 1); err != nil {
			return nil, itemError(i, err)
		}
		if total += it.Amount; total > MaxWheelTotal {
			return nil, errorf(CodeInvalid, "the wheel list's total exceeds %d", int64(MaxWheelTotal))
		}
		out[i] = WheelItem{Name: name, Amount: it.Amount}
	}
	return out, nil
}

// itemError prefixes a domain error with the 1-based item number.
func itemError(i int, err error) error {
	var de *Error
	if errors.As(err, &de) {
		return &Error{Code: de.Code, Msg: fmt.Sprintf("item %d: %s", i+1, de.Msg)}
	}
	return err
}

// ItemSlots returns the wheel slots of an own list: no keys, Name = item name. The result
// is never nil.
func ItemSlots(items []WheelItem) []WheelSlot {
	out := make([]WheelSlot, len(items))
	for i, it := range items {
		out[i] = WheelSlot{Name: it.Name, Weight: it.Amount}
	}
	return out
}

func (s Spin) clone() Spin {
	out := s
	out.Slots = slices.Clone(s.Slots)
	if s.Seal != nil {
		seal := *s.Seal
		out.Seal = &seal
	}
	return out
}

// checkSpin verifies a recorded spin (Check, m2-design §2.2): slots non-empty with weights
// > 0 summing to Total ≤ MaxWheelTotal, the ticket in range and its winner and AtOrBelow
// consistent, dividing and duration in range, a sane previous rest position.
func checkSpin(sp Spin) error {
	if sp.ID == "" {
		return fmt.Errorf("spin has no id")
	}
	if len(sp.Slots) == 0 {
		return fmt.Errorf("spin %s has no slots", sp.ID)
	}
	total, err := slotsTotal(sp.Slots)
	if err != nil {
		return fmt.Errorf("spin %s: %w", sp.ID, err)
	}
	if total != sp.Total {
		return fmt.Errorf("spin %s total %d != Σ weights %d", sp.ID, sp.Total, total)
	}
	if sp.Ticket < 0 || sp.Ticket >= sp.Total {
		return fmt.Errorf("spin %s ticket %d outside [0, %d)", sp.ID, sp.Ticket, sp.Total)
	}
	if w := slotOf(sp.Slots, sp.Ticket); w != sp.WinnerIndex {
		return fmt.Errorf("spin %s winner index %d, ticket %d lands on %d", sp.ID, sp.WinnerIndex, sp.Ticket, w)
	}
	if want := atOrBelow(sp.Slots, sp.Slots[sp.WinnerIndex].Weight); sp.AtOrBelow != want {
		return fmt.Errorf("spin %s atOrBelow %d, want %d", sp.ID, sp.AtOrBelow, want)
	}
	if sp.Dividing < 1 || sp.Dividing > MaxDividing {
		return fmt.Errorf("spin %s dividing %d outside 1..%d", sp.ID, sp.Dividing, MaxDividing)
	}
	if sp.DurationMs < MinSpinMs || sp.DurationMs > MaxSpinMs {
		return fmt.Errorf("spin %s duration %d ms outside %d..%d", sp.ID, sp.DurationMs, MinSpinMs, MaxSpinMs)
	}
	if sp.PrevTotal < 0 || sp.PrevTotal > MaxWheelTotal || sp.PrevStopPos < 0 ||
		(sp.PrevTotal == 0 && sp.PrevStopPos != 0) || (sp.PrevTotal > 0 && sp.PrevStopPos >= sp.PrevTotal) {
		return fmt.Errorf("spin %s previous rest %d of %d is invalid", sp.ID, sp.PrevStopPos, sp.PrevTotal)
	}
	if sp.StartAt.IsZero() {
		return fmt.Errorf("spin %s has no start time", sp.ID)
	}
	return nil
}

// PickWinner returns the index of the slot that a ticket lands on. Weights are lot totals;
// a slot with weight w owns the half-open range of w consecutive tickets, so every lot wins
// with exactly its share of the total (SPEC "Wheel").
//
// The ticket must be uniform in [0, WheelTotal(weights)). It is drawn by the caller
// (crypto/rand on the server, or a random.org signed ticket for verifiable random) and
// recorded in the WheelSpun event, so replay never re-draws (ADR-0004). Errors are
// CodeInvalid.
func PickWinner(weights []int64, ticket uint64) (int, error) {
	total, err := WheelTotal(weights)
	if err != nil {
		return -1, err
	}
	if ticket >= total {
		return -1, errorf(CodeInvalid, "ticket %d out of range [0, %d)", ticket, total)
	}
	var acc uint64
	for i, w := range weights {
		acc += uint64(w)
		if ticket < acc {
			return i, nil
		}
	}
	return -1, errorf(CodeInvalid, "ticket %d matched no slot", ticket)
}

// WheelTotal is the exclusive upper bound for a ticket. It rejects what PickWinner rejects:
// a negative weight, a total that overflows uint64, and a wheel with no weight (no ticket
// can be drawn from an empty range). Errors are CodeInvalid.
func WheelTotal(weights []int64) (uint64, error) {
	var total uint64
	for i, w := range weights {
		if w < 0 {
			return 0, errorf(CodeInvalid, "wheel weight %d is negative (%d)", i, w)
		}
		next := total + uint64(w)
		if next < total {
			return 0, errorf(CodeInvalid, "wheel weights overflow")
		}
		total = next
	}
	if total == 0 {
		return 0, errorf(CodeInvalid, "the wheel has no weight")
	}
	return total, nil
}
