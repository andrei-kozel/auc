package auction

import (
	"encoding/json"
	"slices"
	"time"
)

// The event log's "before → after" (M4-04) comes from the domain, so the engine and the HTTP
// layer never switch on event types (R4). m4-design §4.2.

// Change is one before → after of an event, for the log. Values are small JSON values. People
// appear only as ids (actor and participant ids); the HTTP layer joins their names at read
// time (P4). Lot and auction names are part of the auction and appear as values. A bid's
// amount is Field "amount" on Entity "bid", so the DTO layer can mask it.
type Change struct {
	Entity string          `json:"entity"`         // lot | bid | timer | auction | wheel | event
	ID     string          `json:"id,omitempty"`   // lot or bid id
	Field  string          `json:"field"`          // name | pinned | lock | amount | place | added | removed | state | type | outcome …
	From   json.RawMessage `json:"from,omitempty"` // small JSON value
	To     json.RawMessage `json:"to,omitempty"`
}

// Change.Entity values.
const (
	ChangeEntityLot     = "lot"
	ChangeEntityBid     = "bid"
	ChangeEntityTimer   = "timer"
	ChangeEntityAuction = "auction"
	ChangeEntityWheel   = "wheel"
	ChangeEntityEvent   = "event" // undo, and "more"
)

// Change.Field values. The value shapes are listed per field.
const (
	ChangeFieldName        = "name"        // lot, auction: string → string
	ChangeFieldPinned      = "pinned"      // lot: bool → bool
	ChangeFieldLock        = "lock"        // lot: basis points or null → basis points or null
	ChangeFieldAdded       = "added"       // lot: to ChangeLot; bid: to ChangeBid
	ChangeFieldRemoved     = "removed"     // lot: from ChangeLot; bid: from ChangeBid
	ChangeFieldAmount      = "amount"      // bid: number (from when removed, to when added); masked without View amounts
	ChangeFieldPlace       = "place"       // bid: lot id or null (the queue) → lot id or null
	ChangeFieldMerged      = "merged"      // lot (the target): from the source lot ids, to the number of bids moved
	ChangeFieldUnmerged    = "unmerged"    // lot (the target): to the source lot ids that are back
	ChangeFieldReplace     = "replace"     // auction: to the ReplaceReason (clear | load | import | undo)
	ChangeFieldReturned    = "returned"    // bid (no id): to the number of bids sent back to the queue
	ChangeFieldDropped     = "dropped"     // bid (no id): to the number of manual bids discarded
	ChangeFieldState       = "state"       // timer: ChangeTimer → ChangeTimer; auction: "live" → "ended"
	ChangeFieldReason      = "reason"      // timer: to the TimerReason
	ChangeFieldType        = "type"        // auction: AuctionType → AuctionType
	ChangeFieldWinner      = "winner"      // auction: to ChangeWinner
	ChangeFieldKnockedOut  = "knockedOut"  // wheel: to the lot id a dropout round took out
	ChangeFieldDuel        = "duel"        // wheel: to the lot id that won a battle round
	ChangeFieldGame        = "game"        // wheel: to the format of a started game, from it when given up
	ChangeFieldOnWheel     = "onWheel"     // wheel, id = the lot: taken off (to false) or put back
	ChangeFieldSeal        = "seal"        // wheel: to the ticket id of the next verifiable spin
	ChangeFieldOutcome     = "outcome"     // wheel: to the winning lot id; bid (no id): to the PaidOutcome
	ChangeFieldUndone      = "undone"      // event: to the seqs undone
	ChangeFieldRolledBack  = "rolledBack"  // event: to the seq rolled back to; from it when that rollback is undone
	ChangeFieldRequeued    = "requeued"    // bid (no id): to the number of paid redemptions a rollback sent to the queue
	ChangeFieldKeptRemoved = "keptRemoved" // bid (no id): to the number of paid redemptions a rollback left removed
	ChangeFieldCheck       = "check"       // bid (its inbox id): ChangeCheck or null → ChangeCheck or null
	ChangeFieldAutoRefund  = "autoRefund"  // bid (no id): to true, refunded by the streamer's AI setting
	ChangeFieldMore        = "more"        // event: to the number of changes left out
)

// ChangeLot is the value of a lot's added and removed changes.
type ChangeLot struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	Total  int64  `json:"total"`
	Bids   int    `json:"bids"`
}

