package auction

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// DecideContext carries everything Decide needs from outside the domain: the clock, the
// actor, the plan and an id generator (UUIDv7 in production, a counter in tests).
type DecideContext struct {
	Now          time.Time
	Actor        Actor
	Entitlements Entitlements
	NewID        func() string
}

// Decide validates cmd against s and returns the events it produces, numbered from
// s.Seq+1. It never changes s. An empty result with a nil error means "nothing to do"
// (for example renaming a lot to its current name).
func Decide(s Auction, cmd Command, ctx DecideContext) ([]Event, error) {
	return decide(s, cmd, ctx, true)
}

func decide(s Auction, cmd Command, ctx DecideContext, checkPermission bool) ([]Event, error) {
	if cmd == nil {
		return nil, errorf(CodeInvalid, "no command")
	}
	if s.Status != StatusLive {
		return nil, errorf(CodeEnded, "auction %s is %s", s.ID, s.Status)
	}
	if checkPermission && !ctx.Actor.Permissions.Has(cmd.permission()) {
		return nil, errorf(CodeForbidden, "%T needs permission %b", cmd, cmd.permission())
	}
	payloads, err := decidePayloads(&s, cmd, ctx)
	if err != nil || len(payloads) == 0 {
		return nil, err
	}
	events := make([]Event, len(payloads))
	for i, p := range payloads {
		events[i] = Event{
			Seq:     s.Seq + int64(i) + 1,
			Type:    p.EventType(),
			V:       payloadVersion[p.EventType()],
			At:      ctx.Now,
			Actor:   ctx.Actor.recorded(),
			Payload: p,
		}
	}
	return events, nil
}

func decidePayloads(s *Auction, cmd Command, ctx DecideContext) ([]Payload, error) {
	switch c := cmd.(type) {
	case AddLot:
		name, err := cleanName(c.Name)
		if err != nil {
			return nil, err
		}
		if c.Amount < 0 || c.Amount > MaxBidAmount {
			return nil, errorf(CodeInvalid, "amount must be between 0 and %d", MaxBidAmount)
		}
		if c.Amount > 0 {
			if err := checkManualBid(s, ctx, c.ParticipantID); err != nil {
				return nil, err
			}
		}
		// Ids are drawn only after every check has passed.
		lot := Lot{ID: ctx.NewID(), Number: s.NextLotNumber, Name: name, Type: c.LotType, Bids: []Bid{}}
		out := []Payload{LotAdded{Lot: lot, Index: len(s.Lots)}}
		if c.Amount > 0 {
			out = append(out, BidPlaced{LotID: lot.ID, Bid: manualBid(ctx, c.Amount, c.ParticipantID)})
		}
		return out, nil

	case RenameLot:
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		name, err := cleanName(c.Name)
		if err != nil {
			return nil, err
		}
		if name == lot.Name {
			return nil, nil
		}
		return []Payload{LotRenamed{LotID: lot.ID, From: lot.Name, To: name}}, nil

	case DeleteLot:
		i := s.LotIndex(c.LotID)
		if i < 0 {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		lot := s.Lots[i].clone()
		p := LotDeleted{Lot: lot, Index: i}
		for _, b := range lot.Bids {
			if b.Source == SourceManual {
				p.DiscardedBidIDs = append(p.DiscardedBidIDs, b.ID)
			} else {
				p.ReturnedBidIDs = append(p.ReturnedBidIDs, b.ID)
			}
		}
		return []Payload{p}, nil

	case AddCost:
		if c.Amount <= 0 || c.Amount > MaxBidAmount {
			return nil, errorf(CodeInvalid, "amount must be between 1 and %d", MaxBidAmount)
		}
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		if _, ok := addAmount(lot.Total, c.Amount); !ok {
			return nil, errorf(CodeInvalid, "lot %s total would overflow", c.LotID)
		}
		if err := checkManualBid(s, ctx, c.ParticipantID); err != nil {
			return nil, err
		}
		return []Payload{BidPlaced{LotID: c.LotID, Bid: manualBid(ctx, c.Amount, c.ParticipantID)}}, nil

	case RemoveBid:
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		j := slices.IndexFunc(lot.Bids, func(b Bid) bool { return b.ID == c.BidID })
		if j < 0 {
			return nil, errorf(CodeNotFound, "bid %s in lot %s", c.BidID, c.LotID)
		}
		return []Payload{BidRemoved{LotID: lot.ID, Bid: cloneBid(lot.Bids[j]), Index: j}}, nil

	// restoreLot and placeBidAt are decided only by DecideUndo, which checks the bid limit
	// once on the result of the whole undo (an undo whose net effect fits must not fail).
	case restoreLot:
		if s.LotIndex(c.Lot.ID) >= 0 {
			return nil, errorf(CodeConflict, "lot %s already exists", c.Lot.ID)
		}
		for _, b := range c.Lot.Bids {
			if b.Source == SourceManual {
				continue
			}
			if !slices.ContainsFunc(s.Pending, func(p Bid) bool { return p.ID == b.ID }) {
				return nil, errorf(CodeConflict, "bid %s is no longer pending", b.ID)
			}
		}
		return []Payload{LotRestored{Lot: c.Lot.clone(), Index: c.Index}}, nil

	case placeBidAt:
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		if s.hasBid(c.Bid.ID) {
			return nil, errorf(CodeConflict, "bid %s already exists", c.Bid.ID)
		}
		if _, ok := addAmount(lot.Total, c.Bid.Amount); !ok {
			return nil, errorf(CodeInvalid, "lot %s total would overflow", c.LotID)
		}
		pos := c.Index
		return []Payload{BidPlaced{LotID: c.LotID, Bid: cloneBid(c.Bid), Position: &pos}}, nil
	}
	return nil, errorf(CodeInvalid, "unknown command %T", cmd)
}

// checkManualBid validates a new manual bid before any id is drawn for it.
func checkManualBid(s *Auction, ctx DecideContext, participantID string) error {
	if participantID == "" {
		return errorf(CodeInvalid, "a manual bid needs a participant")
	}
	if s.BidCount >= ctx.Entitlements.maxBids() {
		return errorf(CodeLimit, "auction is at its bid limit of %d", ctx.Entitlements.maxBids())
	}
	return nil
}

// manualBid builds a manual bid that checkManualBid has accepted.
func manualBid(ctx DecideContext, amount int64, participantID string) Bid {
	placedBy := ctx.Actor.ID
	if placedBy == "" {
		placedBy = "auto"
	}
	return Bid{
		ID:            ctx.NewID(),
		ParticipantID: participantID,
		Amount:        amount,
		Source:        SourceManual,
		CreatedAt:     ctx.Now,
		PlacedBy:      placedBy,
	}
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errorf(CodeInvalid, "name is empty")
	}
	if !utf8.ValidString(name) {
		return "", errorf(CodeInvalid, "name is not valid UTF-8")
	}
	if utf8.RuneCountInString(name) > MaxLotNameLength {
		return "", errorf(CodeInvalid, "name is longer than %d characters", MaxLotNameLength)
	}
	return name, nil
}
