package auction

import (
	"crypto/rand"
	"io"
	"math/big"
	"time"
)

// The wheel (M2, m2-design §2). A wheel is a list of slots with integer weights; a ticket
// drawn uniformly from [0, Σweights) picks the winner, so every slot wins with exactly its
// share of the total. The domain never reads a random source: DrawSpin gets one injected
// (W1), and the spin it returns records the ticket and the duration, so replay never re-draws.

// Wheel limits.
const (
	SpinLeadMs       = 500            // StartAt = decide time + lead, so all tabs start together
	MinSpinMs        = 1_000          // shortest spin
	MaxSpinMs        = 60_000         // longest spin
	DefaultSpinMs    = 12_000         // fixed duration when the rules are unset (settings default)
	MaxDividing      = 8              // 1 = off
	DivideMinShareBP = 1_000          // a slot is divided only if its share is ≥ 10 %
	MaxWheelTotal    = 1<<53 - 1      // Σ weights; every position is exact in a JS number
	MaxWheelItems    = DefaultMaxLots // own list size (2,000)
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
}

// EndsAt is when the spin stops: StartAt + DurationMs.
func (s Spin) EndsAt() time.Time {
	return s.StartAt.Add(time.Duration(s.DurationMs) * time.Millisecond)
}

// Segments returns the wheel layout of the spin (m2-design §2.3).
func (s Spin) Segments() []Segment {
	return nil // M2-02/M2-03
}

// StopPos returns the wheel position the pointer stops at (m2-design §2.3).
func (s Spin) StopPos() int64 {
	return 0 // M2-02
}

// DrawSpin draws a spin over slots: ticket = random(Total); duration = MinMs +
// random(MaxMs−MinMs+1) (no draw when equal). It validates the slots (at least one, weights
// > 0, Total ≤ MaxWheelTotal: CodeWheelEmpty / CodeInvalid); random and newID are called only
// after every check passed. prev (the previous spin on this wheel) may be nil. An error from
// random is returned as is (not a domain error).
func DrawSpin(slots []WheelSlot, prev *Spin, rules WheelRules, now time.Time,
	random func(n int64) (int64, error), newID func() string) (Spin, error) {
	return Spin{}, errorf(CodeInvalid, "not implemented")
}

// RandomFrom returns a uniform sampler over [0, n) that reads r, via crypto/rand.Int
// (rejection sampling, no modulo bias). Production passes crypto/rand.Reader; tests pass a
// seeded math/rand/v2 ChaCha8 (an io.Reader). Errors from r are returned; n ≤ 0 is
// CodeInvalid.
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
// in table order, keyed by lot id, weighted by their effective amounts.
func AuctionSlots(s Auction) []WheelSlot {
	return nil // M2-01
}

// SpinCurrent reports whether the auction's latest spin may still be confirmed: the auction
// is live and its slots (keys and weights, in order) equal AuctionSlots now.
func SpinCurrent(s Auction) bool {
	return false // M2-05
}

// ValidateWheelItems cleans an own wheel list: names follow the lot-name rules, 1 ≤ amount ≤
// MaxBidAmount, at most MaxWheelItems items, Σ amounts ≤ MaxWheelTotal. Errors are
// CodeInvalid. The result is never nil.
func ValidateWheelItems(items []WheelItem) ([]WheelItem, error) {
	return nil, errorf(CodeInvalid, "not implemented") // M2-04
}

// ItemSlots returns the wheel slots of an own list: no keys, Name = item name.
func ItemSlots(items []WheelItem) []WheelSlot {
	return nil // M2-04
}

func (s Spin) clone() Spin {
	out := s
	if s.Slots != nil {
		out.Slots = append([]WheelSlot(nil), s.Slots...)
	}
	return out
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