// ChangeBid is the value of a bid's added and removed changes; the amount is a separate
// change. Lot is null for the queue.
type ChangeBid struct {
	Lot         *string `json:"lot" tstype:"string | null,required"`
	Participant string  `json:"participant"`
	Source      Source  `json:"source" tstype:"string"` // manual | twitch | …
}

// ChangeCheck is the value of a bid's check change: an AI result, or a person's score (Person).
type ChangeCheck struct {
	State  CheckState  `json:"state" tstype:"'checking' | 'done' | 'unavailable'"`
	Reason CheckReason `json:"reason,omitempty" tstype:"string"`
	Route  CheckRoute  `json:"route,omitempty" tstype:"'add' | 'review' | 'rejected' | 'links'"`
	Score  int         `json:"score,omitempty"`
	Person bool        `json:"person,omitempty"`
	Title  string      `json:"title,omitempty"`
}

// ChangeTimer is the value of the timer's state change. RemainingMs is what the timer showed
// at the event: for a running timer, the time left until its deadline.
type ChangeTimer struct {
	State       TimerState `json:"state" tstype:"'stopped' | 'running' | 'paused'"`
	RemainingMs int64      `json:"remainingMs"`
}

// ChangeWinner is the value of an ended auction's winner change; Lot is empty for none.
type ChangeWinner struct {
	Lot    string    `json:"lot,omitempty"`
	Method EndMethod `json:"method" tstype:"'topBid' | 'wheel' | 'dropout' | 'battle' | 'none'"`
	Total  int64     `json:"total"`
}

// Category groups event types for the log's filter.
type Category string

const (
	CategoryLots     Category = "lots"
	CategoryBids     Category = "bids"
	CategoryQueue    Category = "queue"
	CategoryTimer    Category = "timer"
	CategoryWheel    Category = "wheel"
	CategorySettings Category = "settings"
	CategoryPaid     Category = "paid"
	CategoryUndo     Category = "undo"
	CategoryRollback Category = "rollback"
	CategorySystem   Category = "system"
)

// MaxDescribedChanges bounds Describe: past it, one {field: "more"} says how many were left
// out.
const MaxDescribedChanges = 50

var categories = map[EventType]Category{
	EventAuctionCreated:     CategorySystem,
	EventAuctionRenamed:     CategorySettings,
	EventAuctionTypeChanged: CategorySettings,
	EventLotAdded:           CategoryLots,
	EventLotRenamed:         CategoryLots,
	EventLotDeleted:         CategoryLots,
	EventLotRestored:        CategoryLots,
	EventLotPinned:          CategoryLots,
	EventLotLockChanged:     CategoryLots,
	EventLotsMerged:         CategoryLots,
	EventMergeReverted:      CategoryLots,
	EventLotsReplaced:       CategoryLots,
	EventBidPlaced:          CategoryBids,
	EventBidRemoved:         CategoryBids,
	EventBidMoved:           CategoryBids,
	EventBidSplit:           CategoryBids,
	EventSplitReverted:      CategoryBids,
	EventBidQueued:          CategoryQueue,
	EventTimerChanged:       CategoryTimer,
	EventTimerEnded:         CategoryTimer,
	EventWheelSpun:          CategoryWheel,
	EventWheelGameStarted:   CategoryWheel,
	EventWheelGameCancelled: CategoryWheel,
	EventWheelLotExcluded:   CategoryWheel,
	EventWheelSealed:        CategoryWheel,
	EventAuctionEnded:       CategorySystem,
	EventPaidBidsRemoved:    CategoryPaid,
	EventUndoApplied:        CategoryUndo,
	EventRolledBack:         CategoryRollback,
	EventRollbackReverted:   CategoryRollback,
	EventCheckStarted:       CategoryQueue,
	EventBidChecked:         CategoryQueue,
	EventCheckChanged:       CategoryQueue,
}

// CategoryOf returns the log category of an event type, or "" for an unknown type.
func CategoryOf(t EventType) Category { return categories[t] }

// ParseCategory reports whether c is a category.
func ParseCategory(c string) (Category, bool) {
	switch cat := Category(c); cat {
	case CategoryLots, CategoryBids, CategoryQueue, CategoryTimer, CategoryWheel, CategorySettings,
		CategoryPaid, CategoryUndo, CategoryRollback, CategorySystem:
		return cat, true
	}
	return "", false
}

