package auction

import "time"

// Lot and pending-queue commands of M1-02 that are not in decide.go.

func decideSetLotAmount(s *Auction, c SetLotAmount, ctx DecideContext) ([]Payload, error) {
	if err := checkAmount(c.Amount, 0); err != nil {
		return nil, err
	}
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	delta := c.Amount - lot.Total
	if delta == 0 {
		return nil, nil
	}
	// R1: the total changes only through a bid record, here a manual correction that may be
	// negative (m1-design OP-1). The new total is c.Amount ≥ 0.
	if err := checkManualBid(s, ctx); err != nil {
		return nil, err
	}
	return withUnlock(lot, BidPlaced{LotID: lot.ID, Bid: newManualBid(ctx, delta)}), nil
}

func decidePinLot(s *Auction, c PinLot) ([]Payload, error) {
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	if lot.Pinned == c.Pinned {
		return nil, nil
	}
	return []Payload{LotPinned{LotID: lot.ID, From: lot.Pinned, To: c.Pinned}}, nil
}

func decideAddPendingBid(s *Auction, c AddPendingBid, ctx DecideContext) ([]Payload, error) {
	if _, _, err := NormalizeNickname(c.Nickname); err != nil {
		return nil, err
	}
	if _, err := cleanMessage(c.Message); err != nil {
		return nil, err
	}
	if err := checkAmount(c.Amount, 1); err != nil {
		return nil, err
	}
	if c.ParticipantID == "" {
		return nil, errorf(CodeInvalid, "the nickname was not resolved to a participant")
	}
	if err := checkBidCap(s, ctx, 1); err != nil {
		return nil, err
	}
	bid := Bid{
		ID: ctx.NewID(), ParticipantID: c.ParticipantID, Amount: c.Amount, Source: SourceManual,
		CreatedAt: ctx.Now, FromQueue: true,
	}
	return []Payload{BidQueued{Bid: bid, Index: len(s.Pending),
		Checking: ctx.Intake.AI.applies(s.Type, c.Amount, c.Message)}}, nil
}

func decidePlacePendingBid(s *Auction, c PlacePendingBid, ctx DecideContext) ([]Payload, error) {
	j := s.PendingIndex(c.BidID)
	if j < 0 {
		return nil, errorf(CodeNotFound, "pending bid %s", c.BidID)
	}
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	if _, ok := addAmount(lot.Total, s.Pending[j].Amount); !ok {
		return nil, errorf(CodeInvalid, "lot %s total would overflow", c.LotID)
	}
	return []Payload{placeFromPending(s, j, lot.ID, len(lot.Bids), ctx)}, nil
}

func placeFromPending(s *Auction, j int, lotID string, index int, ctx DecideContext) BidMoved {
	b := s.Pending[j]
	return BidMoved{
		BidID: b.ID, From: BidLocation{Index: j}, To: BidLocation{LotID: lotID, Index: index},
		PlacedByFrom: b.PlacedBy, PlacedByTo: placedBy(ctx),
	}
}

func decideCreateLotFromBid(s *Auction, c CreateLotFromBid, ctx DecideContext) ([]Payload, error) {
	j := s.PendingIndex(c.BidID)
	if j < 0 {
		return nil, errorf(CodeNotFound, "pending bid %s", c.BidID)
	}
	name, err := CleanText("name", c.Name, MaxLotNameLength)
	if err != nil {
		return nil, err
	}
	if err := checkLotCap(s, ctx, 1); err != nil {
		return nil, err
	}
	lot := Lot{Number: s.NextLotNumber, Name: name, Type: s.Type, Bids: []Bid{}}
	if c.ItemID != "" {
		it, ok := s.Checks[s.Pending[j].CheckKey()].title(c.ItemID)
		if !ok {
			return nil, errorf(CodeNotFound, "title %s is not among the candidates", quote(c.ItemID))
		}
		lot.setItem(it)
	}
	lot.ID = ctx.NewID()
	return []Payload{
		LotAdded{Lot: lot, Index: len(s.Lots)},
		placeFromPending(s, j, lot.ID, 0, ctx),
	}, nil
}

