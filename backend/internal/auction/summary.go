package auction

import (
	"slices"
	"time"
)

// Summary holds the row fields of the auctions table (m1-design §3). It is a plain value:
// the engine updates the row when SummaryOf(before) and SummaryOf(after) are not Equal.
type Summary struct {
	ID         string
	StreamerID string
	Name       string
	Type       string
	TypeLabel  string
	Status     Status
	CreatedAt  time.Time
	EndedAt    time.Time // zero while live
	Winner     Winner    // zero while live
	Stats      Stats     // zero while live
}

// Stats are the figures stored when an auction ends.
type Stats struct {
	LotCount int
	BidCount int   // original bids: a split bid counts once (PD5-11), unlike Auction.BidCount
	Total    int64 // sum of all lot totals (pending bids not included), saturated at MaxInt64
	FinalSeq int64
}

// Ended reports whether the summary is of an ended auction.
func (s Summary) Ended() bool { return s.Status == StatusEnded }

// Equal reports whether two summaries hold the same values (times compared with time.Equal).
func (s Summary) Equal(o Summary) bool {
	a, b := s, o
	a.CreatedAt, b.CreatedAt, a.EndedAt, b.EndedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return a == b && s.CreatedAt.Equal(o.CreatedAt) && s.EndedAt.Equal(o.EndedAt)
}

// SummaryOf returns the row fields of s. Winner and Stats are set only when s has ended.
func SummaryOf(s Auction) Summary {
	out := Summary{
		ID: s.ID, StreamerID: s.StreamerID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel,
		Status: s.Status, CreatedAt: s.CreatedAt, EndedAt: s.EndedAt,
	}
	if s.Status != StatusEnded {
		return out
	}
	if s.Winner != nil {
		out.Winner = *s.Winner
	}
	out.Stats = Stats{LotCount: len(s.Lots), FinalSeq: s.Seq}
	bids := make(map[string]struct{}, s.BidCount)
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			bids[b.TextKey()] = struct{}{}
		}
		// Saturates instead of wrapping (M1 review L26). Unreachable with the caps (totals are
		// at most ~1e13), and lot totals are never negative (Check).
		out.Stats.Total = satAdd(out.Stats.Total, l.Total)
	}
	out.Stats.BidCount = len(bids) // the queue is empty at the end
	return out
}

// TableOf returns the current lot table as a save: one SavedLot per lot with its total, no
// bid records and no nicknames. The result is never nil.
func TableOf(s Auction) []SavedLot {
	out := make([]SavedLot, len(s.Lots))
	for i, l := range s.Lots {
		out[i] = SavedLot{
			Name: l.Name, Amount: l.Total, Type: l.Type, Links: slices.Clone(l.Links),
			Pinned: l.Pinned, LockedBP: cloneBP(l.LockedBP),
		}
	}
	return out
}
