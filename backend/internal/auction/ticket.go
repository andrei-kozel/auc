package auction

import (
	"slices"
	"time"
)

// TicketUpdate is what a command did to a ticket of verifiable random (m7-wheels-design §4);
// the engine writes it in the commit transaction (Decision.Tickets).
type TicketUpdate struct {
	Seal      Seal
	New       bool        // made by this command: Seal.Seed must not be stored yet
	Draw      *TicketDraw // what the seal is used for, when that changed
	OpenAt    time.Time   // when the seed and the result may be shown; zero = not yet
	Cancelled bool        // the game was given up
}

// TicketDraw is what a seal was used for, as stored. It holds no lot names.
type TicketDraw struct {
	Format string       `json:"format"` // "normal" or a Format
	Group  int          `json:"group,omitempty"`
	Show   int          `json:"show,omitempty"`
	Slots  []TicketSlot `json:"slots"`            // as the spin or game started
	Out    []string     `json:"out,omitempty"`    // games: keys out, first to last
	Winner string       `json:"winner,omitempty"` // key
	// Drawn are the numbers drawn, in order, each below the total it was drawn from. With only
	// the winner to compare, changed weights would pass whenever they hit the same lot.
	Drawn []int64 `json:"drawn,omitempty"`
}

// TicketSlot is a lot of a TicketDraw.
type TicketSlot struct {
	Key    string `json:"key"`
	Number int    `json:"number"`
	Weight int64  `json:"weight"`
}

// ticketUpdates lists what events, decided on s, do to tickets.
func ticketUpdates(s *Auction, events []Event) []TicketUpdate {
	var out []TicketUpdate
	made := func(next *Seal) {
		if next != nil {
			out = append(out, TicketUpdate{Seal: *next, New: true})
		}
	}
	draw := func(format string, slots []WheelSlot) *TicketDraw {
		d := &TicketDraw{Format: format, Slots: make([]TicketSlot, len(slots))}
		for i, sl := range slots {
			d.Slots[i] = TicketSlot{Key: sl.Key, Weight: sl.Weight}
			if j := s.LotIndex(sl.Key); j >= 0 {
				d.Slots[i].Number = s.Lots[j].Number
			}
		}
		return d
	}
	gameDraw := func(g Game) *TicketDraw {
		d := draw(string(g.Format), g.Slots)
		d.Group, d.Show = g.Group, g.Show
		return d
	}
	for _, e := range events {
		switch p := e.Payload.(type) {
		case WheelSealed:
			made(&p.Seal)
		case WheelGameStarted:
			if p.Game.Seal != nil {
				out = append(out, TicketUpdate{Seal: *p.Game.Seal, Draw: gameDraw(p.Game)})
			}
			made(p.Next)
		case WheelSpun:
			if seal := p.Spin.Seal; seal != nil {
				u := TicketUpdate{Seal: *seal, OpenAt: p.Spin.EndsAt()}
				if p.Spin.Game == "" {
					u.Draw = draw("normal", p.Spin.Slots)
					u.Draw.Winner, u.Draw.Drawn = p.Spin.Slots[p.Spin.WinnerIndex].Key, []int64{p.Spin.Ticket}
				} else if g, err := s.Game.Play(p.Spin); err == nil { // decided from the same game
					u.Draw = gameDraw(g)
					u.Draw.Out, u.Draw.Winner, u.Draw.Drawn = slices.Clone(g.Out), g.Left[0].Key, g.drawn(*seal)
				}
				out = append(out, u)
			}
			made(p.Next)
		case WheelGameCancelled:
			if s.Game != nil && !s.Game.Over() && p.Seal != nil {
				out = append(out, TicketUpdate{Seal: *p.Seal, OpenAt: e.At, Cancelled: true})
			}
		case AuctionEnded:
			if g := s.Game; g != nil && !g.Over() && g.Seal != nil {
				out = append(out, TicketUpdate{Seal: *g.Seal, OpenAt: e.At, Cancelled: true})
			}
		}
	}
	return out
}