func decideDeletePendingBid(s *Auction, c DeletePendingBid, ctx DecideContext) ([]Payload, error) {
	if err := checkPaidChoice(c.PaidBids); err != nil {
		return nil, err
	}
	j := s.PendingIndex(c.BidID)
	if j < 0 {
		return nil, errorf(CodeNotFound, "pending bid %s", c.BidID)
	}
	if isPaid(s.Pending[j]) {
		return decidePaidSingle(s, s.Pending[j], c.PaidBids, ctx)
	}
	return []Payload{BidRemoved{Bid: cloneBid(s.Pending[j]), Index: j, Check: s.checkOf(s.Pending[j])}}, nil
}

// --- inverses ---------------------------------------------------------------------------

func decideRequeueBid(s *Auction, c requeueBid, ctx DecideContext) ([]Payload, error) {
	if _, where := s.findBid(c.Bid.ID); where != "" {
		return nil, errorf(CodeConflict, "bid %s exists again", c.Bid.ID)
	}
	q := BidQueued{Bid: cloneBid(c.Bid), Index: c.Index}
	switch {
	case c.Check == nil || s.checkOf(c.Bid) != nil: // another part of the bid kept a newer one
	case c.Check.State == CheckRunning:
		q.Checking = true // its result was dropped meanwhile
	default:
		q.Check = cloneCheck(c.Check)
	}
	return []Payload{q}, nil
}

func decideRemoveQueued(s *Auction, c removeQueued) ([]Payload, error) {
	j := s.PendingIndex(c.BidID)
	if j < 0 {
		return nil, errorf(CodeConflict, "bid %s is no longer pending", c.BidID)
	}
	return []Payload{BidRemoved{Bid: cloneBid(s.Pending[j]), Index: j, Check: s.checkOf(s.Pending[j])}}, nil
}

func decideMoveBid(s *Auction, c moveBid) ([]Payload, error) {
	b, where := s.findBid(c.BidID)
	if where == "" {
		return nil, errorf(CodeConflict, "bid %s no longer exists", c.BidID)
	}
	from := BidLocation{}
	if where == pendingWhere {
		from.Index = s.PendingIndex(b.ID)
	} else {
		lot, _ := s.Lot(where)
		from = BidLocation{LotID: where, Index: bidIndex(lot.Bids, b.ID)}
	}
	if c.To.LotID != "" {
		to, ok := s.Lot(c.To.LotID)
		if !ok {
			return nil, errorf(CodeConflict, "lot %s no longer exists", c.To.LotID)
		}
		if _, ok := addAmount(to.Total, b.Amount); !ok {
			return nil, errorf(CodeConflict, "moving bid %s would overflow lot %s", b.ID, c.To.LotID)
		}
	}
	if from.LotID != "" {
		lot, _ := s.Lot(from.LotID)
		if t, ok := subAmount(lot.Total, b.Amount); !ok || t < 0 {
			return nil, errorf(CodeConflict, "moving bid %s would make lot %s negative", b.ID, from.LotID)
		}
	}
	if c.To.LotID == "" && (b.Amount <= 0 || !b.returnsToQueue()) {
		return nil, errorf(CodeConflict, "bid %s cannot go to the queue", b.ID)
	}
	return []Payload{BidMoved{BidID: b.ID, From: from, To: c.To, PlacedByFrom: b.PlacedBy, PlacedByTo: c.PlacedBy}}, nil
}

// textsOf returns the viewer messages cmd brings in: queue.add, and receiveBid (the row
// exists from ingest; the commit links it to the auction), and the guess of a finished check.
func textsOf(cmd Command, events []Event, ctx DecideContext) []BidText {
	if rb, ok := cmd.(receiveBid); ok {
		if rb.In.Message == "" {
			return nil
		}
		return []BidText{{BidID: rb.In.InboxID, ParticipantID: rb.In.ParticipantID, Message: rb.In.Message,
			ReceivedAt: rb.In.ReceivedAt.UTC().Truncate(time.Microsecond)}}
	}
	if ac, ok := cmd.(applyCheck); ok {
		if len(events) == 0 {
			return nil
		}
		return []BidText{{BidID: ac.InboxID, Checked: true, Guess: ac.Guess}}
	}
	c, ok := cmd.(AddPendingBid)
	if !ok {
		return nil
	}
	msg, err := cleanMessage(c.Message)
	if err != nil || msg == "" {
		return nil
	}
	for _, e := range events {
		if q, ok := e.Payload.(BidQueued); ok {
			return []BidText{{BidID: q.Bid.TextKey(), ParticipantID: q.Bid.ParticipantID, Message: msg, ReceivedAt: ctx.Now}}
		}
	}
	return nil
}
