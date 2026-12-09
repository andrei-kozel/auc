package auction

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

// harness drives an auction through DecideCommand/Apply the way the actor does, keeping the
// log. It starts from AuctionCreated (seq 1), like production.
type harness struct {
	t     testing.TB
	state Auction
	log   []Event
	ids   int
	now   time.Time
	rules TimerRules
	ent   Entitlements
	texts []BidText
	saves [][]SavedLot
	// step is how far the clock moves after each applied command (default 1 s).
	step time.Duration
	// wheel and random feed wheel.spin: the streamer's wheel rules and a seeded source
	// through the production sampler (RandomFrom over ChaCha8).
	wheel  WheelRules
	random func(n int64) (int64, error)
	// intake is the streamer's auto-add rules for receiveBid (M3).
	intake IntakeRules
	// redemptions collects Decision.Redemptions of every applied command.
	redemptions []RedemptionRequest
}

// seededRandom is the production sampler over a deterministic ChaCha8 stream.
func seededRandom(seed uint64) func(n int64) (int64, error) {
	var key [32]byte
	for i := range 8 {
		key[i] = byte(seed >> (8 * i))
	}
	return RandomFrom(rand.NewChaCha8(key))
}

func newHarness(t testing.TB) *harness {
	h := &harness{t: t, now: t0, step: time.Second, rules: TimerRules{InitialMs: 60_000}, random: seededRandom(1)}
	ev, err := Create(CreateParams{ID: "auc-1", StreamerID: "streamer-1", Name: "Test", Type: "games"}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	h.applyAll([]Event{ev})
	h.tick()
	return h
}

func (h *harness) ctx(actor Actor) DecideContext {
	pid := "p-auto"
	if actor.ID != "" {
		pid = "p-" + actor.ID
	}
	return DecideContext{
		Now:                h.now,
		Actor:              actor,
		Entitlements:       h.ent,
		Rules:              h.rules,
		Wheel:              h.wheel,
		Intake:             h.intake,
		Random:             h.random,
		ActorParticipantID: pid,
		Log:                h.log,
		NewID:              func() string { h.ids++; return fmt.Sprintf("id-%03d", h.ids) },
	}
}

var (
	streamer = Actor{Kind: ActorStreamer, ID: "streamer-1", Permissions: AllPermissions}
	system   = Actor{Kind: ActorSystem, Permissions: AllPermissions}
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
	// Like the engine: resolve the participants the command names, then bind their ids.
	if refs := ParticipantRefs(cmd); refs != nil {
		ids := make([]string, len(refs))
		for i, r := range refs {
			ids[i] = "p-" + r.Key
		}
		cmd = BindParticipants(cmd, ids)
	}
	// Like the engine: read the history a rollback needs (outside the actor there).
	if n, ok := HistoryNeeded(cmd); ok {
		if in, err := PrepareRollback(Auction{}, n, eventsOf(h.log)); err == nil {
			cmd = BindHistory(cmd, in)
		}
	}
	given := h.state.Clone()
	d, err := DecideCommand(h.state, cmd, h.ctx(actor))
	if !reflect.DeepEqual(given, h.state) {
		h.t.Fatalf("%T: DecideCommand changed the state it was given", cmd)
	}
	if err != nil {
		return nil, err
	}
	h.texts = append(h.texts, d.Texts...)
	h.redemptions = append(h.redemptions, d.Redemptions...)
	if d.Autosave != nil {
		h.saves = append(h.saves, d.Autosave)
	}
	h.applyAll(d.Events)
	h.tick()
	return d.Events, nil
}

func (h *harness) undo(actor Actor, targets ...int64) ([]Event, error) {
	h.t.Helper()
	return h.try(actor, Undo{Seqs: targets})
}

func (h *harness) tick() { h.now = h.now.Add(h.step) }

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
		if err := checkTouches(h.state, next, e); err != nil {
			h.t.Fatalf("touches incomplete (seq %d): %v", e.Seq, err)
		}
		h.state = next
		h.log = append(h.log, e)
	}
	// Caps hold after every command; a command may pass through a state above one between
	// its events (an undo, a lots.replace whose paid bids leave last).
	if len(events) == 0 {
		return
	}
	if limit := h.ent.maxBids(); h.state.BidCount > limit {
		h.t.Fatalf("bid cap broken after %s: %d > %d", events[len(events)-1].Type, h.state.BidCount, limit)
	}
	if limit := h.ent.maxLots(); len(h.state.Lots) > limit {
		h.t.Fatalf("lot cap broken after %s: %d > %d", events[len(events)-1].Type, len(h.state.Lots), limit)
	}
}

// inject applies a hand-built event (e.g. a paid bid as an integration would place it in
// M3) with the next seq.
// placePaid places a paid (Twitch) bid on a lot the way an integration may from M3: as a
// BidPlaced event that no command produced. It returns the event. (From main, M0 review H9.)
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

// isPaidArrival reports an event that brought a paid bid in from outside: a paid BidPlaced
// (straight onto a lot) or a paid BidQueued (into the queue, as the M3 inbox will). Neither
// is invertible (M0 review H9, M1 review H1).
func isPaidArrival(e Event) bool {
	if e.Causation != 0 {
		return false
	}
	switch p := e.Payload.(type) {
	case BidPlaced:
		return p.Bid.Source != SourceManual
	case BidQueued:
		return p.Bid.Source != SourceManual
	}
	return false
}

func (h *harness) inject(p Payload) {
	h.t.Helper()
	h.applyAll([]Event{{Seq: h.state.Seq + 1, Type: p.EventType(), V: 1, At: h.now, Actor: Actor{Kind: ActorIntegration}, Payload: p}})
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

func (h *harness) addLot(name string, amount int64) Lot {
	h.t.Helper()
	ev := h.do(streamer, AddLot{Name: name, Amount: amount})
	l, _ := h.state.Lot(ev[0].Payload.(LotAdded).Lot.ID)
	return l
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
	if s.Lots == nil {
		s.Lots = []Lot{}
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

func ptr[T any](v T) *T { return &v }
