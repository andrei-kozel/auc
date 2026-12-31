package engine

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// mem runs commands through the same Decide → differ path as the actor, without a
// database, and keeps a client copy folded from the ops (the reference applyOps).
type mem struct {
	t      testing.TB
	state  auction.Auction
	v      *view
	d      *differ
	log    []auction.Event
	rules  auction.TimerRules
	wheel  auction.WheelRules
	random func(n int64) (int64, error) // seeded: fixtures are reproducible
	now    time.Time
	nextID int
	client dto.AuctionState
	user   string
	self   string // the user's manual participant
	intake auction.IntakeRules
	actor  *auction.Actor // nil: the streamer
}

func newMem(t testing.TB, ents auction.Entitlements) *mem {
	t.Helper()
	m := &mem{
		t: t, now: time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC),
		user: "0193a000-0000-7000-8000-000000000001", self: "p-streamer",
		rules:  auction.TimerRules{InitialMs: 600_000},
		wheel:  auction.WheelRules{MinMs: 12_000, MaxMs: 12_000, Dividing: 1},
		random: auction.RandomFrom(rand.NewChaCha8([32]byte{'a', 'u', 'c'})),
	}
	m.v = &view{names: map[string]string{m.self: "Streamer"}, texts: map[string]string{},
		limits: dto.Limits{MaxBids: max(ents.MaxBids, auction.DefaultMaxBids), MaxLots: max(ents.MaxLots, auction.DefaultMaxLots)}}
	ev, err := auction.Create(auction.CreateParams{ID: "0193a000-0000-7000-8000-0000000000a1", StreamerID: m.user, Name: "Friday games", Type: "games"}, m.ctx())
	if err != nil {
		t.Fatal(err)
	}
	m.d = newDiffer(m.v, &m.state)
	if _, err := m.d.apply(&m.state, ev); err != nil {
		t.Fatal(err)
	}
	m.log = append(m.log, ev)
	m.client = m.v.state(&m.state)
	return m
}

func (m *mem) newID() string {
	m.nextID++
	return fmt.Sprintf("id-%04d", m.nextID)
}

func (m *mem) ctx() auction.DecideContext {
	actor := streamerActor(m.user)
	if m.actor != nil {
		actor = *m.actor
	}
	return auction.DecideContext{
		Now: m.now, Actor: actor, Rules: m.rules, ActorParticipantID: m.self,
		Log: m.log, NewID: m.newID, Wheel: m.wheel, Random: m.random, Intake: m.intake,
	}
}

// run decides one wire command and applies its events; it returns the live events (after a
// JSON round trip, as a client receives them) or the domain error.
func (m *mem) run(typ string, payload any) ([]dto.LiveEvent, error) {
	m.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		m.t.Fatal(err)
	}
	cmd, err := auction.DecodeCommand(typ, raw)
	if err != nil {
		return nil, err
	}
	return m.runCmd(cmd)
}

func (m *mem) runCmd(cmd auction.Command) ([]dto.LiveEvent, error) {
	m.t.Helper()
	if refs := auction.ParticipantRefs(cmd); len(refs) > 0 {
		ids := make([]string, len(refs))
		for i, r := range refs {
			ids[i] = "p-" + strings.TrimPrefix(r.Key, "name:")
			if _, ok := m.v.names[ids[i]]; !ok {
				m.v.names[ids[i]] = r.Nickname
			}
		}
		cmd = auction.BindParticipants(cmd, ids)
	}
	d, err := auction.DecideCommand(m.state, cmd, m.ctx())
	if err != nil {
		return nil, err
	}
	for _, t := range d.Texts {
		m.v.texts[t.BidID] = t.Message
	}
	var out []dto.LiveEvent
	for _, ev := range d.Events {
		ops, err := m.d.apply(&m.state, ev)
		if err != nil {
			m.t.Fatalf("apply %s: %v", ev.Type, err)
		}
		if err := auction.Check(m.state); err != nil {
			m.t.Fatalf("invariants after %s: %v", ev.Type, err)
		}
		m.log = append(m.log, ev)
		raw, err := json.Marshal(liveEvent(ev, ops))
		if err != nil {
			m.t.Fatal(err)
		}
		var le dto.LiveEvent
		if err := json.Unmarshal(raw, &le); err != nil {
			m.t.Fatal(err)
		}
		out = append(out, le)
	}
	return out, nil
}

