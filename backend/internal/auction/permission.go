package auction

import "strings"

// Permission is a bit set of moderator permissions (ADR-0011). The streamer holds all of
// them; presets (Helper, Moderator, Co-host) arrive with M4-02.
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

	permEnd
)

// AllPermissions is what the streamer and the system hold.
const AllPermissions = permEnd - 1

// permissionNames are the names used in error messages, in bit order.
var permissionNames = [...]string{
	"placeBids", "editLots", "split", "delete", "changeAmounts", "reviewAI", "timer",
	"pickWinner", "refunds", "viewAmounts", "undoOthers", "groupLots", "editSettings",
}

// String lists the permissions in p by name ("editLots+changeAmounts"); "none" when empty.
// Error messages use it instead of a bit mask.
func (p Permission) String() string {
	var out []string
	for i, name := range permissionNames {
		if p&(1<<i) != 0 {
			out = append(out, name)
		}
	}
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
