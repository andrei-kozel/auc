// Package auction is the pure auction domain: state, commands, events and the rules that
// connect them (ADR-0003, ADR-0004).
//
//	DecideCommand(state, command, context) -> Decision{events, texts, autosave}
//	Apply(state, event)                    -> state     the only way state changes
//	Invert(event)                          -> commands  how undo reverses a fact
//
// The package does no I/O and reads no clock or random source: time, ids and permissions
// arrive in DecideContext, and anything random (a wheel spin) is decided by the caller and
// recorded in the event. Replay, undo, rollback and tests all use the same functions.
// Rule: this package imports nothing from the rest of the project (ADR-0001).
//
// Viewer personal data never appears here. A bid references its ParticipantID; the
// nickname and message live in the participants and bid_texts tables (ADR-0004, ADR-0013).
package auction

import (
	"math"
	"math/bits"
	"slices"
	"time"
)

// Source identifies where a bid came from.
type Source string

const (
	SourceManual         Source = "manual"
	SourceTwitch         Source = "twitch"
	SourceDonationAlerts Source = "donationalerts"
	SourceDonatePay      Source = "donatepay"
)

// Status is the life-cycle stage of an auction.
type Status string

const (
	StatusLive  Status = "live"
	StatusEnded Status = "ended"
)

// Limits. Plan entitlements may lower or raise the bid and lot caps (ADR-0012).
const (
	DefaultMaxBids = 10_000 // bid records per auction, pending included (M1-12)
	DefaultMaxLots = 2_000  // lots per auction (abuse bound, m1-design OP-2)

	MaxBidAmount = 1_000_000_000 // per bid; keeps total × 9999 inside int64

	MaxLotNameLength     = 200
	MaxNicknameLength    = 64
	MaxMessageLength     = 500
	MaxAuctionNameLength = 100
	MaxTypeLabelLength   = 40
	MaxCustomTypeIDLen   = 40

	MaxTimerMs = 24 * 60 * 60 * 1000 // timer value and |deltaMs|

	MaxSplitParts   = 20
	MaxMergeSources = 50
	MaxUndoTargets  = 50 // seqs of one undo, and targets + dependents together (m4-design §4.3)

	MaxLinksPerLot = 10
	MaxLinkURLLen  = 2048

	// DefaultInitialTimerMs is used when DecideContext.Rules.InitialMs is not set
	// (matches the settings default, m1-design §8.1).
	DefaultInitialTimerMs = 600_000

	// MaxBP is the exclusive upper bound of a lock and of the sum of all locks (100 %).
	MaxBP = 10_000
)

// Auction is the in-memory state of one auction, owned by exactly one actor.
type Auction struct {
	ID            string    `json:"id"`
	StreamerID    string    `json:"streamerId"`
	Name          string    `json:"name"`
	Type          string    `json:"type"`      // games|movies|series|anime|videos|other|custom:<id>
	TypeLabel     string    `json:"typeLabel"` // display name of a custom type, "" for built-ins
	Status        Status    `json:"status"`
	Seq           int64     `json:"seq"` // seq of the last applied event
	CreatedAt     time.Time `json:"createdAt"`
	EndedAt       time.Time `json:"endedAt,omitzero"`
	Winner        *Winner   `json:"winner,omitempty"`
	Timer         Timer     `json:"timer"`
	NextLotNumber int       `json:"nextLotNumber"` // lot numbers are never reused
	Lots          []Lot     `json:"lots"`
	Pending       []Bid     `json:"pending"` // bids not placed in any lot yet, in arrival order
	BidCount      int       `json:"bidCount"`
	// Checks are the AI results by Bid.CheckKey (M6). Each belongs to a bid in the auction;
	// nil when there are none.
	Checks map[string]BidCheck `json:"checks,omitempty"`
	Game   *Game               `json:"game,omitempty"` // the wheel game, until the next normal spin or a cancel (m7-wheels-design §3)
	Seal   *Seal               `json:"seal,omitempty"` // what the next verifiable spin or game draws from
	// WheelOut are the lots taken off the wheel; they stay in the auction with their points.
	WheelOut []string `json:"wheelOut,omitempty"`
	Spin     *Spin    `json:"spin,omitempty"` // latest auction-wheel spin; never cleared (m2-design §2.1)
}

