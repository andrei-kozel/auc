package auction

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
)

// Command is a request to change an auction. DecideCommand validates it against the current
// state and turns it into events. Wire commands live in wire.go; the unexported ones below
// exist only as inverses (undo) or are built by the actor (expireTimer) and are never
// decodable.
type Command interface {
	permission() Permission
}

// AddLot with an amount also places a manual bid, so it needs Change amounts as well (M0
// review H7). Any non-zero amount asks for it: a negative one is rejected as invalid
// afterwards, but only for actors who could have sent a valid one.
func (c AddLot) permission() Permission {
	if c.Amount != 0 {
		return PermEditLots | PermChangeAmounts
	}
	return PermEditLots
}
func (RenameLot) permission() Permission        { return PermEditLots }
func (DeleteLot) permission() Permission        { return PermDelete }
func (AddCost) permission() Permission          { return PermChangeAmounts }
func (SetLotAmount) permission() Permission     { return PermChangeAmounts }
func (PinLot) permission() Permission           { return PermEditLots }
func (LockLot) permission() Permission          { return PermChangeAmounts }
func (MergeLots) permission() Permission        { return PermGroupLots }
func (ClearLots) permission() Permission        { return PermDelete }
func (RemoveBid) permission() Permission        { return PermDelete }
func (AddPendingBid) permission() Permission    { return PermChangeAmounts }
func (PlacePendingBid) permission() Permission  { return PermPlaceBids }
func (CreateLotFromBid) permission() Permission { return PermPlaceBids }

// SplitBid carries points per part and validates against the bid's amount, so it requires
// View amounts too: without it a moderator could probe a masked pending bid's exact amount.
func (SplitBid) permission() Permission         { return PermSplit | PermViewAmounts }
func (DeletePendingBid) permission() Permission { return PermDelete }
func (StartTimer) permission() Permission       { return PermTimer }
func (PauseTimer) permission() Permission       { return PermTimer }
func (ResetTimer) permission() Permission       { return PermTimer }
func (AddTime) permission() Permission          { return PermTimer }
func (SetTime) permission() Permission          { return PermTimer }
func (RenameAuction) permission() Permission    { return PermEditSettings }
func (SetAuctionType) permission() Permission   { return PermEditSettings }
func (EndAuction) permission() Permission       { return PermPickWinner }
func (WheelSpin) permission() Permission        { return PermPickWinner }
func (WheelConfirm) permission() Permission     { return PermPickWinner }
func (WheelStart) permission() Permission       { return PermPickWinner }
func (WheelCancel) permission() Permission      { return PermPickWinner }
func (WheelExclude) permission() Permission     { return PermPickWinner }
func (WheelSeal) permission() Permission        { return PermPickWinner }
func (Undo) permission() Permission             { return 0 } // checked per target by DecideUndo

// Rollback needs its own permission and Undo others: it reverts everyone's actions after
// ToSeq (PD-1, m4-design §3.1).
func (Rollback) permission() Permission { return PermRollback | PermUndoOthers }

func (c ReplaceLots) permission() Permission {
	if c.Mode == ReplaceModeAppend {
		return PermEditLots | PermChangeAmounts
	}
	return PermEditLots | PermChangeAmounts | PermDelete
}

// --- internal commands ------------------------------------------------------------------

// restoreLot is the inverse of LotDeleted.
type restoreLot struct {
	Lot      Lot
	Index    int
	Returned []string // bids that went to the queue and must be taken back from it
}

// placeBidAt is the inverse of a lot BidRemoved.
type placeBidAt struct {
	LotID string
	Bid   Bid
	Index int
	Check *BidCheck
}

// requeueBid is the inverse of a pending BidRemoved (queue.delete).
type requeueBid struct {
	Bid   Bid
	Index int
	Check *BidCheck
}

// removeQueued is the inverse of BidQueued.
type removeQueued struct {
	BidID string
}

// moveBid is the inverse of BidMoved: it moves the bid back to To and restores PlacedBy.
type moveBid struct {
	BidID    string
	To       BidLocation
	PlacedBy string
}