// mustRun runs a command that must succeed.
func (m *mem) mustRun(typ string, payload any) []dto.LiveEvent {
	m.t.Helper()
	evs, err := m.run(typ, payload)
	if notImplemented(err) {
		m.t.Skipf("%s is not implemented in the domain yet", typ)
	}
	if err != nil {
		m.t.Fatalf("%s %+v: %v", typ, payload, err)
	}
	return evs
}

// sync folds events into the client copy and checks it against the server state.
func (m *mem) sync(events []dto.LiveEvent, what string) {
	m.t.Helper()
	m.client = applyOps(m.t, m.client, events)
	want := m.v.state(&m.state)
	g, _ := json.Marshal(normState(m.client))
	w, _ := json.Marshal(normState(want))
	if string(g) != string(w) {
		m.t.Fatalf("after %s the client state differs\n got: %s\nwant: %s", what, g, w)
	}
}

func (m *mem) lotIDs() []string { return lotIDs(m.state.Lots) }

func (m *mem) pendingIDs() []string { return bidIDs(m.state.Pending) }

// randomCommand picks a plausible wire command for the current state.
func (m *mem) randomCommand(r *rand.Rand) (string, any) {
	lots, pending := m.lotIDs(), m.pendingIDs()
	pick := func(ids []string) string {
		if len(ids) == 0 {
			return "missing"
		}
		return ids[r.IntN(len(ids))]
	}
	amount := func() int64 { return int64(r.IntN(500) + 1) }
	switch r.IntN(24) {
	case 0, 1, 2:
		return auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("Lot %d", r.IntN(1000)), Amount: int64(r.IntN(3)) * amount()}
	case 3:
		return auction.CmdLotRename, auction.RenameLot{LotID: pick(lots), Name: fmt.Sprintf("Renamed %d", r.IntN(1000))}
	case 4:
		return auction.CmdLotDelete, auction.DeleteLot{LotID: pick(lots)}
	case 5, 6:
		return auction.CmdLotAddCost, auction.AddCost{LotID: pick(lots), Amount: amount()}
	case 7:
		return auction.CmdLotSetAmount, auction.SetLotAmount{LotID: pick(lots), Amount: int64(r.IntN(800))}
	case 8:
		return auction.CmdLotPin, auction.PinLot{LotID: pick(lots), Pinned: r.IntN(2) == 0}
	case 9:
		var bp *int
		if r.IntN(3) > 0 {
			v := r.IntN(4000) + 1
			bp = &v
		}
		return auction.CmdLotLock, auction.LockLot{LotID: pick(lots), LockedBP: bp}
	case 10:
		return auction.CmdLotMerge, auction.MergeLots{TargetLotID: pick(lots), SourceLotIDs: []string{pick(lots)}}
	case 11:
		if r.IntN(4) == 0 {
			return auction.CmdLotsClear, auction.ClearLots{}
		}
		return auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeAppend, Reason: auction.ReplaceReasonImport,
			Lots: []auction.SavedLot{{Name: "Imported", Amount: amount()}, {Name: "Imported 2"}}}
	case 12:
		for _, l := range m.state.Lots {
			if len(l.Bids) > 0 {
				return auction.CmdBidRemove, auction.RemoveBid{LotID: l.ID, BidID: l.Bids[r.IntN(len(l.Bids))].ID}
			}
		}
		return auction.CmdBidRemove, auction.RemoveBid{LotID: pick(lots), BidID: "missing"}
	case 13, 14, 15:
		return auction.CmdQueueAdd, map[string]any{"nickname": fmt.Sprintf("viewer_%d", r.IntN(5)), "message": fmt.Sprintf("msg %d", r.IntN(100)), "amount": amount()}
	case 16, 17:
		return auction.CmdQueuePlace, auction.PlacePendingBid{BidID: pick(pending), LotID: pick(lots)}
	case 18:
		return auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: pick(pending), Name: fmt.Sprintf("From queue %d", r.IntN(100))}
	case 19:
		if len(pending) > 0 && len(lots) >= 2 {
			b := m.state.Pending[r.IntN(len(m.state.Pending))]
			first := b.Amount / 2
			return auction.CmdQueueSplit, auction.SplitBid{BidID: b.ID, Parts: []auction.SplitPart{{LotID: lots[0], Amount: first}, {LotID: lots[1], Amount: b.Amount - first}}}
		}
		return auction.CmdQueueDelete, auction.DeletePendingBid{BidID: pick(pending)}
	case 20:
		return auction.CmdQueueDelete, auction.DeletePendingBid{BidID: pick(pending)}
	case 21:
		switch r.IntN(4) {
		case 0:
			return auction.CmdTimerStart, auction.StartTimer{}
		case 1:
			return auction.CmdTimerPause, auction.PauseTimer{}
		case 2:
			return auction.CmdTimerAdd, auction.AddTime{DeltaMs: 30_000}
		}
		return auction.CmdTimerReset, auction.ResetTimer{}
	case 22:
		if r.IntN(2) == 0 {
			return auction.CmdAuctionRename, auction.RenameAuction{Name: fmt.Sprintf("Auction %d", r.IntN(100))}
		}
		return auction.CmdAuctionSetType, auction.SetAuctionType{Type: "movies"}
	}
	// undo of a recent event
	if n := len(m.log); n > 1 {
		return auction.CmdUndo, auction.Undo{Seqs: []int64{m.log[max(1, n-1-r.IntN(min(n-1, 5)))].Seq}}
	}
	return auction.CmdTimerStart, auction.StartTimer{}
}

