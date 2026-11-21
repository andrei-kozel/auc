package engine

import (
	"slices"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// view turns domain state into privileged DTOs, joining nicknames and messages. In M1 the
// only privileged user is the streamer, who holds View amounts.
type view struct {
	names  map[string]string // participant id → nickname
	texts  map[string]string // message key → message
	limits dto.Limits
}

func (v *view) privileged() dto.PrivilegedView {
	return dto.PrivilegedView{
		ViewAmounts: true,
		Names:       dto.NameMap(v.names),
		Messages:    func(key string) string { return v.texts[key] },
	}
}

func (v *view) state(s *auction.Auction) dto.AuctionState {
	eff := auction.Effective(s.Lots)
	pv := v.privileged()
	out := dto.AuctionState{
		Seq:     s.Seq,
		Auction: meta(s),
		Timer:   timerDTO(s.Timer),
		Lots:    make([]dto.Lot, len(s.Lots)),
		Pending: make([]dto.Bid, len(s.Pending)),
		Limits:  v.limits,
		Spin:    spinDTO(s, eff),
	}
	for i, l := range s.Lots {
		out.Lots[i] = dto.NewLot(l, eff[i], pv)
	}
	for i, b := range s.Pending {
		out.Pending[i] = dto.NewBid(b, pv)
	}
	return out
}

func (v *view) bid(b auction.Bid) dto.Bid { return dto.NewBid(b, v.privileged()) }

// spinDTO is the auction wheel's latest spin as clients see it, or nil. eff is
// auction.Effective(s.Lots).
func spinDTO(s *auction.Auction, eff []int64) *dto.Spin {
	if s.Spin == nil {
		return nil
	}
	out := dto.NewSpin(*s.Spin, spinCurrent(s, eff))
	return &out
}

// spinCurrent is auction.SpinCurrent computed from eff = auction.Effective(s.Lots), which the
// differ has already: one pass over the lots, no allocation (it runs after every event).
func spinCurrent(s *auction.Auction, eff []int64) bool {
	sp := s.Spin
	if sp == nil || s.Status != auction.StatusLive {
		return false
	}
	j := 0
	for i, l := range s.Lots {
		if eff[i] <= 0 {
			continue
		}
		if j >= len(sp.Slots) || sp.Slots[j].Key != l.ID || sp.Slots[j].Weight != eff[i] {
			return false
		}
		j++
	}
	return j == len(sp.Slots)
}

func meta(s *auction.Auction) dto.AuctionMeta {
	m := dto.AuctionMeta{
		ID: s.ID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel,
		Status: string(s.Status), CreatedAt: s.CreatedAt,
	}
	if !s.EndedAt.IsZero() {
		t := s.EndedAt
		m.EndedAt = &t
	}
	if s.Winner != nil {
		m.Winner = winnerDTO(*s.Winner)
	}
	return m
}

func winnerDTO(w auction.Winner) *dto.Winner {
	return &dto.Winner{
		LotID: w.LotID, LotName: w.LotName, Total: w.Total, Effective: w.Effective, Method: string(w.Method),
		PoolTotal: w.PoolTotal, AtOrBelow: w.AtOrBelow, SpinSeq: w.SpinSeq,
	}
}

func timerDTO(t auction.Timer) dto.Timer {
	out := dto.Timer{State: string(t.State), RemainingMs: t.RemainingMs, RunMs: t.RunMs}
	if !t.EndsAt.IsZero() {
		out.EndsAtMs = t.EndsAt.UnixMilli()
	}
	if !t.RunningSince.IsZero() {
		out.RunningSinceMs = t.RunningSince.UnixMilli()
	}
	return out
}

func summaryDTO(r summaryRow) dto.AuctionSummary {
	out := dto.AuctionSummary{
		ID: r.ID, Name: r.Name, Type: r.Type, TypeLabel: r.TypeLabel, Status: r.Status,
		CreatedAt: r.CreatedAt, EndedAt: r.EndedAt, LotCount: r.LotCount, BidCount: r.BidCount, Total: r.Total,
	}
	if r.EndMethod != nil {
		w := &dto.Winner{
			LotID: r.WinnerLotID, LotName: r.WinnerName, Method: *r.EndMethod, Effective: r.WinnerEffective,
			PoolTotal: r.WinnerPool, AtOrBelow: r.WinnerAtOrBelow, SpinSeq: r.WinnerSpinSeq,
		}
		if r.WinnerTotal != nil {
			w.Total = *r.WinnerTotal
		}
		out.Winner = w
	}
	return out
}

// summaryFromState is the row of a just-created auction.
func summaryFromState(s auction.Summary) dto.AuctionSummary {
	return dto.AuctionSummary{
		ID: s.ID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel, Status: string(s.Status),
		CreatedAt: s.CreatedAt.UTC(),
	}
}

// participantIDs lists every participant referenced by bids in s.
func participantIDs(s *auction.Auction) []string {
	seen := map[string]bool{}
	var out []string
	add := func(bids []auction.Bid) {
		for _, b := range bids {
			if b.ParticipantID != "" && !seen[b.ParticipantID] {
				seen[b.ParticipantID] = true
				out = append(out, b.ParticipantID)
			}
		}
	}
	for _, l := range s.Lots {
		add(l.Bids)
	}
	add(s.Pending)
	return out
}

// textKeys lists the message keys of every bid in s.
func textKeys(s *auction.Auction) []string {
	seen := map[string]bool{}
	var out []string
	add := func(bids []auction.Bid) {
		for _, b := range bids {
			if k := dto.MessageKey(b); !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	for _, l := range s.Lots {
		add(l.Bids)
	}
	add(s.Pending)
	slices.Sort(out)
	return out
}

func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
