package auction

import "strings"

// Permission is a bit set of moderator permissions (ADR-0011). The streamer holds all of
// them; a moderator holds what the streamer granted, usually one of the Presets (M4-02,
// m4-design §3). The bit order is stable: bits are only ever appended, never reordered.
type Permission uint32

const (
	PermPlaceBids Permission = 1 << iota
	PermEditLots
	PermSplit
	PermDelete
	PermChangeAmounts
	PermReviewAI
	PermTimer
	PermPickWinner
	PermRefunds
	PermViewAmounts
	PermUndoOthers
	PermGroupLots    // merge lots (M1)
	PermEditSettings // rename the auction, change its type (M1)
	PermRollback     // roll back to an event, with Undo others (M4, PD-1; m4-design §3.1)

	permEnd
)

// AllPermissions is what the streamer and the system hold.
const AllPermissions = permEnd - 1

// ModeratorGrantable is what a streamer may grant a moderator: every bit (m4-design §4.1).
// Managing moderators, integrations, settings and saves are not bits; they stay with the
// streamer (§3.3).
const ModeratorGrantable = AllPermissions

// permissionNames are the wire names (PermissionName), in bit order. Grants store and send
// them; error messages use them too.
var permissionNames = [...]PermissionName{
	PermissionNamePlaceBids, PermissionNameEditLots, PermissionNameSplit, PermissionNameDelete,
	PermissionNameChangeAmounts, PermissionNameReviewAI, PermissionNameTimer, PermissionNamePickWinner,
	PermissionNameRefunds, PermissionNameViewAmounts, PermissionNameUndoOthers, PermissionNameGroupLots,
	PermissionNameEditSettings, PermissionNameRollback,
}

// Presets are the permission sets a streamer picks from (m4-design §3.2). PresetCustom is
// not in the map: it names any other set (PresetOf).
var Presets = map[Preset]Permission{
	PresetHelper:    presetHelper,
	PresetModerator: presetModerator,
	PresetCohost:    presetCohost,
}

const (
	// Every preset sees amounts: the board is on stream anyway (PD-25). A streamer can still
	// take View amounts away from one moderator, who then reads the masked audience (§6.3).
	presetHelper    = PermPlaceBids | PermEditLots | PermGroupLots | PermViewAmounts
	presetModerator = presetHelper | PermSplit | PermDelete | PermReviewAI | PermTimer | PermUndoOthers
	presetCohost    = presetModerator | PermChangeAmounts | PermPickWinner | PermRefunds | PermRollback
)

// PresetOf returns the preset whose permissions are exactly p, or PresetCustom.
func PresetOf(p Permission) Preset {
	for _, preset := range []Preset{PresetHelper, PresetModerator, PresetCohost} {
		if Presets[preset] == p {
			return preset
		}
	}
	return PresetCustom
}

// Names returns the wire names of the permissions in p, in bit order; empty (not nil) for
// no permissions. Bits beyond the known ones are ignored.
func (p Permission) Names() []string {
	out := []string{}
	for i, name := range permissionNames {
		if p&(1<<i) != 0 {
			out = append(out, string(name))
		}
	}
	return out
}

// ParsePermissions is the inverse of Names: the permissions named by their wire names, in
// any order; a repeated name counts once. An unknown name is CodeInvalid, so a client never
// grants something the server does not know.
func ParsePermissions(names []string) (Permission, error) {
	var p Permission
	for _, name := range names {
		bit, ok := permissionBit(name)
		if !ok {
			return 0, errorf(CodeInvalid, "unknown permission %s", quote(name))
		}
		p |= bit
	}
	return p, nil
}

func permissionBit(name string) (Permission, bool) {
	for i, n := range permissionNames {
		if string(n) == name {
			return 1 << i, true
		}
	}
	return 0, false
}

// String lists the permissions in p by name ("editLots+changeAmounts"); "none" when empty.
// Error messages use it instead of a bit mask.
func (p Permission) String() string {
	out := p.Names()
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, "+")
}

// Has reports whether every bit of want is set.
func (p Permission) Has(want Permission) bool { return p&want == want }

// ActorKind says who caused an event (ADR-0004).
type ActorKind string

const (
	ActorStreamer    ActorKind = "streamer"
	ActorModerator   ActorKind = "moderator"
	ActorSystem      ActorKind = "system"
	ActorIntegration ActorKind = "integration"
	ActorAI          ActorKind = "ai" // results of AI checks (M6); no ID
)

// Actor is the identity attached to a command and recorded on its events.
type Actor struct {
	Kind        ActorKind  `json:"kind"`
	ID          string     `json:"id,omitempty"` // user id; empty for system
	Permissions Permission `json:"-"`            // checked by Decide, never persisted
}

// recorded is the actor as stored on an event: identity only, never permissions, so the
// log says who acted and not what they were allowed at the time.
func (a Actor) recorded() Actor { return Actor{Kind: a.Kind, ID: a.ID} }

// Entitlements are the plan limits that apply to one auction (ADR-0012). The actor loads
// them from the streamer's subscription and refreshes them on PlanChanged.
type Entitlements struct {
	MaxBids int // bid records per auction, pending included; DefaultMaxBids when zero
	MaxLots int // lots per auction; DefaultMaxLots when zero
}

