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
		if c.Amount < 0 {
			return nil, errorf(CodeInvalid, "amount must not be negative")
		}
		lot := Lot{ID: ctx.NewID(), Number: s.NextLotNumber, Name: name, Type: c.LotType, Bids: []Bid{}}
		out := []Payload{LotAdded{Lot: lot, Index: len(s.Lots)}}
		if c.Amount > 0 {
			bid, err := manualBid(s, ctx, c.Amount, c.ParticipantID)
			if err != nil {
				return nil, err
			}
			out = append(out, BidPlaced{LotID: lot.ID, Bid: bid})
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
		if c.Amount <= 0 {
			return nil, errorf(CodeInvalid, "amount must be positive")
		}
		if s.LotIndex(c.LotID) < 0 {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		bid, err := manualBid(s, ctx, c.Amount, c.ParticipantID)
		if err != nil {
			return nil, err
		}
		return []Payload{BidPlaced{LotID: c.LotID, Bid: bid}}, nil

	case RemoveBid:
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		j := slices.IndexFunc(lot.Bids, func(b Bid) bool { return b.ID == c.BidID })
		if j < 0 {
			return nil, errorf(CodeNotFound, "bid %s in lot %s", c.BidID, c.LotID)
		}
		return []Payload{BidRemoved{LotID: lot.ID, Bid: cloneBids(lot.Bids[j : j+1])[0], Index: j}}, nil

	case restoreLot:
		if s.LotIndex(c.Lot.ID) >= 0 {
			return nil, errorf(CodeConflict, "lot %s already exists", c.Lot.ID)
		}
		returned := 0
		for _, b := range c.Lot.Bids {
			if b.Source == SourceManual {
				continue
			}
			returned++
			if !slices.ContainsFunc(s.Pending, func(p Bid) bool { return p.ID == b.ID }) {
				return nil, errorf(CodeConflict, "bid %s is no longer pending", b.ID)
			}
		}
		if s.BidCount-returned+len(c.Lot.Bids) > ctx.Entitlements.maxBids() {
			return nil, errorf(CodeLimit, "auction is at its bid limit")
		}
		return []Payload{LotRestored{Lot: c.Lot.clone(), Index: c.Index}}, nil

	case placeBidAt:
		lot, ok := s.Lot(c.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", c.LotID)
		}
		if slices.ContainsFunc(lot.Bids, func(b Bid) bool { return b.ID == c.Bid.ID }) {
			return nil, errorf(CodeConflict, "bid %s already placed", c.Bid.ID)
		}
		if s.BidCount >= ctx.Entitlements.maxBids() {
			return nil, errorf(CodeLimit, "auction is at its bid limit")
		}
		pos := c.Index
		return []Payload{BidPlaced{LotID: c.LotID, Bid: c.Bid, Position: &pos}}, nil
	}
	return nil, errorf(CodeInvalid, "unknown command %T", cmd)
}

func manualBid(s *Auction, ctx DecideContext, amount int64, participantID string) (Bid, error) {
	if participantID == "" {
		return Bid{}, errorf(CodeInvalid, "a manual bid needs a participant")
	}
	if s.BidCount >= ctx.Entitlements.maxBids() {
		return Bid{}, errorf(CodeLimit, "auction is at its bid limit of %d", ctx.Entitlements.maxBids())
	}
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
	}, nil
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