// TestDiffMatchesStateUnderRandomCommands: for random command sequences, a client that only
// applies the ops always equals the server state, and no event needs the reset fallback.
func TestDiffMatchesStateUnderRandomCommands(t *testing.T) {
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 7))
			m := newMem(t, auction.Entitlements{})
			m.rules = auction.TimerRules{InitialMs: 600_000, ExtendOnNewLotMs: 30_000, ExtendOnLeaderChangeMs: 20_000, ExtendOnBidMs: 10_000}
			applied := map[string]int{}
			for i := range 300 {
				m.now = m.now.Add(time.Duration(r.IntN(3000)) * time.Millisecond)
				typ, payload := m.randomCommand(r)
				evs, err := m.run(typ, payload)
				if err != nil {
					if auction.CodeOf(err) == "" {
						t.Fatalf("step %d %s: non-domain error %v", i, typ, err)
					}
					continue
				}
				for _, e := range evs {
					applied[e.Type]++
				}
				m.sync(evs, fmt.Sprintf("step %d %s %+v", i, typ, payload))
			}
			if len(applied) < 10 {
				t.Fatalf("only %d event types exercised: %v", len(applied), applied)
			}
			t.Logf("events: %v", applied)
			if m.d.fallbacks != 0 {
				t.Fatalf("%d events needed the reset fallback", m.d.fallbacks)
			}
		})
	}
}

func TestManyOpsBecomeOneReset(t *testing.T) {
	m := newMem(t, auction.Entitlements{})
	lots := make([]auction.SavedLot, maxOps+20)
	for i := range lots {
		lots[i] = auction.SavedLot{Name: fmt.Sprintf("Lot %d", i)}
	}
	evs, err := m.run(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeAppend, Reason: auction.ReplaceReasonImport, Lots: lots})
	if err != nil {
		t.Fatalf("lots.replace: %v", err)
	}
	if len(evs) != 1 || len(evs[0].Ops) != 1 || evs[0].Ops[0].Op != dto.OpReset {
		t.Fatalf("got %d events, first with %d ops; want one reset", len(evs), len(evs[0].Ops))
	}
	m.sync(evs, "replace")
}

