// Package auction is the pure auction domain: state, commands, events and the rules that
// connect them (ADR-0003, ADR-0004).
//
//	Decide(state, command, context) -> events   validate a command, produce facts
//	Apply(state, event)            -> state     the only way state changes
//	Invert(event)                  -> commands  how undo reverses a fact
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

// Default limits; plan entitlements may lower or raise them (ADR-0012).
const (
	DefaultMaxBids   = 10_000
	MaxLotNameLength = 200
)

// Auction is the in-memory state of one auction, owned by exactly one actor.
type Auction struct {
	ID            string `json:"id"`
	StreamerID    string `json:"streamerId"`
	Type          string `json:"type"`
	Status        Status `json:"status"`
	Seq           int64  `json:"seq"` // seq of the last applied event
	Timer         Timer  `json:"timer"`
	NextLotNumber int    `json:"nextLotNumber"` // lot numbers are never reused
	Lots          []Lot  `json:"lots"`
	Pending       []Bid  `json:"pending"` // bids not placed in any lot yet
	BidCount      int    `json:"bidCount"`
}

// New returns an empty live auction.
func New(id, streamerID, auctionType string) Auction {
	return Auction{ID: id, StreamerID: streamerID, Type: auctionType, Status: StatusLive, NextLotNumber: 1}
}

// TimerState says whether the timer runs.
type TimerState string

const (
	TimerStopped TimerState = "stopped"
	TimerRunning TimerState = "running"
	TimerPaused  TimerState = "paused"
)

// Timer is stored as a deadline, never as a ticking counter, so a restart or deploy cannot
// add or lose time (ADR-0010). Commands arrive with M1-03.
type Timer struct {
	State       TimerState `json:"state"`
	EndsAt      time.Time  `json:"endsAt,omitzero"`      // when running
	RemainingMs int64      `json:"remainingMs,omitzero"` // when paused or stopped
}

// LinkKind names an external catalogue a lot can link to.
type LinkKind string

// Link points a lot at a store or database page (Steam, TMDB, MyAnimeList, ...).
type Link struct {
	Kind LinkKind `json:"kind"`
	URL  string   `json:"url"`
}

// Lot is one option in an auction. Its total is always the sum of its bids.
type Lot struct {
	ID            string   `json:"id"`
	Number        int      `json:"number"`
	Name          string   `json:"name"`
	Type          string   `json:"type,omitempty"`
	Links         []Link   `json:"links,omitempty"`
	Pinned        bool     `json:"pinned,omitempty"`
	LockedPercent *float64 `json:"lockedPercent,omitempty"`
	Bids          []Bid    `json:"bids"`
	Total         int64    `json:"total"` // cached sum of Bids, maintained by Apply
}

// Sum recomputes the total from the bid records. Apply keeps Total equal to it; tests and
// Check use Sum to prove that.
func (l Lot) Sum() int64 {
	var sum int64
	for _, b := range l.Bids {
		sum += b.Amount
	}
	return sum
}

// Bid is one contribution by one viewer (SPEC "Bid data model").
type Bid struct {
	ID             string      `json:"id"`
	ParticipantID  string      `json:"participantId"`
	InboxID        string      `json:"inboxId,omitempty"` // integration inbox row, empty for manual bids
	Amount         int64       `json:"amount"`            // points after conversion
	OriginalAmount *int64      `json:"originalAmount,omitempty"`
	Currency       string      `json:"currency,omitempty"`
	Source         Source      `json:"source"`
	ExternalID     string      `json:"externalId,omitempty"` // needed for Twitch refunds
	CreatedAt      time.Time   `json:"createdAt"`
	PlacedBy       string      `json:"placedBy"`               // "auto" or a user id
	SplitGroupID   string      `json:"splitGroupId,omitempty"` // shared by the parts of a split bid
	Enrichment     *Enrichment `json:"enrichment,omitempty"`
}

// Enrichment is the AI result attached to an incoming bid (ADR-0008, M6).
type Enrichment struct {
	Title      string  `json:"title,omitempty"`
	Type       string  `json:"type,omitempty"`
	Links      []Link  `json:"links,omitempty"`
	Score      int     `json:"score,omitempty"` // 1-10
	Confidence float64 `json:"confidence,omitempty"`
	Fallback   bool    `json:"fallback,omitempty"` // AI unavailable; bid went to the manual queue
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

// Clone returns a deep copy, so a scratch state can be changed without touching the original.
func (a Auction) Clone() Auction {
	out := a
	out.Lots = make([]Lot, len(a.Lots))
	for i, l := range a.Lots {
		out.Lots[i] = l.clone()
	}
	out.Pending = cloneBids(a.Pending)
	return out
}

func (l Lot) clone() Lot {
	out := l
	out.Links = slices.Clone(l.Links)
	out.Bids = cloneBids(l.Bids)
	if l.LockedPercent != nil {
		p := *l.LockedPercent
		out.LockedPercent = &p
	}
	return out
}

func cloneBids(bids []Bid) []Bid {
	if bids == nil {
		return nil
	}
	out := make([]Bid, len(bids))
	for i, b := range bids {
		out[i] = b
		if b.OriginalAmount != nil {
			v := *b.OriginalAmount
			out[i].OriginalAmount = &v
		}
		if b.Enrichment != nil {
			e := *b.Enrichment
			e.Links = slices.Clone(b.Enrichment.Links)
			out[i].Enrichment = &e
		}
	}
	return out
}
