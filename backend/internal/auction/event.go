package auction

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// EventType names a kind of fact.
type EventType string

const (
	EventAuctionCreated     EventType = "AuctionCreated"
	EventAuctionRenamed     EventType = "AuctionRenamed"
	EventAuctionTypeChanged EventType = "AuctionTypeChanged"
	EventLotAdded           EventType = "LotAdded"
	EventLotRenamed         EventType = "LotRenamed"
	EventLotDeleted         EventType = "LotDeleted"
	EventLotRestored        EventType = "LotRestored"
	EventLotPinned          EventType = "LotPinned"
	EventLotLockChanged     EventType = "LotLockChanged"
	EventBidPlaced          EventType = "BidPlaced"
	EventBidRemoved         EventType = "BidRemoved"
	EventBidQueued          EventType = "BidQueued"
	EventBidMoved           EventType = "BidMoved"
	EventBidSplit           EventType = "BidSplit"
	EventSplitReverted      EventType = "SplitReverted"
	EventLotsMerged         EventType = "LotsMerged"
	EventMergeReverted      EventType = "MergeReverted"
	EventLotsReplaced       EventType = "LotsReplaced"
	EventTimerChanged       EventType = "TimerChanged"
	EventTimerEnded         EventType = "TimerEnded"
	EventAuctionEnded       EventType = "AuctionEnded"
	EventUndoApplied        EventType = "UndoApplied"
	EventWheelSpun          EventType = "WheelSpun"
	EventWheelGameStarted   EventType = "WheelGameStarted"
	EventWheelGameCancelled EventType = "WheelGameCancelled"
	EventWheelLotExcluded   EventType = "WheelLotExcluded"
	EventWheelSealed        EventType = "WheelSealed"
	EventPaidBidsRemoved    EventType = "PaidBidsRemoved"
	EventRolledBack         EventType = "RolledBack"       // M4 (m4-design §4.5)
	EventRollbackReverted   EventType = "RollbackReverted" // undo of a RolledBack (m4-design §4.4)
	EventCheckStarted       EventType = "CheckStarted"     // M6 (m6-design §7)
	EventBidChecked         EventType = "BidChecked"
	EventCheckChanged       EventType = "CheckChanged"
)

// IsFinal reports whether events of type t are final: they cannot be undone and block undo
// and rollback across them (ADR-0004).
func IsFinal(t EventType) bool { return t == EventAuctionEnded }

// EntityKind is the kind of thing an event touches; undo uses touches to find dependents and
// the engine uses them to compute ops (m1-design §6.4).
type EntityKind string

const (
	EntityLot     EntityKind = "lot"
	EntityBid     EntityKind = "bid"
	EntityTimer   EntityKind = "timer"
	EntityAuction EntityKind = "auction"
	EntityWheel   EntityKind = "wheel" // the auction wheel's latest spin (Auction.Spin)
	EntityCheck   EntityKind = "check" // the AI check of a payment, by inbox id (M6)
)

// EntityRef identifies one touched entity. The timer and the auction itself have an empty
// ID (an event log belongs to exactly one auction).
type EntityRef struct {
	Kind EntityKind `json:"kind"`
	ID   string     `json:"id"`
}

// String is the stored form: "lot:<id>", "bid:<id>", "timer:", "auction:", "wheel:".
func (r EntityRef) String() string { return string(r.Kind) + ":" + r.ID }

var (
	timerRef   = EntityRef{EntityTimer, ""}
	auctionRef = EntityRef{EntityAuction, ""}
	wheelRef   = EntityRef{EntityWheel, ""}
)

func lotRef(id string) EntityRef { return EntityRef{EntityLot, id} }
func bidRef(id string) EntityRef { return EntityRef{EntityBid, id} }

// Payload is the event-specific part of an event. Payloads carry the before values needed
// to invert them (ADR-0004).
type Payload interface {
	EventType() EventType
	Touches() []EntityRef
}

// Event is one fact in an auction's append-only log. Events are never edited or deleted.
type Event struct {
	Seq       int64     `json:"seq"` // gap-free per auction, assigned by Decide
	Type      EventType `json:"type"`
	V         int       `json:"v"` // payload schema version; old versions are upcast on load
	At        time.Time `json:"at"`
	Actor     Actor     `json:"actor"`
	Payload   Payload   `json:"payload"`
	Causation int64     `json:"causation,omitempty"` // seq of the event that caused this one (undo)
}

