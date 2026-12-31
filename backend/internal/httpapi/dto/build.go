package dto

// Builders that turn domain values into DTOs. Server-only: excluded from the generated
// TypeScript (tygo.yaml).

import "auc/backend/internal/auction"

// Names resolves participant ids to nicknames. The auction actor keeps the names of its
// auction in memory (ADR-0004); erased participants resolve to Anonymous.
type Names interface {
	Nickname(participantID string) string
}

// NameMap is a Names backed by a map; unknown ids resolve to Anonymous.
type NameMap map[string]string

// Nickname implements Names.
func (m NameMap) Nickname(id string) string {
	if n, ok := m[id]; ok && n != "" {
		return n
	}
	return Anonymous
}

// nickname resolves a participant through n; a nil n resolves everyone to Anonymous.
func nickname(n Names, participantID string) string {
	if n == nil {
		return Anonymous
	}
	return n.Nickname(participantID)
}

// clone copies a pointed-to value so a DTO never aliases domain state.
func clone[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// PrivilegedView says what a streamer or moderator may see.
type PrivilegedView struct {
	ViewAmounts bool
	Names       Names                   // nil = every participant is Anonymous
	Messages    func(key string) string // by MessageKey; nil = no messages loaded
	// Staff reports whether a participant is the streamer's or a moderator's own (Bid.Staff);
	// nil = nobody is.
	Staff func(participantID string) bool
}

// NewLot builds the privileged lot DTO. effective is the lot's effective amount
// (auction.Effective). Lot totals are always visible to privileged users (they run the
// board); per-bid amounts follow View amounts.
func NewLot(l auction.Lot, effective int64, v PrivilegedView) Lot {
	out := Lot{LotHeader: NewLotHeader(l, effective), Bids: make([]Bid, len(l.Bids))}
	for i, b := range l.Bids {
		out.Bids[i] = NewBid(b, v)
	}
	return out
}

// maxSafeInteger is the largest integer a JavaScript number holds exactly (2^53 − 1).
// Amounts above it (a lot locked near 100 % can have an effective amount near 1e17) are
// sent as they are: JSON.parse rounds them by at most a few units, while two lots' effective
// amounts differ by far more, so order and the top lot survive (M1 review L38). Only wheel
// positions, which must tile exactly, are scaled (NewSpin).
const maxSafeInteger = 1<<53 - 1

// NewLotHeader builds a lot DTO without bids.
func NewLotHeader(l auction.Lot, effective int64) LotHeader {
	return LotHeader{
		ID: l.ID, Number: l.Number, Name: l.Name, Type: l.Type,
		Links: links(l.Links), Exclusive: l.Exclusive, Pinned: l.Pinned, LockedBP: clone(l.LockedBP),
		Total: l.Total, Effective: effective,
	}
}

// NewBid builds the privileged bid DTO.
func NewBid(b auction.Bid, v PrivilegedView) Bid {
	out := Bid{
		ID:            b.ID,
		ParticipantID: b.ParticipantID,
		Nickname:      nickname(v.Names, b.ParticipantID),
		Source:        string(b.Source),
		FromQueue:     b.FromQueue,
		CreatedAt:     b.CreatedAt,
		PlacedBy:      b.PlacedBy,
		SplitGroupID:  b.SplitGroupID,
		RedemptionID:  b.InboxID,
		Staff:         v.Staff != nil && v.Staff(b.ParticipantID),
	}
	if v.Messages != nil {
		out.Message = v.Messages(MessageKey(b))
	}
	if v.ViewAmounts {
		amount := b.Amount
		out.Amount = &amount
		out.OriginalAmount = clone(b.OriginalAmount)
		out.Currency = b.Currency
	}
	return out
}

// NewQueuedBid builds the DTO of a bid in the queue, with its AI check (nil = none).
func NewQueuedBid(b auction.Bid, c *BidCheck, v PrivilegedView) Bid {
	out := NewBid(b, v)
	out.Check = c
	return out
}

// NewBidCheck builds the DTO of an AI check; nil stays nil. The guess counts only while the
// check has no title of its own.
func NewBidCheck(c *auction.BidCheck, guess *auction.CheckGuess) *BidCheck {
	if c == nil {
		return nil
	}
	out := &BidCheck{
		State: string(c.State), Reason: string(c.Reason), Route: string(c.Route),
		Score: c.Score, Override: c.Override, RulesHash: c.RulesHash,
	}
	item := func(it auction.CheckItem) CheckItem {
		return CheckItem{ID: it.ID, Title: it.Title, Type: it.Type, Year: it.Year, Links: links(it.Links), Exclusive: it.Exclusive}
	}
	if c.Item != nil {
		it := item(*c.Item)
		out.Item = &it
	}
	if guess != nil && c.Item == nil && c.State != auction.CheckRunning {
		out.Guess = &CheckGuess{Title: guess.Title, Type: guess.Type, Year: guess.Year}
	}
	for _, it := range c.Candidates {
		out.Candidates = append(out.Candidates, item(it))
	}
	for _, v := range c.Verdicts {
		out.Verdicts = append(out.Verdicts, CheckVerdict{
			RuleID: v.RuleID, Text: v.Text, Hard: v.Hard, Result: v.Result, Estimate: v.Estimate, Value: v.Value,
		})
	}
	return out
}

// MessageKey is the bid_texts key of a bid's message: split parts share the original's text
// (docs/architecture/m1-design.md §2.3).
func MessageKey(b auction.Bid) string { return b.TextKey() }

// PublicView holds the streamer's visibility settings for public pages (ADR-0013 §6).
type PublicView struct {
	ShowTotals    bool
	ShowNicknames bool
	Names         Names // nil = every participant is Anonymous
}

// NewPublicLot builds the public lot DTO.
func NewPublicLot(l auction.Lot, v PublicView) PublicLot {
	out := PublicLot{Number: l.Number, Name: l.Name, Type: l.Type, Links: links(l.Links), Exclusive: l.Exclusive}
	if v.ShowTotals {
		total := l.Total
		out.Total = &total
	}
	if v.ShowNicknames {
		seen := map[string]bool{}
		for _, b := range l.Bids {
			n := nickname(v.Names, b.ParticipantID)
			if !seen[n] {
				seen[n] = true
				out.Contributors = append(out.Contributors, n)
			}
		}
	}
	return out
}

func links(in []auction.Link) []Link {
	out := make([]Link, len(in))
	for i, l := range in {
		out[i] = Link{Kind: string(l.Kind), URL: l.URL}
	}
	return out
}

// NewSpin builds the spin DTO. Slots keep the names the domain gave them: none on the
// auction wheel (clients show the lots' current names), the item names on the own list.
// current is auction.SpinCurrent (auction wheel) or "the list is unchanged" (own list).
//
// Wheel positions above maxSafeInteger (a pool of near-1e17 effective amounts) are all
// shifted right by the same number of bits, so every value a browser gets is exact and the
// segments still tile [0, total): the drawing is the same to far below a pixel (L38).
func NewSpin(s auction.Spin, current bool) Spin {
	sc, prev := jsShift(s.Total), jsShift(s.PrevTotal)
	out := Spin{
		ID: s.ID, Seq: s.Seq, Slots: make([]WheelSlot, len(s.Slots)), Total: sc(s.Total),
		StopPos: sc(s.StopPos()), WinnerIndex: s.WinnerIndex, AtOrBelow: sc(s.AtOrBelow),
		PrevStopPos: prev(s.PrevStopPos), PrevTotal: prev(s.PrevTotal), StartAtMs: s.StartAt.UnixMilli(),
		DurationMs: s.DurationMs, Dividing: s.Dividing, Current: current,
		Game: s.Game, Round: s.Round, Seal: NewSeal(s.Seal, true),
	}
	for i, sl := range s.Slots {
		out.Slots[i] = WheelSlot{Key: sl.Key, Name: sl.Name, Weight: sc(sl.Weight)}
	}
	segs := s.Segments()
	out.Segments = make([]WheelSegment, len(segs))
	for i, g := range segs {
		from := sc(g.From)
		out.Segments[i] = WheelSegment{Slot: g.Slot, Piece: g.Piece, From: from, Len: sc(g.From+g.Len) - from}
	}
	return out
}

// NewWheelGame builds the game DTO (nil for none). The drawn winner of a running dropout and
// the seed of a running game are left out: they must not leave the server (m7-wheels-design §3).
func NewWheelGame(g *auction.Game, current bool) *WheelGame {
	if g == nil {
		return nil
	}
	sc := jsShift(g.Total)
	return &WheelGame{ID: g.ID, Format: string(g.Format), Group: g.Group, Slots: gameSlots(g.Slots, sc), Total: sc(g.Total),
		Left: gameSlots(g.Left, sc), Out: append([]string{}, g.Out...), Opened: g.Opened, Round: g.Round, Rounds: g.Rounds,
		Current: current, Seal: NewSeal(g.Seal, g.Over())}
}

// NewWheelRound is what one spin changed in a game: the keys of Out from had on.
func NewWheelRound(g *auction.Game, had int) *WheelRound {
	return &WheelRound{Left: gameSlots(g.Left, jsShift(g.Total)), Out: append([]string{}, g.Out[had:]...), Round: g.Round}
}

func gameSlots(in []auction.WheelSlot, sc func(int64) int64) []WheelSlot {
	out := make([]WheelSlot, len(in))
	for i, s := range in {
		out[i] = WheelSlot{Key: s.Key, Name: s.Name, Weight: sc(s.Weight)}
	}
	return out
}

// NewSeal builds the seal DTO (nil for none); open includes the seed.
func NewSeal(s *auction.Seal, open bool) *Seal {
	if s == nil {
		return nil
	}
	out := &Seal{ID: s.ID, N: s.N, Hash: s.Hash()}
	if open {
		out.Seed = s.Seed
	}
	return out
}

// jsShift returns the scaling of wheel positions out of total: identity when total is at
// most maxSafeInteger, else a right shift by just enough bits.
func jsShift(total int64) func(int64) int64 {
	shift := uint(0)
	for total>>shift > maxSafeInteger {
		shift++
	}
	return func(v int64) int64 { return v >> shift }
}