// paidInboxIDs are the inbox ids of the paid bids in the auction (queue and lots).
func (m *mem) paidInboxIDs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(bids []auction.Bid) {
		for _, b := range bids {
			if b.InboxID != "" && !seen[b.InboxID] {
				seen[b.InboxID] = true
				out = append(out, b.InboxID)
			}
		}
	}
	add(m.state.Pending)
	for _, l := range m.state.Lots {
		add(l.Bids)
	}
	return out
}

// randomPaidOrWheel is a random M2/M3 step: a paid bid arriving, a refund, a cancellation on
// Twitch, a removal with a paid choice or a wheel spin.
func (m *mem) randomPaidOrWheel(r *rand.Rand) (string, []dto.LiveEvent, error) {
	paid := m.paidInboxIDs()
	pickPaid := func() string {
		if len(paid) == 0 || r.IntN(8) == 0 {
			return "inbox-unknown"
		}
		return paid[r.IntN(len(paid))]
	}
	choice := []auction.PaidChoice{"", auction.PaidRefund, auction.PaidAccept}[r.IntN(3)]
	integration := func(cmd auction.Command) ([]dto.LiveEvent, error) {
		m.actor = &auction.Actor{Kind: auction.ActorIntegration, ID: "0193a000-0000-7000-8000-0000000000c1"}
		defer func() { m.actor = nil }()
		return m.runCmd(cmd)
	}
	switch r.IntN(9) {
	case 0, 1, 2:
		nick := fmt.Sprintf("twitch_%d", r.IntN(4))
		pid := "p-twitch-" + nick
		m.v.names[pid] = nick
		id := "inbox-" + m.newID()
		evs, err := integration(auction.ReceiveBidCommand(auction.IncomingBid{
			InboxID: id, ParticipantID: pid, Source: auction.SourceTwitch, ExternalID: "redemption-" + id,
			Amount: int64(r.IntN(500) + 1), ReceivedAt: m.now, Nickname: nick, Message: fmt.Sprintf("Lot %d", r.IntN(6)),
		}))
		return "receive", evs, err
	case 3:
		evs, err := m.runCmd(auction.RefundCommand([]string{pickPaid()}))
		return "refund", evs, err
	case 4:
		evs, err := integration(auction.CanceledOnTwitchCommand(pickPaid()))
		return "twitch canceled", evs, err
	case 5:
		for _, l := range m.state.Lots {
			for _, b := range l.Bids {
				if b.InboxID != "" {
					evs, err := m.run(auction.CmdBidRemove, auction.RemoveBid{LotID: l.ID, BidID: b.ID, PaidBids: choice})
					return "bid.remove paid", evs, err
				}
			}
		}
		evs, err := m.run(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: pickPaid(), PaidBids: choice})
		return "queue.delete paid", evs, err
	case 6:
		lots := m.lotIDs()
		if len(lots) == 0 {
			evs, err := m.run(auction.CmdLotsClear, auction.ClearLots{PaidBids: choice})
			return "lots.clear paid", evs, err
		}
		evs, err := m.run(auction.CmdLotDelete, auction.DeleteLot{LotID: lots[r.IntN(len(lots))], PaidBids: choice})
		return "lot.delete paid", evs, err
	}
	// The wheel: spins need an empty queue and a stopped timer, so this step first gets
	// there, one command at a time.
	switch {
	case len(m.state.Pending) > 0:
		evs, err := m.run(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: m.state.Pending[0].ID, PaidBids: auction.PaidAccept})
		return "queue.delete for a spin", evs, err
	case m.state.Timer.State == auction.TimerRunning:
		evs, err := m.run(auction.CmdTimerPause, auction.PauseTimer{})
		return "timer.pause for a spin", evs, err
	}
	m.now = m.now.Add(15 * time.Second) // past the previous spin
	typ, payload := auction.CmdWheelSpin, any(auction.WheelSpin{})
	lots := m.lotIDs()
	switch {
	case r.IntN(4) == 0:
		typ, payload = auction.CmdWheelStart, auction.WheelStart{Format: []string{"dropout", "dropoutClassic", "battle"}[r.IntN(3)], Show: 2 + r.IntN(5)}
	case r.IntN(12) == 0:
		typ, payload = auction.CmdWheelCancel, auction.WheelCancel{}
	case r.IntN(8) == 0 && len(lots) > 0:
		typ, payload = auction.CmdWheelExclude, auction.WheelExclude{LotID: lots[r.IntN(len(lots))], Out: r.IntN(2) == 0}
	case m.wheel.Verifiable && m.state.Seal == nil:
		typ, payload = auction.CmdWheelSeal, auction.WheelSeal{}
	}
	evs, err := m.run(typ, payload)
	return typ, evs, err
}