// New returns an empty live auction. Production state always starts from AuctionCreated
// (see Create); New is kept for tests. Slices are empty, not nil, so New, Clone and a JSON
// round trip all agree (M0 review M18).
func New(id, streamerID, auctionType string) Auction {
	return Auction{
		ID: id, StreamerID: streamerID, Type: auctionType, Status: StatusLive, NextLotNumber: 1,
		Timer: Timer{State: TimerStopped}, Lots: []Lot{}, Pending: []Bid{},
	}
}

// EndMethod says how an auction's winner was chosen.
type EndMethod string

const (
	EndTopBid  EndMethod = "topBid"
	EndNone    EndMethod = "none"    // ended without a winner
	EndWheel   EndMethod = "wheel"   // the winner of a confirmed spin (M2)
	EndDropout EndMethod = "dropout" // the winner of a wheel game (M7)
	EndBattle  EndMethod = "battle"
)

// Winner is the result recorded when an auction ends. The chance of winning is
// Effective/PoolTotal and the chance of any lot at or below the winner AtOrBelow/PoolTotal;
// PoolTotal 0 (auctions ended before M2, or ended without a winner) means "unknown".
type Winner struct {
	LotID     string    `json:"lotId,omitempty"` // empty when Method = none
	LotName   string    `json:"lotName,omitempty"`
	Total     int64     `json:"total"`
	Effective int64     `json:"effective"`
	Method    EndMethod `json:"method"`
	PoolTotal int64     `json:"poolTotal,omitempty"` // Σ effective of the lots that could win
	AtOrBelow int64     `json:"atOrBelow,omitempty"` // Σ effective of lots with effective ≤ the winner's
	SpinSeq   int64     `json:"spinSeq,omitempty"`   // wheel only: seq of the confirmed WheelSpun
}

// TimerState says whether the timer runs.
type TimerState string

const (
	TimerStopped TimerState = "stopped"
	TimerRunning TimerState = "running"
	TimerPaused  TimerState = "paused"
)

// Timer is stored as a deadline, never as a ticking counter, so a restart or deploy cannot
// add or lose time (ADR-0010).
type Timer struct {
	State        TimerState `json:"state"`
	EndsAt       time.Time  `json:"endsAt,omitzero"`       // running only
	RemainingMs  int64      `json:"remainingMs,omitzero"`  // stopped/paused: the value shown
	RunMs        int64      `json:"runMs,omitzero"`        // time run before the current run
	RunningSince time.Time  `json:"runningSince,omitzero"` // running only
}

// Equal reports whether two timers hold the same values (times compared with time.Equal).
func (t Timer) Equal(o Timer) bool {
	return t.State == o.State && t.EndsAt.Equal(o.EndsAt) && t.RemainingMs == o.RemainingMs &&
		t.RunMs == o.RunMs && t.RunningSince.Equal(o.RunningSince)
}