// restoreLock is the inverse of LotLockChanged: lot.lock re-validated, but a lock that no
// longer fits is a conflict (the state moved on), not an invalid request.
type restoreLock struct {
	LotID    string
	LockedBP *int
}

// unsplit is the inverse of BidSplit.
type unsplit struct{ Split BidSplit }

// unmerge is the inverse of LotsMerged.
type unmerge struct{ Merge LotsMerged }

// replaceLots is the inverse of LotsReplaced.
type replaceLots struct {
	RemoveIDs []string
	Add       []Lot
}

// restoreTimer is the inverse of TimerChanged.
type restoreTimer struct{ To Timer }

// expireTimer is built by the actor when its time.Timer fires (ExpireTimerCommand).
type expireTimer struct{}

func (restoreLot) permission() Permission   { return PermDelete }
func (placeBidAt) permission() Permission   { return PermChangeAmounts }
func (requeueBid) permission() Permission   { return PermDelete }
func (removeQueued) permission() Permission { return PermChangeAmounts }
func (moveBid) permission() Permission      { return PermPlaceBids }
func (unsplit) permission() Permission      { return PermSplit }
func (restoreLock) permission() Permission  { return PermChangeAmounts }
func (unmerge) permission() Permission      { return PermGroupLots }
func (replaceLots) permission() Permission  { return PermDelete }
func (restoreTimer) permission() Permission { return PermTimer }
func (expireTimer) permission() Permission  { return 0 } // system; nothing to check

// ExpireTimerCommand is the internal command the actor submits, as the system actor, when
// its deadline timer fires. It yields TimerEnded only if the timer is running and its
// EndsAt has passed; otherwise no events.
func ExpireTimerCommand() Command { return expireTimer{} }

// eventPermission is the permission of the command that produced an event of that type, for
// undoing your own event (ADR-0004: "Undoing your own events needs the permission of the
// original action"). Types missing here cannot be undone. Two types come from more than one
// command and are refined by undoPermission: LotAdded (lot.add or queue.createLot) and
// LotsReplaced (lots.clear or lots.replace in either mode). Undo-only events (LotRestored,
// SplitReverted, MergeReverted) are never targets and are not listed.
var eventPermission = map[EventType]Permission{
	EventLotAdded:           PermEditLots,
	EventLotRenamed:         PermEditLots,
	EventLotDeleted:         PermDelete,
	EventLotPinned:          PermEditLots,
	EventLotLockChanged:     PermChangeAmounts,
	EventBidPlaced:          PermChangeAmounts,
	EventBidRemoved:         PermDelete,
	EventBidQueued:          PermChangeAmounts,
	EventBidMoved:           PermPlaceBids,
	EventBidSplit:           PermSplit,
	EventLotsMerged:         PermGroupLots,
	EventLotsReplaced:       PermDelete,
	EventTimerChanged:       PermTimer,
	EventAuctionRenamed:     PermEditSettings,
	EventAuctionTypeChanged: PermEditSettings,
	EventRolledBack:         PermRollback, // m4-design §4.4, §4.6
	EventCheckStarted:       PermReviewAI,
	EventCheckChanged:       PermReviewAI,
}

// undoPermission is the permission of the action that produced e (ADR-0004). next is the
// event after e in the log, nil when e is the last one. ok is false for events that cannot
// be undone.
//
//   - LotAdded: queue.createLot (Place bids) when the same command moved a pending bid into
//     the new lot (next is that BidMoved); lot.add (Edit lots) otherwise. A lot.add's lot
//     cannot receive a queue.place in the same batch: its id is drawn by the server.
//   - LotsReplaced: lots.clear (Delete); lots.replace{replace} (Edit lots, Change amounts,
//     Delete) when it removed lots; lots.replace{append} (Edit lots, Change amounts)
//     otherwise. A replace into an empty table removes nothing and is undone like an append.
func undoPermission(e Event, next *Event) (Permission, bool) {
	need, ok := eventPermission[e.Type]
	if !ok {
		return 0, false
	}
	switch p := e.Payload.(type) {
	case LotAdded:
		if next != nil && createdFromBid(e, p, *next) {
			return CreateLotFromBid{}.permission(), true
		}
		return AddLot{}.permission(), true
	case LotsReplaced:
		switch {
		case p.Reason == ReplaceReasonClear:
			return ClearLots{}.permission(), true
		case len(p.Removed) > 0:
			return ReplaceLots{Mode: ReplaceModeReplace}.permission(), true
		default:
			return ReplaceLots{Mode: ReplaceModeAppend}.permission(), true
		}
	}
	return need, true
}

