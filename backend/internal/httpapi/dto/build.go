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
	Names       Names                     // nil = every participant is Anonymous
	Messages    func(bidID string) string // nil = no messages loaded
}

// NewLot builds the privileged lot DTO. Lot totals are always visible to privileged users
// (they run the board); per-bid amounts follow View amounts.
func NewLot(l auction.Lot, v PrivilegedView) Lot {
	out := Lot{
		ID: l.ID, Number: l.Number, Name: l.Name, Type: l.Type,
		Links: links(l.Links), Pinned: l.Pinned, LockedPercent: clone(l.LockedPercent),
		Total: l.Total, Bids: make([]Bid, len(l.Bids)),
	}
	for i, b := range l.Bids {
		out.Bids[i] = NewBid(b, v)
	}
	return out
}

// NewBid builds the privileged bid DTO.
func NewBid(b auction.Bid, v PrivilegedView) Bid {
	out := Bid{
		ID:           b.ID,
		Nickname:     nickname(v.Names, b.ParticipantID),
		Source:       string(b.Source),
		CreatedAt:    b.CreatedAt,
		PlacedBy:     b.PlacedBy,
		SplitGroupID: b.SplitGroupID,
	}
	if v.Messages != nil {
		out.Message = v.Messages(b.ID)
	}
	if v.ViewAmounts {
		amount := b.Amount
		out.Amount = &amount
		out.OriginalAmount = clone(b.OriginalAmount)
		out.Currency = b.Currency
	}
	return out
}

// PublicView holds the streamer's visibility settings for public pages (ADR-0013 §6).
type PublicView struct {
	ShowTotals    bool
	ShowNicknames bool
	Names         Names // nil = every participant is Anonymous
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
