package auction

import "encoding/json"

// The event log's "before → after" (M4-04) comes from the domain, so the engine and the HTTP
// layer never switch on event types (R4). m4-design §4.2.

// Change is one before → after of an event, for the log. Values are small JSON values with
// ids, never names: the HTTP layer joins lot names, nicknames and actor names at read time
// (P4). A bid's amount is Field "amount" on Entity "bid", so the DTO layer can mask it.
type Change struct {
	Entity string          `json:"entity"`         // lot | bid | queue | timer | auction | wheel
	ID     string          `json:"id,omitempty"`   // lot or bid id
	Field  string          `json:"field"`          // name | pinned | lock | amount | place | added | removed | state | type | outcome …
	From   json.RawMessage `json:"from,omitempty"` // small JSON value; ids, never names
	To     json.RawMessage `json:"to,omitempty"`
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

// Describe returns the changes e made, for the log: at most 50, then one {field: "more",
// to: n}.
//
// Not implemented yet (m4-design §4.2; M4 PR 8): it returns nil.
func Describe(e Event) []Change {
	return nil
}

// CategoryOf returns the log category of an event type.
//
// Not implemented yet (m4-design §4.2; M4 PR 8): it returns "".
func CategoryOf(t EventType) Category {
	return ""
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
// all of them except an auto-extend TimerChanged{extend} (PD-24).
//
// Not implemented yet (m4-design §4.2; M4 PR 8): it returns nil.
func CommandTargets(events []Event) []int64 {
	return nil
}