// createdFromBid reports whether next is the BidMoved of the queue.createLot that produced
// added: the next event of the same command (same actor and time, no causation) moving a
// pending bid to the new lot.
func createdFromBid(added Event, p LotAdded, next Event) bool {
	m, ok := next.Payload.(BidMoved)
	return ok && next.Seq == added.Seq+1 && next.Causation == 0 && next.Actor == added.Actor &&
		next.At.Equal(added.At) && m.From.LotID == "" && m.To.LotID == p.Lot.ID
}

// --- decoding ---------------------------------------------------------------------------

// wireCommand decodes one wire type and knows its Go type, so error messages can name the
// wire type instead of the Go one (M1 review L19).
type wireCommand struct {
	decode func(json.RawMessage) (Command, error)
	goType reflect.Type
}

func wireOf[T Command]() wireCommand {
	return wireCommand{decode: decodeAs[T], goType: reflect.TypeFor[T]()}
}

var decoders = map[string]wireCommand{
	CmdLotAdd:         wireOf[AddLot](),
	CmdLotRename:      wireOf[RenameLot](),
	CmdLotDelete:      wireOf[DeleteLot](),
	CmdLotAddCost:     wireOf[AddCost](),
	CmdLotSetAmount:   wireOf[SetLotAmount](),
	CmdLotPin:         wireOf[PinLot](),
	CmdLotLock:        wireOf[LockLot](),
	CmdLotMerge:       wireOf[MergeLots](),
	CmdLotsClear:      wireOf[ClearLots](),
	CmdLotsReplace:    wireOf[ReplaceLots](),
	CmdBidRemove:      wireOf[RemoveBid](),
	CmdQueueAdd:       wireOf[AddPendingBid](),
	CmdQueuePlace:     wireOf[PlacePendingBid](),
	CmdQueueCreateLot: wireOf[CreateLotFromBid](),
	CmdQueueSplit:     wireOf[SplitBid](),
	CmdQueueDelete:    wireOf[DeletePendingBid](),
	CmdTimerStart:     wireOf[StartTimer](),
	CmdTimerPause:     wireOf[PauseTimer](),
	CmdTimerReset:     wireOf[ResetTimer](),
	CmdTimerAdd:       wireOf[AddTime](),
	CmdTimerSet:       wireOf[SetTime](),
	CmdAuctionRename:  wireOf[RenameAuction](),
	CmdAuctionSetType: wireOf[SetAuctionType](),
	CmdAuctionEnd:     wireOf[EndAuction](),
	CmdUndo:           wireOf[Undo](),
	CmdWheelSpin:      wireOf[WheelSpin](),
	CmdWheelConfirm:   wireOf[WheelConfirm](),
	CmdWheelStart:     wireOf[WheelStart](),
	CmdWheelCancel:    wireOf[WheelCancel](),
	CmdWheelExclude:   wireOf[WheelExclude](),
	CmdWheelSeal:      wireOf[WheelSeal](),
	CmdRollback:       wireOf[Rollback](),
	CmdAIChoose:       wireOf[ChooseCheckItem](),
	CmdAIOverride:     wireOf[OverrideCheck](),
	CmdAIRecheck:      wireOf[RecheckBid](),
}

// wireNames maps a wire command's Go type to its wire type.
var wireNames = func() map[reflect.Type]string {
	out := make(map[reflect.Type]string, len(decoders))
	for name, w := range decoders {
		out[w.goType] = name
	}
	return out
}()

// commandName is the wire type of cmd for messages; the other internal commands are undo
// inverses.
func commandName(cmd Command) string {
	if name, ok := wireNames[reflect.TypeOf(cmd)]; ok {
		return name
	}
	switch cmd.(type) {
	case receiveBid:
		return "receiveBid"
	case refundBids:
		return "refundBids"
	case twitchCanceled:
		return "twitchCanceled"
	case applyCheck:
		return "applyCheck"
	}
	return "undo"
}

