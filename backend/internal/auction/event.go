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
	EventLotAdded    EventType = "LotAdded"
	EventLotRenamed  EventType = "LotRenamed"
	EventLotDeleted  EventType = "LotDeleted"
	EventLotRestored EventType = "LotRestored"
	EventBidPlaced   EventType = "BidPlaced"
	EventBidRemoved  EventType = "BidRemoved"
	EventUndoApplied EventType = "UndoApplied"
)

// EntityKind is the kind of thing an event touches; undo uses touches to find dependents.
type EntityKind string

const (
	EntityLot      EntityKind = "lot"
	EntityBid      EntityKind = "bid"
	EntityTimer    EntityKind = "timer"
	EntitySettings EntityKind = "settings"
)

// EntityRef identifies one touched entity.
type EntityRef struct {
	Kind EntityKind `json:"kind"`
	ID   string     `json:"id"`
}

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

// Touches is a shortcut for e.Payload.Touches(); nil for an event without payload.
func (e Event) Touches() []EntityRef {
	if e.Payload == nil {
		return nil
	}
	return e.Payload.Touches()
}

// --- payloads -------------------------------------------------------------------------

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

// LotDeleted removes a lot. Paid bids are never lost: bids that did not come from manual
// entry move back to the pending queue (SPEC "Bid data model", ADR-0004). Lot holds the
// full lot as it was, so the deletion can be undone.
type LotDeleted struct {
	Lot             Lot      `json:"lot"`
	Index           int      `json:"index"`
	ReturnedBidIDs  []string `json:"returnedBidIds,omitempty"`  // moved to pending
	DiscardedBidIDs []string `json:"discardedBidIds,omitempty"` // manual amounts, dropped
}

// LotRestored puts a deleted lot back at its old position with all its bids; returned bids
// are taken out of the pending queue again. Produced only by undo.
type LotRestored struct {
	Lot   Lot `json:"lot"`
	Index int `json:"index"`
}

// BidPlaced adds a bid record to a lot: appended, or inserted at Position when an undo puts
// a removed bid back where it was.
type BidPlaced struct {
	LotID    string `json:"lotId"`
	Bid      Bid    `json:"bid"`
	Position *int   `json:"position,omitempty"`
}

// BidRemoved deletes a bid record from a lot. Bid is the full record, for undo.
type BidRemoved struct {
	LotID string `json:"lotId"`
	Bid   Bid    `json:"bid"`
	Index int    `json:"index"`
}

// UndoApplied marks events as undone. The inverse changes are the events right before it
// whose Causation points at a target.
type UndoApplied struct {
	Targets []int64 `json:"targets"`
}

func (LotAdded) EventType() EventType    { return EventLotAdded }
func (LotRenamed) EventType() EventType  { return EventLotRenamed }
func (LotDeleted) EventType() EventType  { return EventLotDeleted }
func (LotRestored) EventType() EventType { return EventLotRestored }
func (BidPlaced) EventType() EventType   { return EventBidPlaced }
func (BidRemoved) EventType() EventType  { return EventBidRemoved }
func (UndoApplied) EventType() EventType { return EventUndoApplied }

func (p LotAdded) Touches() []EntityRef   { return lotAndBids(p.Lot) }
func (p LotRenamed) Touches() []EntityRef { return []EntityRef{{EntityLot, p.LotID}} }
func (p LotDeleted) Touches() []EntityRef { return lotAndBids(p.Lot) }
func (p LotRestored) Touches() []EntityRef {
	return lotAndBids(p.Lot)
}
func (p BidPlaced) Touches() []EntityRef {
	return []EntityRef{{EntityLot, p.LotID}, {EntityBid, p.Bid.ID}}
}
func (p BidRemoved) Touches() []EntityRef {
	return []EntityRef{{EntityLot, p.LotID}, {EntityBid, p.Bid.ID}}
}
func (UndoApplied) Touches() []EntityRef { return nil }

func lotAndBids(l Lot) []EntityRef {
	refs := make([]EntityRef, 0, 1+len(l.Bids))
	refs = append(refs, EntityRef{EntityLot, l.ID})
	for _, b := range l.Bids {
		refs = append(refs, EntityRef{EntityBid, b.ID})
	}
	return refs
}

// --- JSON -----------------------------------------------------------------------------

// payloadVersion is the current schema version of each payload type.
var payloadVersion = map[EventType]int{
	EventLotAdded: 1, EventLotRenamed: 1, EventLotDeleted: 1, EventLotRestored: 1,
	EventBidPlaced: 1, EventBidRemoved: 1, EventUndoApplied: 1,
}

func newPayload(t EventType) (Payload, error) {
	switch t {
	case EventLotAdded:
		return &LotAdded{}, nil
	case EventLotRenamed:
		return &LotRenamed{}, nil
	case EventLotDeleted:
		return &LotDeleted{}, nil
	case EventLotRestored:
		return &LotRestored{}, nil
	case EventBidPlaced:
		return &BidPlaced{}, nil
	case EventBidRemoved:
		return &BidRemoved{}, nil
	case EventUndoApplied:
		return &UndoApplied{}, nil
	}
	return nil, fmt.Errorf("auction: unknown event type %q", t)
}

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
	p, err := newPayload(raw.Type)
	if err != nil {
		return err
	}
	if raw.V < 1 {
		return fmt.Errorf("auction: %s has invalid payload version %d", raw.Type, raw.V)
	}
	if raw.V > payloadVersion[raw.Type] {
		return fmt.Errorf("auction: %s v%d is newer than this binary understands (v%d)", raw.Type, raw.V, payloadVersion[raw.Type])
	}
	if p := bytes.TrimSpace(raw.Payload); len(p) == 0 || bytes.Equal(p, []byte("null")) {
		return fmt.Errorf("auction: %s has no payload", raw.Type)
	}
	if err := json.Unmarshal(raw.Payload, p); err != nil {
		return fmt.Errorf("auction: decode %s payload: %w", raw.Type, err)
	}
	*e = Event{Seq: raw.Seq, Type: raw.Type, V: raw.V, At: raw.At, Actor: raw.Actor, Payload: deref(p), Causation: raw.Causation}
	return nil
}

// deref turns the *T used for decoding back into the T value the rest of the package uses.
func deref(p Payload) Payload {
	switch v := p.(type) {
	case *LotAdded:
		return *v
	case *LotRenamed:
		return *v
	case *LotDeleted:
		return *v
	case *LotRestored:
		return *v
	case *BidPlaced:
		return *v
	case *BidRemoved:
		return *v
	case *UndoApplied:
		return *v
	}
	return p
}
