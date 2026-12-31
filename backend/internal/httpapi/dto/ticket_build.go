package dto

import (
	"strconv"

	"auc/backend/internal/history"
)

// NewWheelTicket builds the public ticket. names are the lots' public names, nil when the
// streamer's page does not show the auction.
func NewWheelTicket(t history.TicketRow, names map[string]string) WheelTicket {
	state := func(used, open, cancelled bool) string {
		switch {
		case cancelled:
			return TicketCancelled
		case open:
			return TicketDone
		case used:
			return TicketPlaying
		case t.AuctionEnded:
			return TicketUnused
		}
		return TicketWaiting
	}
	out := WheelTicket{ID: t.ID, N: t.N, State: state(t.Used, t.Open, t.Cancelled), Hash: t.Hash, Seed: t.Seed,
		CreatedAt: t.CreatedAt.UTC(), Tickets: make([]TicketRef, len(t.Siblings))}
	for i, s := range t.Siblings {
		out.Tickets[i] = TicketRef{ID: s.ID, N: s.N, State: state(s.Used, s.Open, s.Cancelled)}
	}
	if names != nil {
		out.Handle, out.Auction = t.Handle, t.AuctionID
	}
	if d := t.Draw; d != nil {
		out.Draw = &TicketDraw{Format: d.Format, Group: d.Group, Show: d.Show, Winner: d.Winner,
			Slots: make([]TicketSlot, len(d.Slots)), Out: append([]string{}, d.Out...), Drawn: make([]string, len(d.Drawn))}
		for i, n := range d.Drawn {
			out.Draw.Drawn[i] = strconv.FormatInt(n, 10)
		}
		for i, s := range d.Slots {
			out.Draw.Slots[i] = TicketSlot{Key: s.Key, Number: s.Number, Name: names[s.Key], Weight: strconv.FormatInt(s.Weight, 10)}
		}
	}
	return out
}