// ClientCommandTypes lists every wire type DecodeCommand accepts, sorted.
var ClientCommandTypes = func() []string {
	out := make([]string, 0, len(decoders))
	for t := range decoders {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}()

// DecodeCommand decodes a client command. Decoding is strict: an unknown type is
// CodeUnknownCommand; unknown fields, top-level keys that match a field only when case is
// ignored, missing required keys, trailing data or wrong JSON types are CodeInvalid. An
// empty or null payload decodes as {}. Values are validated later, by DecideCommand. Error
// messages name wire fields, never Go types.
func DecodeCommand(typ string, payload json.RawMessage) (Command, error) {
	w, ok := decoders[typ]
	if !ok {
		return nil, &Error{Code: CodeUnknownCommand, Msg: "unknown command type " + quote(typ)}
	}
	return w.decode(payload)
}

// requiredKeys is implemented by wire commands whose payload must name some keys
// explicitly, even when their value may be null.
type requiredKeys interface{ requiredKeys() []string }

// auction.end must say {"winnerLotId": null} to end without a winner; {} is a mistake.
func (EndAuction) requiredKeys() []string { return []string{"winnerLotId"} }

// lot.lock must say {"lockedBp": null} to unlock; a payload without it is a mistake, not an
// unlock (M1 review M3). Likewise a missing value must not mean zero or false: lot.setAmount
// would zero the lot, timer.set would set 0, lot.pin would unpin.
func (LockLot) requiredKeys() []string      { return []string{"lockedBp"} }
func (SetLotAmount) requiredKeys() []string { return []string{"amount"} }
func (SetTime) requiredKeys() []string      { return []string{"remainingMs"} }
func (PinLot) requiredKeys() []string       { return []string{"pinned"} }
func (WheelExclude) requiredKeys() []string { return []string{"out"} }

// rollback names both seqs: a missing toSeq must not mean "before everything", and seenSeq is
// what makes a stale preview detectable (m4-design §4.5).
func (Rollback) requiredKeys() []string { return []string{"toSeq", "seenSeq"} }

func decodeAs[T Command](payload json.RawMessage) (Command, error) {
	var v T
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if rk, ok := any(v).(requiredKeys); ok {
			return nil, errorf(CodeInvalid, "payload: %q is required", rk.requiredKeys()[0])
		}
		return v, nil
	}
	d := json.NewDecoder(bytes.NewReader(trimmed))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return nil, decodeError(err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errorf(CodeInvalid, "payload: trailing data")
	}
	// encoding/json matches keys case-insensitively; the wire names are exact, so a key that
	// only matched by ignoring case ("lockedBP") is refused instead of silently accepted.
	// Nested keys (inside lots or parts) are not re-checked: no nested field is required.
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return nil, decodeError(err)
	}
	names := jsonNames(reflect.TypeFor[T]())
	for k := range keys {
		if !names[k] {
			return nil, errorf(CodeInvalid, "payload: unknown field %s", quote(k))
		}
	}
	if rk, ok := any(v).(requiredKeys); ok {
		for _, k := range rk.requiredKeys() {
			if _, present := keys[k]; !present {
				return nil, errorf(CodeInvalid, "payload: %q is required", k)
			}
		}
	}
	return v, nil
}

// jsonNames returns the wire names of t's fields (json tags; "-" fields are not on the wire).
func jsonNames(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = true
	}
	return out
}

// decodeError turns an encoding/json error into a CodeInvalid message that names wire fields
// and JSON kinds only: the raw errors name Go structs and types (M1 review L19).
func decodeError(err error) error {
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return errorf(CodeInvalid, "payload: %q must not be a JSON %s", typeErr.Field, typeErr.Value)
	case errors.As(err, &typeErr):
		return errorf(CodeInvalid, "payload must be a JSON object")
	case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
		return errorf(CodeInvalid, "payload is not valid JSON")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return errorf(CodeInvalid, "payload: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	return errorf(CodeInvalid, "payload is not a valid command")
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