func (e Entitlements) maxBids() int {
	if e.MaxBids <= 0 {
		return DefaultMaxBids
	}
	return e.MaxBids
}

func (e Entitlements) maxLots() int {
	if e.MaxLots <= 0 {
		return DefaultMaxLots
	}
	return e.MaxLots
}

// CommandPermissions describes which permissions one client command needs, by wire name,
// for the frontend to gate board controls (m4-design §3.1). It only describes: the
// permission() methods and the paid-bid check are the enforcement, and
// TestClientCommandPermissionsMatchDecide proves the two agree.
type CommandPermissions struct {
	Type         string   `json:"type"`
	Always       []string `json:"always"`
	WithAmount   []string `json:"withAmount,omitempty"`   // also needed when the command carries an amount
	UnlessAppend []string `json:"unlessAppend,omitempty"` // also needed unless the mode is append
	WithPaid     []string `json:"withPaid,omitempty"`     // also needed when paid bids are affected
	Notes        string   `json:"notes,omitempty"`
}

// ClientCommandPermissions returns one entry per ClientCommandTypes, in that order.
func ClientCommandPermissions() []CommandPermissions {
	const (
		editLots      = string(PermissionNameEditLots)
		changeAmounts = string(PermissionNameChangeAmounts)
		del           = string(PermissionNameDelete)
		refunds       = string(PermissionNameRefunds)
		placeBids     = string(PermissionNamePlaceBids)
		timer         = string(PermissionNameTimer)
		pickWinner    = string(PermissionNamePickWinner)
		editSettings  = string(PermissionNameEditSettings)
	)
	one := func(typ string, always ...string) CommandPermissions {
		return CommandPermissions{Type: typ, Always: always}
	}
	paid := func(typ string) CommandPermissions {
		c := one(typ, del)
		c.WithPaid = []string{refunds}
		return c
	}
	byType := map[string]CommandPermissions{
		CmdLotAdd:         {Type: CmdLotAdd, Always: []string{editLots}, WithAmount: []string{changeAmounts}},
		CmdLotRename:      one(CmdLotRename, editLots),
		CmdLotPin:         one(CmdLotPin, editLots),
		CmdLotDelete:      paid(CmdLotDelete),
		CmdLotsClear:      paid(CmdLotsClear),
		CmdBidRemove:      paid(CmdBidRemove),
		CmdQueueDelete:    paid(CmdQueueDelete),
		CmdLotAddCost:     one(CmdLotAddCost, changeAmounts),
		CmdLotSetAmount:   one(CmdLotSetAmount, changeAmounts),
		CmdLotLock:        one(CmdLotLock, changeAmounts),
		CmdQueueAdd:       one(CmdQueueAdd, changeAmounts),
		CmdLotMerge:       one(CmdLotMerge, string(PermissionNameGroupLots)),
		CmdQueuePlace:     one(CmdQueuePlace, placeBids),
		CmdQueueCreateLot: one(CmdQueueCreateLot, placeBids),
		CmdQueueSplit:     one(CmdQueueSplit, string(PermissionNameSplit), string(PermissionNameViewAmounts)),
		CmdTimerStart:     one(CmdTimerStart, timer),
		CmdTimerPause:     one(CmdTimerPause, timer),
		CmdTimerReset:     one(CmdTimerReset, timer),
		CmdTimerAdd:       one(CmdTimerAdd, timer),
		CmdTimerSet:       one(CmdTimerSet, timer),
		CmdAuctionRename:  one(CmdAuctionRename, editSettings),
		CmdAuctionSetType: one(CmdAuctionSetType, editSettings),
		CmdAuctionEnd:     one(CmdAuctionEnd, pickWinner),
		CmdWheelSpin:      one(CmdWheelSpin, pickWinner),
		CmdWheelConfirm:   one(CmdWheelConfirm, pickWinner),
		CmdWheelStart:     one(CmdWheelStart, pickWinner),
		CmdWheelCancel:    one(CmdWheelCancel, pickWinner),
		CmdWheelExclude:   one(CmdWheelExclude, pickWinner),
		CmdWheelSeal:      one(CmdWheelSeal, pickWinner),
		CmdAIChoose:       one(CmdAIChoose, string(PermissionNameReviewAI)),
		CmdAIOverride:     one(CmdAIOverride, string(PermissionNameReviewAI)),
		CmdAIRecheck:      one(CmdAIRecheck, string(PermissionNameReviewAI)),
		CmdRollback:       one(CmdRollback, string(PermissionNameRollback), string(PermissionNameUndoOthers)),
		CmdUndo:           {Type: CmdUndo, Always: []string{}, Notes: "per target"},
		CmdLotsReplace: {Type: CmdLotsReplace, Always: []string{editLots, changeAmounts},
			UnlessAppend: []string{del}, WithPaid: []string{refunds}},
	}
	out := make([]CommandPermissions, 0, len(ClientCommandTypes))
	for _, typ := range ClientCommandTypes {
		if e, ok := byType[typ]; ok {
			out = append(out, e)
		}
	}
	return out
}