// Lot is one option in an auction. Its total is always the sum of its bids.
type Lot struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Name   string `json:"name"`
	Type   string `json:"type,omitempty"`
	ItemID string `json:"itemId,omitempty"` // the catalogue title it is, when AI or a person set it (M6)
	Links  []Link `json:"links,omitempty"`
	// Exclusive is the console family a game came out on only; "" = none or unknown.
	Exclusive string `json:"exclusive,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
	LockedBP  *int   `json:"lockedBp,omitempty"` // basis points 1..9999 (25.5 % = 2550); nil = unlocked
	Bids      []Bid  `json:"bids"`
	Total     int64  `json:"total"` // cached sum of Bids, maintained by Apply
}

// Sum recomputes the total from the bid records. Apply keeps Total equal to it. Sum wraps
// on int64 overflow; Apply and Check use the checked sumBids instead (M0 review H8).
func (l Lot) Sum() int64 {
	var sum int64
	for _, b := range l.Bids {
		sum += b.Amount
	}
	return sum
}

// sumBids returns the sum of the bid amounts, or false if the sum does not fit int64. It adds
// in 128 bits, so only the result must fit: a large bid followed by a negative manual
// correction does not overflow on the way (M1 review M1).
func sumBids(bids []Bid) (int64, bool) {
	var hi, lo uint64 // two's complement 128-bit sum; 10,000 bids cannot overflow it
	for _, b := range bids {
		var carry uint64
		lo, carry = bits.Add64(lo, uint64(b.Amount), 0)
		hi, _ = bits.Add64(hi, uint64(b.Amount>>63), carry) // sign extension
	}
	if hi != uint64(int64(lo)>>63) {
		return 0, false
	}
	return int64(lo), true
}

// addAmount returns a+b, or false if it overflows int64.
func addAmount(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

// subAmount returns a-b, or false if it overflows int64.
func subAmount(a, b int64) (int64, bool) {
	if b == math.MinInt64 {
		return 0, false
	}
	return addAmount(a, -b)
}

// Bid is one contribution by one viewer (SPEC "Bid data model").
type Bid struct {
	ID             string    `json:"id"`
	ParticipantID  string    `json:"participantId"`
	InboxID        string    `json:"inboxId,omitempty"` // integration inbox row, empty for manual bids
	Amount         int64     `json:"amount"`            // points; negative only for a manual set-amount correction
	OriginalAmount *int64    `json:"originalAmount,omitempty"`
	Currency       string    `json:"currency,omitempty"`
	Source         Source    `json:"source"`
	ExternalID     string    `json:"externalId,omitempty"` // needed for Twitch refunds
	CreatedAt      time.Time `json:"createdAt"`
	PlacedBy       string    `json:"placedBy"`               // "auto" or a user id; "" while pending
	SplitGroupID   string    `json:"splitGroupId,omitempty"` // shared by the parts of a split bid
	FromQueue      bool      `json:"fromQueue,omitempty"`    // entered through the pending queue
}

// TextKey is the bid_texts key of the bid's message: parts of a split bid share the
// original's text (m1-design §2.3).
func (b Bid) TextKey() string {
	if b.SplitGroupID != "" {
		return b.SplitGroupID
	}
	return b.ID
}

// CheckKey is the key of the bid's AI check: its payment, or for a bid added by hand the bid
// itself. Parts of a split bid share it.
func (b Bid) CheckKey() string { return redemptionKey(b) }

// returnsToQueue reports whether the bid goes back to the pending queue when its lot is
// deleted, cleared or replaced: paid bids and queue entries do, other manual bids do not.
func (b Bid) returnsToQueue() bool {
	return b.FromQueue || b.Source != SourceManual
}

// LotIndex returns the position of the lot with the given id, or -1.
func (a *Auction) LotIndex(id string) int {
	return slices.IndexFunc(a.Lots, func(l Lot) bool { return l.ID == id })
}

// Lot returns the lot with the given id.
func (a *Auction) Lot(id string) (Lot, bool) {
	if i := a.LotIndex(id); i >= 0 {
		return a.Lots[i], true
	}
	return Lot{}, false
}

// PendingIndex returns the position of the pending bid with the given id, or -1.
func (a *Auction) PendingIndex(id string) int {
	return bidIndex(a.Pending, id)
}

func bidIndex(bids []Bid, id string) int {
	return slices.IndexFunc(bids, func(b Bid) bool { return b.ID == id })
}

// Clone returns a deep copy, so a scratch state can be changed without touching the original.
func (a Auction) Clone() Auction {
	out := a
	if a.Lots != nil {
		out.Lots = make([]Lot, len(a.Lots))
		for i, l := range a.Lots {
			out.Lots[i] = l.clone()
		}
	}
	out.Pending = cloneBids(a.Pending)
	if a.Winner != nil {
		w := *a.Winner
		out.Winner = &w
	}
	if a.Game != nil {
		g := a.Game.clone()
		out.Game = &g
	}
	if a.Seal != nil {
		s := *a.Seal
		out.Seal = &s
	}
	out.WheelOut = slices.Clone(a.WheelOut)
	if a.Spin != nil {
		sp := a.Spin.clone()
		out.Spin = &sp
	}
	if a.Checks != nil {
		out.Checks = make(map[string]BidCheck, len(a.Checks))
		for id, c := range a.Checks {
			out.Checks[id] = c.clone()
		}
	}
	return out
}

func (l Lot) clone() Lot {
	out := l
	out.Links = slices.Clone(l.Links)
	out.Bids = cloneBids(l.Bids)
	out.LockedBP = cloneBP(l.LockedBP)
	return out
}

func cloneLots(lots []Lot) []Lot {
	if lots == nil {
		return nil
	}
	out := make([]Lot, len(lots))
	for i, l := range lots {
		out[i] = l.clone()
	}
	return out
}

func cloneBP(bp *int) *int {
	if bp == nil {
		return nil
	}
	v := *bp
	return &v
}

func cloneBid(b Bid) Bid {
	out := b
	if b.OriginalAmount != nil {
		v := *b.OriginalAmount
		out.OriginalAmount = &v
	}
	return out
}

func cloneBids(bids []Bid) []Bid {
	if bids == nil {
		return nil
	}
	out := make([]Bid, len(bids))
	for i, b := range bids {
		out[i] = cloneBid(b)
	}
	return out
}