// TypesIn returns the event types of the given categories, sorted.
func TypesIn(cats []Category) []EventType {
	var out []EventType
	for t, c := range categories {
		if slices.Contains(cats, c) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// Undoable is the log's static hint that e can be undone: it is invertible and not itself an
// inverse (Causation == 0). Whether an undo succeeds is decided when it is sent (dependents,
// permissions, later final events). m4-design §4.2.
func Undoable(e Event) bool {
	if e.Causation != 0 {
		return false
	}
	_, err := Invert(e)
	return err == nil
}

// CommandTargets returns the seqs "undo this action" sends for the events of one command:
// all of them except an auto-extend TimerChanged{extend} (PD-24), which the undo of the bid
// that caused it leaves alone, and except events that are not Undoable. The latter is a paid
// bid's arrival in the integration's command that also auto-placed it: undoing that action
// sends the bid back to the queue (m4-design §4.3 "As built (PR 9)"). Nothing is left when no
// event of the command can be undone.
func CommandTargets(events []Event) []int64 {
	out := make([]int64, 0, len(events))
	for _, e := range events {
		if p, ok := e.Payload.(TimerChanged); ok && p.Reason == TimerReasonExtend {
			continue
		}
		if !Undoable(e) {
			continue
		}
		out = append(out, e.Seq)
	}
	return out
}

// LotLabelEventTypes are the event types from which LotsIn can resolve a lot's number and name.
var LotLabelEventTypes = []string{
	string(EventLotAdded),
	string(EventLotDeleted),
	string(EventLotRestored),
	string(EventLotsMerged),
	string(EventMergeReverted),
	string(EventLotsReplaced),
}

// LotIDsIn returns the lot ids referenced by e (for resolving historical lot labels when a
// filtered log page excludes the event that created or deleted a lot).
func LotIDsIn(e Event) []string {
	var out []string
	for _, ref := range e.Touches() {
		if ref.Kind == "lot" && ref.ID != "" {
			out = append(out, ref.ID)
		}
	}
	switch p := e.Payload.(type) {
	case WheelLotExcluded:
		out = append(out, p.LotID)
	case WheelSpun:
		if i := p.Spin.WinnerIndex; i >= 0 && i < len(p.Spin.Slots) && p.Spin.Slots[i].Key != "" {
			out = append(out, p.Spin.Slots[i].Key)
		}
	case AuctionEnded:
		if p.Winner.LotID != "" {
			out = append(out, p.Winner.LotID)
		}
	}
	return out
}

// LotsIn returns the lots an event carries in full (added, deleted, restored, merged or
// replaced lots), for the log's lot names when a lot is no longer in the state.
func LotsIn(e Event) []Lot {
	switch p := e.Payload.(type) {
	case LotAdded:
		return []Lot{p.Lot}
	case LotDeleted:
		return []Lot{p.Lot}
	case LotRestored:
		return []Lot{p.Lot}
	case LotsMerged:
		return mergeLots(p)
	case MergeReverted:
		return mergeLots(LotsMerged(p))
	case LotsReplaced:
		return append(slices.Clone(p.Removed), p.Added...)
	}
	return nil
}

func mergeLots(p LotsMerged) []Lot {
	out := make([]Lot, len(p.Sources))
	for i, s := range p.Sources {
		out[i] = s.Lot
	}
	return out
}

// Describe returns the changes e made, for the log: at most MaxDescribedChanges, then one
// {entity: "event", field: "more", to: n}. An unknown payload describes as no changes.
func Describe(e Event) []Change {
	var d describer
	switch p := e.Payload.(type) {
	case AuctionCreated:
		d.add(ChangeEntityAuction, "", ChangeFieldName, nil, p.Name)
		d.add(ChangeEntityAuction, "", ChangeFieldType, nil, AuctionType{Type: p.Type, TypeLabel: p.TypeLabel})
	case AuctionRenamed:
		d.add(ChangeEntityAuction, "", ChangeFieldName, p.From, p.To)
	case AuctionTypeChanged:
		d.add(ChangeEntityAuction, "", ChangeFieldType, p.From, p.To)
	case LotAdded:
		d.lotAdded(p.Lot)
	case LotRestored:
		d.lotAdded(p.Lot)
	case LotRenamed:
		d.add(ChangeEntityLot, p.LotID, ChangeFieldName, p.From, p.To)
	case LotDeleted:
		d.lotRemoved(p.Lot)
		d.lotBidsLeft(p.Lot, p.ReturnedBidIDs, p.DiscardedBidIDs)
	case LotPinned:
		d.add(ChangeEntityLot, p.LotID, ChangeFieldPinned, p.From, p.To)
	case LotLockChanged:
		d.add(ChangeEntityLot, p.LotID, ChangeFieldLock, p.FromBP, p.ToBP)
	case BidPlaced:
		d.bidAdded(p.LotID, p.Bid)
	case BidQueued:
		d.bidAdded("", p.Bid)
	case BidRemoved:
		d.bidRemoved(p.LotID, p.Bid)
	case BidMoved:
		d.add(ChangeEntityBid, p.BidID, ChangeFieldPlace, place(p.From.LotID), place(p.To.LotID))
	case BidSplit:
		d.split(p, false)
	case SplitReverted:
		d.split(BidSplit(p), true)
	case LotsMerged:
		ids := make([]string, len(p.Sources))
		for i, s := range p.Sources {
			ids[i] = s.Lot.ID
		}
		d.add(ChangeEntityLot, p.TargetLotID, ChangeFieldMerged, ids, len(p.MovedBidIDs))
		for _, s := range p.Sources {
			d.lotRemoved(s.Lot)
		}
	case MergeReverted:
		ids := make([]string, len(p.Sources))
		for i, s := range p.Sources {
			ids[i] = s.Lot.ID
		}
		d.add(ChangeEntityLot, p.TargetLotID, ChangeFieldUnmerged, nil, ids)
		for _, s := range p.Sources {
			d.lotAdded(s.Lot)
		}
	case LotsReplaced:
		d.add(ChangeEntityAuction, "", ChangeFieldReplace, nil, p.Reason)
		if n := len(p.ReturnedBidIDs); n > 0 {
			d.add(ChangeEntityBid, "", ChangeFieldReturned, nil, n)
		}
		if n := len(p.DiscardedBidIDs); n > 0 {
			d.add(ChangeEntityBid, "", ChangeFieldDropped, nil, n)
		}
		for _, l := range p.Removed {
			d.lotRemoved(l)
		}
		for _, l := range p.Added {
			d.lotHeader(ChangeFieldAdded, l)
		}
	case TimerChanged:
		d.add(ChangeEntityTimer, "", ChangeFieldReason, nil, p.Reason)
		d.add(ChangeEntityTimer, "", ChangeFieldState, timerAt(p.From, e.At), timerAt(p.To, e.At))
	case TimerEnded:
		d.add(ChangeEntityTimer, "", ChangeFieldState, timerAt(p.From, e.At), timerAt(p.To, e.At))
	case AuctionEnded:
		d.add(ChangeEntityAuction, "", ChangeFieldState, StatusLive, StatusEnded)
		d.add(ChangeEntityAuction, "", ChangeFieldWinner, nil,
			ChangeWinner{Lot: p.Winner.LotID, Method: p.Winner.Method, Total: p.Winner.Total})
	case UndoApplied:
		d.add(ChangeEntityEvent, "", ChangeFieldUndone, nil, p.Targets)
	case WheelSpun:
		winner := ""
		if i := p.Spin.WinnerIndex; i >= 0 && i < len(p.Spin.Slots) {
			winner = p.Spin.Slots[i].Key
		}
		field := ChangeFieldOutcome
		switch {
		case p.Spin.Game == "":
		case p.Battle:
			field = ChangeFieldDuel
		default:
			field = ChangeFieldKnockedOut
		}
		d.add(ChangeEntityWheel, "", field, nil, winner)
	case WheelGameStarted:
		d.add(ChangeEntityWheel, "", ChangeFieldGame, nil, p.Game.Format)
	case WheelGameCancelled:
		d.add(ChangeEntityWheel, "", ChangeFieldGame, p.Format, nil)
	case WheelLotExcluded:
		d.add(ChangeEntityWheel, p.LotID, ChangeFieldOnWheel, p.Out, !p.Out)
	case WheelSealed:
		d.add(ChangeEntityWheel, "", ChangeFieldSeal, nil, p.Seal.ID)
	case PaidBidsRemoved:
		d.add(ChangeEntityBid, "", ChangeFieldOutcome, nil, p.Outcome)
		for _, r := range p.Redemptions {
			for _, rb := range r.Removed {
				d.bidRemoved(rb.LotID, rb.Bid)
			}
		}
	case RolledBack:
		d.add(ChangeEntityEvent, "", ChangeFieldRolledBack, nil, p.ToSeq)
		if n := len(p.Requeued); n > 0 {
			d.add(ChangeEntityBid, "", ChangeFieldRequeued, nil, n)
		}
		if n := len(p.KeptRemoved); n > 0 {
			d.add(ChangeEntityBid, "", ChangeFieldKeptRemoved, nil, n)
		}
		d.rollback(p)
	case CheckStarted:
		to := ChangeCheck{State: CheckRunning}
		if p.Item != nil {
			to.Title = p.Item.Title
		}
		d.add(ChangeEntityBid, p.InboxID, ChangeFieldCheck, describeCheck(p.From), to)
	case BidChecked:
		d.add(ChangeEntityBid, p.InboxID, ChangeFieldCheck, nil, describeCheck(&p.Check))
		if p.RefundVersion > 0 {
			d.add(ChangeEntityBid, "", ChangeFieldAutoRefund, nil, true)
		}
	case CheckChanged:
		d.add(ChangeEntityBid, p.InboxID, ChangeFieldCheck, describeCheck(p.From), describeCheck(p.To))
	case RollbackReverted:
		d.add(ChangeEntityEvent, "", ChangeFieldRolledBack, p.ToSeq, nil)
		d.rollback(RolledBack(p).reversed())
	}
	return d.done()
}

// describer collects changes up to the bound and counts the rest.
type describer struct {
	out  []Change
	more int
}

func (d *describer) add(entity, id, field string, from, to any) {
	if len(d.out) >= MaxDescribedChanges {
		d.more++
		return
	}
	d.out = append(d.out, Change{Entity: entity, ID: id, Field: field, From: value(from), To: value(to)})
}

func (d *describer) done() []Change {
	if d.out == nil {
		d.out = []Change{}
	}
	if d.more > 0 {
		d.out = append(d.out, Change{Entity: ChangeEntityEvent, Field: ChangeFieldMore, To: value(d.more)})
	}
	return d.out
}

func (d *describer) lotHeader(field string, l Lot) {
	v := ChangeLot{Number: l.Number, Name: l.Name, Total: l.Total, Bids: len(l.Bids)}
	if field == ChangeFieldAdded {
		d.add(ChangeEntityLot, l.ID, field, nil, v)
	} else {
		d.add(ChangeEntityLot, l.ID, field, v, nil)
	}
}

// lotAdded is a lot with the bids it brings.
func (d *describer) lotAdded(l Lot) {
	d.lotHeader(ChangeFieldAdded, l)
	for _, b := range l.Bids {
		d.bidAdded(l.ID, b)
	}
}

func (d *describer) lotRemoved(l Lot) { d.lotHeader(ChangeFieldRemoved, l) }

// lotBidsLeft says where a deleted lot's bids went: back to the queue, or discarded.
func (d *describer) lotBidsLeft(l Lot, returned, discarded []string) {
	for _, b := range l.Bids {
		switch {
		case slices.Contains(returned, b.ID):
			d.add(ChangeEntityBid, b.ID, ChangeFieldPlace, place(l.ID), place(""))
		case slices.Contains(discarded, b.ID):
			d.bidRemoved(l.ID, b)
		}
	}
}

func (d *describer) bidAdded(lotID string, b Bid) {
	d.add(ChangeEntityBid, b.ID, ChangeFieldAdded, nil, bidValue(lotID, b))
	d.add(ChangeEntityBid, b.ID, ChangeFieldAmount, nil, b.Amount)
}

func (d *describer) bidRemoved(lotID string, b Bid) {
	d.add(ChangeEntityBid, b.ID, ChangeFieldRemoved, bidValue(lotID, b), nil)
	d.add(ChangeEntityBid, b.ID, ChangeFieldAmount, b.Amount, nil)
}

// rollback describes the diff of a rollback (or of its undo, reversed): the name and type,
// lots that leave or enter (headers only: their bids go with them), lots that change, and
// bids that move, enter or leave otherwise.
func (d *describer) rollback(p RolledBack) {
	if m := p.Meta; m != nil {
		if m.From.Name != m.To.Name {
			d.add(ChangeEntityAuction, "", ChangeFieldName, m.From.Name, m.To.Name)
		}
		if m.From.Type != m.To.Type || m.From.TypeLabel != m.To.TypeLabel {
			d.add(ChangeEntityAuction, "", ChangeFieldType,
				AuctionType{Type: m.From.Type, TypeLabel: m.From.TypeLabel}, AuctionType{Type: m.To.Type, TypeLabel: m.To.TypeLabel})
		}
	}
	before, after := map[string]Lot{}, map[string]Lot{}
	for _, l := range p.Removed {
		before[l.ID] = l
	}
	for _, l := range p.Added {
		after[l.ID] = l
	}
	for _, l := range p.Removed {
		if _, ok := after[l.ID]; !ok {
			d.lotRemoved(l)
		}
	}
	for _, l := range p.Added {
		b, ok := before[l.ID]
		if !ok {
			d.lotHeader(ChangeFieldAdded, l)
			continue
		}
		if b.Name != l.Name {
			d.add(ChangeEntityLot, l.ID, ChangeFieldName, b.Name, l.Name)
		}
		if b.Pinned != l.Pinned {
			d.add(ChangeEntityLot, l.ID, ChangeFieldPinned, b.Pinned, l.Pinned)
		}
		if !intPtrEqual(b.LockedBP, l.LockedBP) {
			d.add(ChangeEntityLot, l.ID, ChangeFieldLock, b.LockedBP, l.LockedBP)
		}
	}
	type at struct {
		lotID string // "" = the queue
		bid   Bid
		whole bool // the bid goes or comes with its whole lot
	}
	places := func(lots []Lot, other map[string]Lot, queue []Bid) (map[string]at, []string) {
		out := map[string]at{}
		var order []string
		for _, l := range lots {
			_, stays := other[l.ID]
			for _, b := range l.Bids {
				out[b.ID] = at{lotID: l.ID, bid: b, whole: !stays}
				order = append(order, b.ID)
			}
		}
		for _, b := range queue {
			out[b.ID] = at{bid: b}
			order = append(order, b.ID)
		}
		return out, order
	}
	var qFrom, qTo []Bid
	if p.Pending != nil {
		qFrom, qTo = p.Pending.From, p.Pending.To
	}
	from, fromOrder := places(p.Removed, after, qFrom)
	to, toOrder := places(p.Added, before, qTo)
	for _, id := range fromOrder {
		f := from[id]
		t, ok := to[id]
		switch {
		case !ok && !f.whole:
			d.bidRemoved(f.lotID, f.bid)
		case ok && f.lotID != t.lotID:
			d.add(ChangeEntityBid, id, ChangeFieldPlace, place(f.lotID), place(t.lotID))
		}
	}
	for _, id := range toOrder {
		if t := to[id]; !t.whole {
			if _, ok := from[id]; !ok {
				d.bidAdded(t.lotID, t.bid)
			}
		}
	}
}

// split is a queued bid replaced by parts in lots, or (reverted) the parts back to the bid.
func (d *describer) split(p BidSplit, reverted bool) {
	if reverted {
		for _, part := range p.Parts {
			d.bidRemoved(part.LotID, part.Bid)
		}
		d.bidAdded("", p.Source)
		return
	}
	d.bidRemoved("", p.Source)
	for _, part := range p.Parts {
		d.bidAdded(part.LotID, part.Bid)
	}
}

func bidValue(lotID string, b Bid) ChangeBid {
	return ChangeBid{Lot: place(lotID), Participant: b.ParticipantID, Source: b.Source}
}

// place is a bid's location as a change value: the lot id, or nil for the queue.
func place(lotID string) *string {
	if lotID == "" {
		return nil
	}
	return &lotID
}

func timerAt(t Timer, at time.Time) ChangeTimer {
	rem := t.RemainingMs
	if t.State == TimerRunning {
		rem = max(t.EndsAt.Sub(at).Milliseconds(), 0)
	}
	return ChangeTimer{State: t.State, RemainingMs: rem}
}

// value encodes a change value; nil stays absent. A nil pointer (a queue place, an unlocked
// lot) is JSON null, which is a value.
func value(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // change values are plain data
	}
	return raw
}
