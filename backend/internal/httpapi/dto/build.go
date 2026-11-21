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

// PrivilegedView says what a streamer or moderator may see.
type PrivilegedView struct {
	ViewAmounts bool
	Names       Names
	Messages    func(key string) string // by MessageKey; nil = no messages loaded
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

// NewLotHeader builds a lot DTO without bids.
func NewLotHeader(l auction.Lot, effective int64) LotHeader {
	return LotHeader{
		ID: l.ID, Number: l.Number, Name: l.Name, Type: l.Type,
		Links: links(l.Links), Pinned: l.Pinned, LockedBP: lockedBP(l),
		Total: l.Total, Effective: effective,
	}
}

// NewBid builds the privileged bid DTO.
func NewBid(b auction.Bid, v PrivilegedView) Bid {
	out := Bid{
		ID:            b.ID,
		ParticipantID: b.ParticipantID,
		Nickname:      v.Names.Nickname(b.ParticipantID),
		Source:        string(b.Source),
		FromQueue:     fromQueue(b),
		CreatedAt:     b.CreatedAt,
		PlacedBy:      b.PlacedBy,
		SplitGroupID:  b.SplitGroupID,
	}
	if v.Messages != nil {
		out.Message = v.Messages(MessageKey(b))
	}
	if v.ViewAmounts {
		amount := b.Amount
		out.Amount = &amount
		out.OriginalAmount = b.OriginalAmount
		out.Currency = b.Currency
	}
	return out
}

// MessageKey is the bid_texts key of a bid's message: split parts share the original's text
// (docs/architecture/m1-design.md §2.3).
func MessageKey(b auction.Bid) string {
	if b.SplitGroupID != "" {
		return b.SplitGroupID
	}
	return b.ID
}

// PublicView holds the streamer's visibility settings for public pages (ADR-0013 §6).
type PublicView struct {
	ShowTotals    bool
	ShowNicknames bool
	Names         Names
}

// NewPublicLot builds the public lot DTO.
func NewPublicLot(l auction.Lot, v PublicView) PublicLot {
	out := PublicLot{Number: l.Number, Name: l.Name, Type: l.Type, Links: links(l.Links)}
	if v.ShowTotals {
		total := l.Total
		out.Total = &total
	}
	if v.ShowNicknames {
		seen := map[string]bool{}
		for _, b := range l.Bids {
			n := v.Names.Nickname(b.ParticipantID)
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

// lockedBP and fromQueue bridge the domain fields that change in M1 (§2.1).
func lockedBP(l auction.Lot) *int {
	if l.LockedPercent == nil {
		return nil
	}
	bp := int(*l.LockedPercent*100 + 0.5)
	return &bp
}

func fromQueue(auction.Bid) bool { return false }