// M3 review test gap: the M2 wheel and M3 paid-bid events keep the client equal to the
// server under random sequences mixed with the M1 commands (no reset fallback).
func TestDiffMatchesStateUnderRandomPaidAndWheelCommands(t *testing.T) {
	applied := map[string]int{} // over all seeds
	for seed := range uint64(30) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 11))
			m := newMem(t, auction.Entitlements{})
			m.rules = auction.TimerRules{InitialMs: 600_000, ExtendOnBidMs: 10_000}
			m.intake = auction.IntakeRules{AutoAdd: auction.AutoAddWhenMatches, NameFrom: auction.NameFromMessage}
			m.wheel.Verifiable = seed%2 == 0
			for i := range 300 {
				m.now = m.now.Add(time.Duration(r.IntN(3000)) * time.Millisecond)
				var (
					what string
					evs  []dto.LiveEvent
					err  error
				)
				if r.IntN(2) == 0 {
					var payload any
					what, payload = m.randomCommand(r)
					evs, err = m.run(what, payload)
				} else {
					what, evs, err = m.randomPaidOrWheel(r)
				}
				if err != nil {
					if auction.CodeOf(err) == "" {
						t.Fatalf("step %d %s: non-domain error %v", i, what, err)
					}
					continue
				}
				for _, e := range evs {
					applied[e.Type]++
				}
				m.sync(evs, fmt.Sprintf("step %d %s", i, what))
				wantNoSecrets(t, &m.state, evs, m.v.state(&m.state))
			}
			m.wheel.Verifiable = false
			for m.state.Game != nil && !m.state.Game.Over() {
				m.sync(m.mustRun(auction.CmdWheelCancel, auction.WheelCancel{}), "finale wheel.cancel")
			}
			// The end: a spin on a lot with an amount, confirmed at once.
			finale := []struct {
				typ     string
				payload func() any
			}{
				{auction.CmdLotAdd, func() any { return auction.AddLot{Name: "Finale", Amount: 10} }},
				{auction.CmdWheelSpin, func() any { m.now = m.now.Add(15 * time.Second); return auction.WheelSpin{} }},
				{auction.CmdWheelConfirm, func() any { return auction.WheelConfirm{SpinSeq: m.state.Spin.Seq} }},
			}
			for len(m.state.Pending) > 0 {
				m.sync(m.mustRun(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: m.state.Pending[0].ID, PaidBids: auction.PaidAccept}), "finale queue.delete")
			}
			if m.state.Timer.State == auction.TimerRunning {
				m.sync(m.mustRun(auction.CmdTimerPause, auction.PauseTimer{}), "finale timer.pause")
			}
			for _, f := range finale {
				evs := m.mustRun(f.typ, f.payload())
				for _, e := range evs {
					applied[e.Type]++
				}
				m.sync(evs, "finale "+f.typ)
			}
			if m.d.fallbacks != 0 {
				t.Fatalf("%d events needed the reset fallback", m.d.fallbacks)
			}
		})
	}
	for _, typ := range []auction.EventType{auction.EventBidQueued, auction.EventBidPlaced, auction.EventPaidBidsRemoved,
		auction.EventWheelSpun, auction.EventWheelGameStarted, auction.EventWheelGameCancelled, auction.EventWheelLotExcluded,
		auction.EventWheelSealed, auction.EventAuctionEnded} {
		if applied[string(typ)] == 0 {
			t.Errorf("no %s exercised: %v", typ, applied)
		}
	}
	t.Logf("events: %v", applied)
}
