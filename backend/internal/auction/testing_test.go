package auction

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

// harness drives an auction through Decide/Apply the way the actor will, keeping the log.
type harness struct {
	t     testing.TB
	state Auction
	log   []Event
	ids   int
	now   time.Time
}

func newHarness(t testing.TB) *harness {
	return &harness{t: t, state: New("auc-1", "streamer-1", "games"), now: t0}
}

func (h *harness) ctx(actor Actor) DecideContext {
	return DecideContext{
		Now:   h.now,
		Actor: actor,
		NewID: func() string { h.ids++; return fmt.Sprintf("id-%03d", h.ids) },
	}
}

var (
	streamer = Actor{Kind: ActorStreamer, ID: "streamer-1", Permissions: AllPermissions}
	modA     = Actor{Kind: ActorModerator, ID: "mod-a", Permissions: PermEditLots | PermChangeAmounts}
	modB     = Actor{Kind: ActorModerator, ID: "mod-b", Permissions: PermEditLots | PermChangeAmounts | PermDelete | PermUndoOthers}
)

// do decides and applies cmd, failing the test on error. It returns the new events.
func (h *harness) do(actor Actor, cmd Command) []Event {
	h.t.Helper()
	events, err := h.try(actor, cmd)
	if err != nil {
		h.t.Fatalf("%T: %v", cmd, err)
	}
	return events
}

func (h *harness) try(actor Actor, cmd Command) ([]Event, error) {
	h.t.Helper()
	events, err := Decide(h.state, cmd, h.ctx(actor))
	if err != nil {
		return nil, err
	}
	h.applyAll(events)
	return events, nil
}

func (h *harness) undo(actor Actor, targets ...int64) ([]Event, error) {
	h.t.Helper()
	events, err := DecideUndo(h.state, h.log, targets, h.ctx(actor))
	if err != nil {
		return nil, err
	}
	h.applyAll(events)
	return events, nil
}

func (h *harness) applyAll(events []Event) {
	h.t.Helper()
	for _, e := range events {
		next, err := Apply(h.state, e)
		if err != nil {
			h.t.Fatalf("apply %s (seq %d): %v", e.Type, e.Seq, err)
		}
		if err := Check(next); err != nil {
			h.t.Fatalf("invariant broken after %s (seq %d): %v", e.Type, e.Seq, err)
		}
		h.state = next
		h.log = append(h.log, e)
		h.now = h.now.Add(time.Second)
	}
}

// placePaid places a paid (Twitch) bid on a lot the way an integration will in M3: as a
// BidPlaced event that no command produced. It returns the event.
func (h *harness) placePaid(rng *rand.Rand, lotID string) Event {
	h.t.Helper()
	h.ids++
	bid := Bid{
		ID: fmt.Sprintf("paid-%03d", h.ids), ParticipantID: fmt.Sprint("viewer-", rng.IntN(5)),
		Amount: int64(rng.IntN(900) + 1), Source: SourceTwitch, ExternalID: fmt.Sprint("redemption-", h.ids),
		CreatedAt: h.now, PlacedBy: "auto",
	}
	e := Event{
		Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: h.now,
		Actor: Actor{Kind: ActorIntegration}, Payload: BidPlaced{LotID: lotID, Bid: bid},
	}
	h.applyAll([]Event{e})
	return e
}

func (h *harness) lotByName(name string) Lot {
	h.t.Helper()
	for _, l := range h.state.Lots {
		if l.Name == name {
			return l
		}
	}
	h.t.Fatalf("no lot named %q in %v", name, lotNames(h.state))
	return Lot{}
}

func lotNames(s Auction) string {
	names := make([]string, len(s.Lots))
	for i, l := range s.Lots {
		names[i] = fmt.Sprintf("#%d %s=%d", l.Number, l.Name, l.Total)
	}
	return strings.Join(names, ", ")
}

// normalize removes differences that undo is allowed to leave behind: the sequence number
// moves forward and lot numbers are never reused. Empty and nil slices are equivalent.
func normalize(s Auction) Auction {
	s = s.Clone()
	s.Seq = 0
	s.NextLotNumber = 0
	if s.Pending == nil {
		s.Pending = []Bid{}
	}
	for i := range s.Lots {
		if s.Lots[i].Bids == nil {
			s.Lots[i].Bids = []Bid{}
		}
	}
	return s
}

// sortedByNumber orders lots by number, for comparisons where position may differ.
func sortedByNumber(s Auction) Auction {
	s = normalize(s)
	slices.SortFunc(s.Lots, func(a, b Lot) int { return a.Number - b.Number })
	return s
}
