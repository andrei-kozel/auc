package auction

// Command is a request to change an auction. Decide validates it against the current state
// and turns it into events. M1-02 adds the remaining commands (pending queue, split, merge,
// timer); each needs an event type, Apply, Invert and a property test (ADR-0004).
type Command interface {
	permission() Permission
}

// AddLot adds a lot at the end of the table. A positive Amount also places a manual bid
// attributed to ParticipantID (SPEC: "Manual Add Cost creates a bid with source manual").
type AddLot struct {
	Name          string `json:"name"`
	LotType       string `json:"lotType,omitempty"`
	Amount        int64  `json:"amount,omitempty"`
	ParticipantID string `json:"participantId,omitempty"`
}

// RenameLot changes a lot's name.
type RenameLot struct {
	LotID string `json:"lotId"`
	Name  string `json:"name"`
}

// DeleteLot removes a lot; its paid bids go back to the pending queue.
type DeleteLot struct {
	LotID string `json:"lotId"`
}

// AddCost places a manual bid on a lot ("Add Cost").
type AddCost struct {
	LotID         string `json:"lotId"`
	Amount        int64  `json:"amount"`
	ParticipantID string `json:"participantId"`
}

// RemoveBid deletes one bid record from a lot.
type RemoveBid struct {
	LotID string `json:"lotId"`
	BidID string `json:"bidId"`
}

// restoreLot and placeBidAt exist only as inverses; clients cannot send them.
type restoreLot struct {
	Lot   Lot
	Index int
}

type placeBidAt struct {
	LotID string
	Bid   Bid
	Index int
}

// AddLot with an amount also places a manual bid, so it needs Change amounts as well
// (m1-design §2.5 lot.add). Any non-zero amount asks for it: a negative one is rejected as
// invalid afterwards, but only for actors who could have sent a valid one.
func (c AddLot) permission() Permission {
	if c.Amount != 0 {
		return PermEditLots | PermChangeAmounts
	}
	return PermEditLots
}

func (RenameLot) permission() Permission  { return PermEditLots }
func (DeleteLot) permission() Permission  { return PermDelete }
func (AddCost) permission() Permission    { return PermChangeAmounts }
func (RemoveBid) permission() Permission  { return PermDelete }
func (restoreLot) permission() Permission { return PermDelete }
func (placeBidAt) permission() Permission { return PermChangeAmounts }

// eventPermission is the permission needed to undo your own event of that type
// (ADR-0004: "Undoing your own events needs the permission of the original action").
var eventPermission = map[EventType]Permission{
	EventLotAdded:    PermEditLots,
	EventLotRenamed:  PermEditLots,
	EventLotDeleted:  PermDelete,
	EventLotRestored: PermDelete,
	EventBidPlaced:   PermChangeAmounts,
	EventBidRemoved:  PermDelete,
}