// Touches is a shortcut for e.Payload.Touches().
func (e Event) Touches() []EntityRef {
	if e.Payload == nil {
		return nil // an event without payload (M0 review L18)
	}
	return e.Payload.Touches()
}

// --- payloads -------------------------------------------------------------------------

// AuctionCreated starts an auction (seq 1). Not undoable.
type AuctionCreated struct {
	ID         string    `json:"id"`
	StreamerID string    `json:"streamerId"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	TypeLabel  string    `json:"typeLabel"`
	CreatedAt  time.Time `json:"createdAt"`
	Timer      Timer     `json:"timer"`
}

// AuctionRenamed changes the auction's name.
type AuctionRenamed struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// AuctionType is an auction type with its display label ("" for built-ins).
type AuctionType struct {
	Type      string `json:"type"`
	TypeLabel string `json:"typeLabel"`
}

// AuctionTypeChanged changes the auction's type.
type AuctionTypeChanged struct {
	From AuctionType `json:"from"`
	To   AuctionType `json:"to"`
}

// LotAdded creates a lot. Index is its position in the table.
type LotAdded struct {
	Lot   Lot `json:"lot"`
	Index int `json:"index"`
}

// LotRenamed changes a lot's name.
type LotRenamed struct {
	LotID string `json:"lotId"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// LotDeleted removes a lot. Paid bids and queue entries are never lost: they move back to
// the end of the pending queue; other manual bids are discarded (m1-design §2.5). Lot holds
// the full lot as it was, so the deletion can be undone.
type LotDeleted struct {
	Lot             Lot      `json:"lot"`
	Index           int      `json:"index"`
	ReturnedBidIDs  []string `json:"returnedBidIds,omitempty"`  // moved to pending
	DiscardedBidIDs []string `json:"discardedBidIds,omitempty"` // manual amounts, dropped
	// PaidRemoved: the same command took the lot's paid bids out first (PaidBidsRemoved), so
	// the deletion cannot be undone (m3-design §2.3).
	PaidRemoved bool `json:"paidRemoved,omitempty"`
}

// LotRestored puts a deleted lot back at its old position with all its bids; returned bids
// are taken out of the pending queue again. Produced only by undo.
type LotRestored struct {
	Lot   Lot `json:"lot"`
	Index int `json:"index"`
}

// LotPinned pins or unpins a lot.
type LotPinned struct {
	LotID string `json:"lotId"`
	From  bool   `json:"from"`
	To    bool   `json:"to"`
}

// LotLockChanged locks, re-locks or unlocks a lot (nil = unlocked).
type LotLockChanged struct {
	LotID  string `json:"lotId"`
	FromBP *int   `json:"fromBp"`
	ToBP   *int   `json:"toBp"`
}

// BidPlaced adds a bid record to a lot: appended, or inserted at Position when an undo puts
// a removed bid back where it was. Amount may be negative for a lot.setAmount correction.
type BidPlaced struct {
	LotID    string    `json:"lotId"`
	Bid      Bid       `json:"bid"`
	Position *int      `json:"position,omitempty"`
	Check    *BidCheck `json:"check,omitempty"` // of a bid put back
}

// BidRemoved deletes a bid record from a lot, or from the pending queue when LotID is "".
// Bid is the full record, for undo, and Check the AI result that leaves with it.
type BidRemoved struct {
	LotID string    `json:"lotId"`
	Bid   Bid       `json:"bid"`
	Index int       `json:"index"`
	Check *BidCheck `json:"check,omitempty"`
}

// BidQueued inserts a bid into the pending queue at Index.
type BidQueued struct {
	Bid   Bid `json:"bid"`
	Index int `json:"index"`
	// Checking: an AI check of the bid starts with this event (M6).
	Checking bool      `json:"checking,omitempty"`
	Check    *BidCheck `json:"check,omitempty"` // of a bid put back
}

// BidLocation is where a bid is: a lot, or the pending queue when LotID is "".
type BidLocation struct {
	LotID string `json:"lotId"`
	Index int    `json:"index"`
}

// BidMoved moves a bid between the pending queue and a lot (or between lots). From.Index is
// the position before the move; To.Index is the position in the target list after the bid
// was removed from its source.
type BidMoved struct {
	BidID        string      `json:"bidId"`
	From         BidLocation `json:"from"`
	To           BidLocation `json:"to"`
	PlacedByFrom string      `json:"placedByFrom"`
	PlacedByTo   string      `json:"placedByTo"`
}

// SplitPartBid is one part of a split bid: a new bid record in a lot.
type SplitPartBid struct {
	LotID string `json:"lotId"`
	Bid   Bid    `json:"bid"`
}

// BidSplit replaces a pending bid by parts appended to lots. The parts share the source's
// participant and SplitGroupID (= the message lookup key).
type BidSplit struct {
	Source      Bid            `json:"source"`
	SourceIndex int            `json:"sourceIndex"`
	Parts       []SplitPartBid `json:"parts"`
}

// SplitReverted undoes a BidSplit: parts are removed and the source returns to the queue.
// Produced only by undo.
type SplitReverted BidSplit

// MergeSource is a source lot of a merge as it was, at its index before the merge.
type MergeSource struct {
	Lot   Lot `json:"lot"`
	Index int `json:"index"`
}

// LotsMerged removes the source lots and appends their bids, in source order, to the
// target. Sources are ascending by index.
type LotsMerged struct {
	TargetLotID string        `json:"targetLotId"`
	Sources     []MergeSource `json:"sources"`
	MovedBidIDs []string      `json:"movedBidIds"`
}

// MergeReverted undoes a LotsMerged. Produced only by undo.
type MergeReverted LotsMerged

// LotsReplaced removes lots (clear, load with replace) and/or appends lots (load, import,
// undo). Bids of removed lots that return to the queue go to its end; bids of added lots
// that are pending are taken out of the queue.
type LotsReplaced struct {
	Reason          ReplaceReason `json:"reason"`
	Removed         []Lot         `json:"removed"`
	ReturnedBidIDs  []string      `json:"returnedBidIds,omitempty"`
	DiscardedBidIDs []string      `json:"discardedBidIds,omitempty"`
	Added           []Lot         `json:"added"`
	// PaidRemoved: the same command took paid bids out first (PaidBidsRemoved), so the
	// replacement cannot be undone (m3-design §2.3).
	PaidRemoved bool `json:"paidRemoved,omitempty"`
}

// TimerReason says why the timer changed.
type TimerReason string

const (
	TimerReasonStart  TimerReason = "start"
	TimerReasonPause  TimerReason = "pause"
	TimerReasonReset  TimerReason = "reset"
	TimerReasonAdd    TimerReason = "add"
	TimerReasonSet    TimerReason = "set"
	TimerReasonExtend TimerReason = "extend"
	TimerReasonUndo   TimerReason = "undo"
)

// TimerChanged replaces the timer. Decide computes the full To value; Apply assigns it.
type TimerChanged struct {
	Reason TimerReason `json:"reason"`
	From   Timer       `json:"from"`
	To     Timer       `json:"to"`
}

// TimerEnded records that a running timer reached its deadline (system actor). Not
// undoable, not final.
type TimerEnded struct {
	EndsAt time.Time `json:"endsAt"`
	From   Timer     `json:"from"`
	To     Timer     `json:"to"`
}

// AuctionEnded ends the auction (final).
type AuctionEnded struct {
	Winner    Winner `json:"winner"`
	TimerFrom Timer  `json:"timerFrom"`
	TimerTo   Timer  `json:"timerTo"`
}

// UndoApplied marks events as undone. The inverse changes are the events right before it
// whose Causation points at a target.
type UndoApplied struct {
	Targets []int64 `json:"targets"`
}

// WheelSpun records a spin of the auction wheel: the slots it was drawn on, the ticket, the
// duration and where it stops (m2-design §2.2). Spin.Seq is 0 in the payload; Apply sets it
// to the event's seq. Not undoable, not final: it touches only the wheel, so it never blocks
// undo of lot changes, and a re-spin replaces it (ADR-0004, revised for M2).
//
// With Spin.Game set it is a round of the running game, else it ends a finished one. Next is
// the seal of the spin after a verifiable one.
type WheelSpun struct {
	Spin   Spin  `json:"spin"`
	Battle bool  `json:"battle,omitempty"` // a round of a battle: the slot hit stays in (for the log)
	Next   *Seal `json:"next,omitempty"`
}

// WheelGameStarted starts a wheel game (m7-wheels-design §3); like every wheel event it
// touches only the wheel and cannot be undone. Next is the seal after the one the game uses.
type WheelGameStarted struct {
	Game Game  `json:"game"`
	Next *Seal `json:"next,omitempty"`
}

// WheelGameCancelled gives up the wheel game. Seal is what a verifiable game drew from.
type WheelGameCancelled struct {
	GameID string `json:"gameId"`
	Format Format `json:"format"`
	Seal   *Seal  `json:"seal,omitempty"`
}

// WheelLotExcluded takes a lot off the wheel or puts it back.
type WheelLotExcluded struct {
	LotID string `json:"lotId"`
	Out   bool   `json:"out"`
}

// WheelSealed holds the seal of the next verifiable spin.
type WheelSealed struct {
	Seal Seal `json:"seal"`
}

// PaidOutcome says why paid bids left the auction.
type PaidOutcome string

const (
	PaidOutcomeRefund PaidOutcome = "refund" // the streamer refunded them
	PaidOutcomeAccept PaidOutcome = "accept" // the streamer removed them without a refund
	PaidOutcomeTwitch PaidOutcome = "twitch" // canceled on the provider's side
)

// RemovedBid is one bid record taken out by PaidBidsRemoved: from a lot, or from the pending
// queue when LotID is "". Index is its position at removal, in removal order.
type RemovedBid struct {
	LotID string `json:"lotId"`
	Bid   Bid    `json:"bid"`
	Index int    `json:"index"`
}

// RemovedRedemption is every record of one redemption a PaidBidsRemoved took out.
type RemovedRedemption struct {
	InboxID string       `json:"inboxId"`
	Removed []RemovedBid `json:"removed"`
}

// PaidBidsRemoved takes whole redemptions out of the auction (I6). It is immediate and not
// undoable, but not final: it blocks nothing except the undo of earlier events of its bids.
type PaidBidsRemoved struct {
	Outcome     PaidOutcome         `json:"outcome"`
	Redemptions []RemovedRedemption `json:"redemptions"`
}

func (AuctionCreated) EventType() EventType     { return EventAuctionCreated }
func (AuctionRenamed) EventType() EventType     { return EventAuctionRenamed }
func (AuctionTypeChanged) EventType() EventType { return EventAuctionTypeChanged }
func (LotAdded) EventType() EventType           { return EventLotAdded }
func (LotRenamed) EventType() EventType         { return EventLotRenamed }
func (LotDeleted) EventType() EventType         { return EventLotDeleted }
func (LotRestored) EventType() EventType        { return EventLotRestored }
func (LotPinned) EventType() EventType          { return EventLotPinned }
func (LotLockChanged) EventType() EventType     { return EventLotLockChanged }
func (BidPlaced) EventType() EventType          { return EventBidPlaced }
func (BidRemoved) EventType() EventType         { return EventBidRemoved }
func (BidQueued) EventType() EventType          { return EventBidQueued }
func (BidMoved) EventType() EventType           { return EventBidMoved }
func (BidSplit) EventType() EventType           { return EventBidSplit }
func (SplitReverted) EventType() EventType      { return EventSplitReverted }
func (LotsMerged) EventType() EventType         { return EventLotsMerged }
func (MergeReverted) EventType() EventType      { return EventMergeReverted }
func (LotsReplaced) EventType() EventType       { return EventLotsReplaced }
func (TimerChanged) EventType() EventType       { return EventTimerChanged }
func (TimerEnded) EventType() EventType         { return EventTimerEnded }
func (AuctionEnded) EventType() EventType       { return EventAuctionEnded }
func (UndoApplied) EventType() EventType        { return EventUndoApplied }
func (WheelSpun) EventType() EventType          { return EventWheelSpun }
func (WheelGameStarted) EventType() EventType   { return EventWheelGameStarted }
func (WheelGameCancelled) EventType() EventType { return EventWheelGameCancelled }
func (WheelLotExcluded) EventType() EventType   { return EventWheelLotExcluded }
func (WheelSealed) EventType() EventType        { return EventWheelSealed }
func (PaidBidsRemoved) EventType() EventType    { return EventPaidBidsRemoved }

func (AuctionCreated) Touches() []EntityRef     { return []EntityRef{auctionRef, timerRef} }
func (AuctionRenamed) Touches() []EntityRef     { return []EntityRef{auctionRef} }
func (AuctionTypeChanged) Touches() []EntityRef { return []EntityRef{auctionRef} }
func (p LotAdded) Touches() []EntityRef         { return lotAndBids(nil, p.Lot) }
func (p LotRenamed) Touches() []EntityRef       { return []EntityRef{lotRef(p.LotID)} }
func (p LotDeleted) Touches() []EntityRef       { return lotAndBids(nil, p.Lot) }
func (p LotRestored) Touches() []EntityRef      { return lotAndBids(nil, p.Lot) }
func (p LotPinned) Touches() []EntityRef        { return []EntityRef{lotRef(p.LotID)} }
func (p LotLockChanged) Touches() []EntityRef   { return []EntityRef{lotRef(p.LotID)} }
func (p BidPlaced) Touches() []EntityRef {
	if p.Check != nil {
		return []EntityRef{lotRef(p.LotID), bidRef(p.Bid.ID), checkRef(p.Bid.CheckKey())}
	}
	return []EntityRef{lotRef(p.LotID), bidRef(p.Bid.ID)}
}
func (p BidRemoved) Touches() []EntityRef {
	refs := []EntityRef{bidRef(p.Bid.ID)}
	if p.LotID != "" {
		refs = []EntityRef{lotRef(p.LotID), bidRef(p.Bid.ID)}
	}
	if p.Check != nil {
		refs = append(refs, checkRef(p.Bid.CheckKey()))
	}
	return refs
}
func (p BidQueued) Touches() []EntityRef {
	if p.Checking || p.Check != nil {
		return []EntityRef{bidRef(p.Bid.ID), checkRef(p.Bid.CheckKey())}
	}
	return []EntityRef{bidRef(p.Bid.ID)}
}
func (p BidMoved) Touches() []EntityRef {
	refs := []EntityRef{bidRef(p.BidID)}
	if p.From.LotID != "" {
		refs = append(refs, lotRef(p.From.LotID))
	}
	if p.To.LotID != "" && p.To.LotID != p.From.LotID {
		refs = append(refs, lotRef(p.To.LotID))
	}
	return refs
}
func (p BidSplit) Touches() []EntityRef      { return splitTouches(p) }
func (p SplitReverted) Touches() []EntityRef { return splitTouches(BidSplit(p)) }
func (p LotsMerged) Touches() []EntityRef    { return mergeTouches(p) }
func (p MergeReverted) Touches() []EntityRef { return mergeTouches(LotsMerged(p)) }
func (p LotsReplaced) Touches() []EntityRef {
	var refs []EntityRef
	for _, l := range p.Removed {
		refs = lotAndBids(refs, l)
	}
	for _, l := range p.Added {
		refs = lotAndBids(refs, l)
	}
	return refs
}
func (TimerChanged) Touches() []EntityRef       { return []EntityRef{timerRef} }
func (TimerEnded) Touches() []EntityRef         { return []EntityRef{timerRef} }
func (AuctionEnded) Touches() []EntityRef       { return []EntityRef{auctionRef, timerRef} }
func (UndoApplied) Touches() []EntityRef        { return nil }
func (WheelSpun) Touches() []EntityRef          { return []EntityRef{wheelRef} }
func (WheelGameStarted) Touches() []EntityRef   { return []EntityRef{wheelRef} }
func (WheelGameCancelled) Touches() []EntityRef { return []EntityRef{wheelRef} }
func (WheelLotExcluded) Touches() []EntityRef   { return []EntityRef{wheelRef} }
func (WheelSealed) Touches() []EntityRef        { return []EntityRef{wheelRef} }
func (p PaidBidsRemoved) Touches() []EntityRef {
	var refs []EntityRef
	lots := map[string]bool{}
	for _, r := range p.Redemptions {
		for _, rb := range r.Removed {
			refs = append(refs, bidRef(rb.Bid.ID))
			if rb.LotID != "" && !lots[rb.LotID] {
				lots[rb.LotID] = true
				refs = append(refs, lotRef(rb.LotID))
			}
		}
	}
	return refs
}

func lotAndBids(refs []EntityRef, l Lot) []EntityRef {
	refs = append(refs, lotRef(l.ID))
	for _, b := range l.Bids {
		refs = append(refs, bidRef(b.ID))
	}
	return refs
}

func splitTouches(p BidSplit) []EntityRef {
	refs := []EntityRef{bidRef(p.Source.ID)}
	seen := map[string]bool{}
	for _, part := range p.Parts {
		refs = append(refs, bidRef(part.Bid.ID))
		if !seen[part.LotID] {
			seen[part.LotID] = true
			refs = append(refs, lotRef(part.LotID))
		}
	}
	return refs
}

func mergeTouches(p LotsMerged) []EntityRef {
	refs := []EntityRef{lotRef(p.TargetLotID)}
	for _, s := range p.Sources {
		refs = append(refs, lotRef(s.Lot.ID))
	}
	for _, id := range p.MovedBidIDs {
		refs = append(refs, bidRef(id))
	}
	return refs
}

// --- JSON -----------------------------------------------------------------------------

type payloadCodec struct {
	version int
	decode  func(json.RawMessage) (Payload, error)
}

func codec[T Payload](version int) payloadCodec {
	return payloadCodec{version: version, decode: func(raw json.RawMessage) (Payload, error) {
		var p T
		err := json.Unmarshal(raw, &p)
		return p, err
	}}
}

// payloadCodecs holds the current schema version and decoder of each payload type.
var payloadCodecs = map[EventType]payloadCodec{
	EventAuctionCreated:     codec[AuctionCreated](1),
	EventAuctionRenamed:     codec[AuctionRenamed](1),
	EventAuctionTypeChanged: codec[AuctionTypeChanged](1),
	EventLotAdded:           codec[LotAdded](1),
	EventLotRenamed:         codec[LotRenamed](1),
	EventLotDeleted:         codec[LotDeleted](1),
	EventLotRestored:        codec[LotRestored](1),
	EventLotPinned:          codec[LotPinned](1),
	EventLotLockChanged:     codec[LotLockChanged](1),
	EventBidPlaced:          codec[BidPlaced](1),
	EventBidRemoved:         codec[BidRemoved](1),
	EventBidQueued:          codec[BidQueued](1),
	EventBidMoved:           codec[BidMoved](1),
	EventBidSplit:           codec[BidSplit](1),
	EventSplitReverted:      codec[SplitReverted](1),
	EventLotsMerged:         codec[LotsMerged](1),
	EventMergeReverted:      codec[MergeReverted](1),
	EventLotsReplaced:       codec[LotsReplaced](1),
	EventTimerChanged:       codec[TimerChanged](1),
	EventTimerEnded:         codec[TimerEnded](1),
	EventAuctionEnded:       codec[AuctionEnded](1),
	EventUndoApplied:        codec[UndoApplied](1),
	EventWheelSpun:          codec[WheelSpun](1),
	EventWheelGameStarted:   codec[WheelGameStarted](1),
	EventWheelGameCancelled: codec[WheelGameCancelled](1),
	EventWheelLotExcluded:   codec[WheelLotExcluded](1),
	EventWheelSealed:        codec[WheelSealed](1),
	EventPaidBidsRemoved:    codec[PaidBidsRemoved](1),
	EventRolledBack:         codec[RolledBack](1),
	EventRollbackReverted:   codec[RollbackReverted](1),
	EventCheckStarted:       codec[CheckStarted](1),
	EventBidChecked:         codec[BidChecked](1),
	EventCheckChanged:       codec[CheckChanged](1),
}

func payloadVersion(t EventType) int { return payloadCodecs[t].version }

type eventJSON struct {
	Seq       int64           `json:"seq"`
	Type      EventType       `json:"type"`
	V         int             `json:"v"`
	At        time.Time       `json:"at"`
	Actor     Actor           `json:"actor"`
	Payload   json.RawMessage `json:"payload"`
	Causation int64           `json:"causation,omitempty"`
}

// UnmarshalJSON decodes an event and its typed payload. Unknown fields are ignored, so an
// older binary can read events written by a newer one during a deploy (ADR-0010).
func (e *Event) UnmarshalJSON(data []byte) error {
	var raw eventJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	c, ok := payloadCodecs[raw.Type]
	if !ok {
		return fmt.Errorf("auction: unknown event type %q", raw.Type)
	}
	if raw.V < 1 {
		return fmt.Errorf("auction: %s has invalid payload version %d", raw.Type, raw.V)
	}
	if raw.V > c.version {
		return fmt.Errorf("auction: %s v%d is newer than this binary understands (v%d)", raw.Type, raw.V, c.version)
	}
	if p := bytes.TrimSpace(raw.Payload); len(p) == 0 || bytes.Equal(p, []byte("null")) {
		return fmt.Errorf("auction: %s has no payload", raw.Type)
	}
	p, err := c.decode(raw.Payload)
	if err != nil {
		return fmt.Errorf("auction: decode %s payload: %w", raw.Type, err)
	}
	*e = Event{Seq: raw.Seq, Type: raw.Type, V: raw.V, At: raw.At, Actor: raw.Actor, Payload: p, Causation: raw.Causation}
	return nil
}
