package engine

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

var update = flag.Bool("update", false, "rewrite the golden ops fixtures in testdata/ops")

// opsScenario is one golden fixture for the client (m1-design §6.5): setup builds the
// state before, act issues the commands whose events the file holds.
type opsScenario struct {
	file, name string
	setup      func(m *mem)
	act        func(m *mem) []dto.LiveEvent
}

func (m *mem) lot(name string) string {
	for _, l := range m.state.Lots {
		if l.Name == name {
			return l.ID
		}
	}
	m.t.Fatalf("no lot %q", name)
	return ""
}

func (m *mem) queue(nick, msg string, amount int64) string {
	m.mustRun(auction.CmdQueueAdd, map[string]any{"nickname": nick, "message": msg, "amount": amount})
	return m.state.Pending[len(m.state.Pending)-1].ID
}

// wheelTable is lots 100/200/700 (slices of 10/20/70 %), as in the M2-01 QA steps.
func wheelTable(m *mem) {
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100})
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Hades II", Amount: 200})
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Celeste", Amount: 700})
}

// spun is wheelTable and one spin, with the clock past the spin's end.
func spun(m *mem) {
	wheelTable(m)
	m.mustRun(auction.CmdWheelSpin, auction.WheelSpin{})
	m.now = m.state.Spin.EndsAt()
}

func seqs(evs ...[]dto.LiveEvent) []dto.LiveEvent {
	var out []dto.LiveEvent
	for _, e := range evs {
		out = append(out, e...)
	}
	return out
}

func tableWithQueueBids(m *mem) {
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100})
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Hades II"})
	m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: m.queue("viewer_one", "silksong pls", 300), LotID: m.lot("Hades II")})
	m.queue("viewer_two", "elden ring", 50)
}

// receive delivers a paid bid as the Twitch integration would (Deliver), with the intake
// rules set on m; the viewer's name and message are known to the view as after ingest.
func (m *mem) receive(id, nick, msg string, amount int64) []dto.LiveEvent {
	m.t.Helper()
	pid := "p-twitch-" + nick
	m.v.names[pid] = nick
	m.actor = &auction.Actor{Kind: auction.ActorIntegration, ID: "0193a000-0000-7000-8000-0000000000c1"}
	defer func() { m.actor = nil }()
	evs, err := m.runCmd(auction.ReceiveBidCommand(auction.IncomingBid{
		InboxID: id, ParticipantID: pid, Source: auction.SourceTwitch, ExternalID: "redemption-" + id,
		Amount: amount, ReceivedAt: m.now, Nickname: nick, Message: msg,
	}))
	if err != nil {
		m.t.Fatalf("receive %s: %v", id, err)
	}
	return evs
}

// paidTable is Silksong (manual 100, a placed queue entry of 300 and a placed redemption of
// 500), Hades II (a redemption of 200), and viewer_two's queue entry.
func paidTable(m *mem) {
	tableWithQueueBids(m)
	m.receive("inbox-1", "twitch_viewer", "silksong!", 500)
	m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: "inbox-1", LotID: m.lot("Silksong")})
	m.receive("inbox-2", "other_viewer", "", 200)
	m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: "inbox-2", LotID: m.lot("Hades II")})
}

var paidScenarios = []opsScenario{
	{"receive_queue", "a channel-point redemption arrives (auto-add never: queue)",
		func(m *mem) { m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100}) },
		func(m *mem) []dto.LiveEvent { return m.receive("inbox-1", "twitch_viewer", "silksong pls", 500) }},
	{"receive_auto_place", "a redemption joins the lot its message names (auto-add when matches)",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100})
			m.intake = auction.IntakeRules{AutoAdd: auction.AutoAddWhenMatches, NameFrom: auction.NameFromMessage}
		},
		func(m *mem) []dto.LiveEvent { return m.receive("inbox-1", "twitch_viewer", "  SILKSONG ", 500) }},
	{"receive_auto_create", "a redemption creates the lot its message names (auto-add always)",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100})
			m.intake = auction.IntakeRules{AutoAdd: auction.AutoAddAlways, NameFrom: auction.NameFromMessage}
		},
		func(m *mem) []dto.LiveEvent { return m.receive("inbox-1", "twitch_viewer", "Hades II", 500) }},
	{"queue_delete_paid_refund", "delete a queued redemption with Refund points",
		func(m *mem) {
			m.queue("viewer_one", "silksong pls", 300)
			m.receive("inbox-1", "twitch_viewer", "elden ring", 500)
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: "inbox-1", PaidBids: auction.PaidRefund})
		}},
	{"bid_remove_split_part_accept", "remove one part of a split redemption without refund (all parts leave)",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Game A", Amount: 10})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Game B"})
			m.receive("inbox-1", "twitch_viewer", "30 Game A, 70 Game B", 100)
			m.mustRun(auction.CmdQueueSplit, auction.SplitBid{BidID: "inbox-1", Parts: []auction.SplitPart{
				{LotID: m.lot("Game A"), Amount: 30}, {LotID: m.lot("Game B"), Amount: 70}}})
		},
		func(m *mem) []dto.LiveEvent {
			part := m.state.Lots[0].Bids[1].ID
			return m.mustRun(auction.CmdBidRemove, auction.RemoveBid{LotID: m.lot("Game A"), BidID: part, PaidBids: auction.PaidAccept})
		}},
	{"lot_delete_paid_and_manual", "delete a lot with manual, queue and paid bids (Remove without refund)", paidTable,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotDelete, auction.DeleteLot{LotID: m.lot("Silksong"), PaidBids: auction.PaidAccept})
		}},
	{"clear_all_paid", "clear all with paid bids (Refund points)", paidTable,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotsClear, auction.ClearLots{PaidBids: auction.PaidRefund})
		}},
}

// checked is a paid bid whose AI check waits for its result.
func checked(m *mem) {
	m.intake = auction.IntakeRules{AutoAdd: auction.AutoAddAlways, NameFrom: auction.NameFromMessage, AI: auction.AIIntake{On: true}}
	m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100})
	m.receive("inbox-1", "twitch_viewer", "хадес", 500)
}

func (m *mem) finishCheck(id string, c auction.BidCheck) []dto.LiveEvent {
	m.t.Helper()
	m.actor = &auction.Actor{Kind: auction.ActorAI}
	defer func() { m.actor = nil }()
	evs, err := m.runCmd(auction.ApplyCheckCommand(id, m.state.Checks[id].Run, c, nil))
	if err != nil {
		m.t.Fatal(err)
	}
	return evs
}

func checkResult(route auction.CheckRoute, score int) auction.BidCheck {
	hades := auction.CheckItem{ID: "wd-Q1", Title: "Hades", Type: "games", Year: 2020,
		Links: []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1145360"}}}
	return auction.BidCheck{
		State: auction.CheckDone, Route: route, Score: score, Item: &hades, RulesHash: "h1",
		Candidates: []auction.CheckItem{hades, {ID: "wd-Q2", Title: "Hades II", Type: "games", Year: 2025}},
		Verdicts: []auction.CheckVerdict{{RuleID: "r1", Text: "Not a horror game", Hard: true, Result: "pass"},
			{RuleID: "r2", Text: "Shorter than 30 hours", Result: "partly", Estimate: true, Value: "about 25 h"}},
	}
}

var checkScenarios = []opsScenario{
	{"check_starts", "a redemption arrives and AI checks it (bid.add with its check)",
		func(m *mem) {
			m.intake = auction.IntakeRules{NameFrom: auction.NameFromMessage, AI: auction.AIIntake{On: true}}
		},
		func(m *mem) []dto.LiveEvent { return m.receive("inbox-1", "twitch_viewer", "хадес", 500) }},
	{"check_review", "a result for review (bid.check)", checked,
		func(m *mem) []dto.LiveEvent { return m.finishCheck("inbox-1", checkResult(auction.RouteReview, 6)) }},
	{"check_adds", "a high score creates the lot", checked,
		func(m *mem) []dto.LiveEvent { return m.finishCheck("inbox-1", checkResult(auction.RouteAdd, 9)) }},
	{"check_override_undo", "a person's score, then its undo",
		func(m *mem) { checked(m); m.finishCheck("inbox-1", checkResult(auction.RouteReview, 6)) },
		func(m *mem) []dto.LiveEvent {
			a := m.mustRun(auction.CmdAIOverride, auction.OverrideCheck{BidID: "inbox-1", Score: 9})
			return seqs(a, m.mustRun(auction.CmdUndo, auction.Undo{Seqs: []int64{m.state.Seq}}))
		}},
	{"check_recheck_undo", "the first check of an unchecked bid, undone (check absent)",
		func(m *mem) {
			m.receive("inbox-1", "twitch_viewer", "хадес", 500)
			m.intake.AI.On = true
		},
		func(m *mem) []dto.LiveEvent {
			a := m.mustRun(auction.CmdAIRecheck, auction.RecheckBid{BidID: "inbox-1"})
			return seqs(a, m.mustRun(auction.CmdUndo, auction.Undo{Seqs: []int64{m.state.Seq}}))
		}},
}

var opsScenarios = append(append(slices.Clone(paidScenarios), checkScenarios...), []opsScenario{
	{"add_lot_with_amount", "add lot with amount",
		func(m *mem) { m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100}) },
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Hades II", Amount: 50})
		}},
	{"rename_lot", "rename",
		func(m *mem) { m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong"}) },
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotRename, auction.RenameLot{LotID: m.lot("Silksong"), Name: "Hollow Knight: Silksong"})
		}},
	{"delete_lot_with_queue_bids", "delete lot with queue bids (queue bid returns, manual bid is discarded)",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong"})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Hades II", Amount: 200})
			m.queue("viewer_two", "elden ring", 100)
			m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: m.queue("viewer_one", "silksong pls", 300), LotID: m.lot("Silksong")})
			m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: m.lot("Silksong"), Amount: 50})
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotDelete, auction.DeleteLot{LotID: m.lot("Silksong")})
		}},
	{"queue_add_place_delete", "queue add, place and delete",
		func(m *mem) { m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong"}) },
		func(m *mem) []dto.LiveEvent {
			a := m.mustRun(auction.CmdQueueAdd, map[string]any{"nickname": "viewer_one", "message": "silksong pls", "amount": 300})
			first := m.state.Pending[0].ID
			b := m.mustRun(auction.CmdQueueAdd, map[string]any{"nickname": "viewer_two", "message": "", "amount": 20})
			second := m.state.Pending[1].ID
			c := m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: first, LotID: m.lot("Silksong")})
			d := m.mustRun(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: second})
			return seqs(a, b, c, d)
		}},
	{"create_lot_from_bid", "create lot from a queue bid",
		func(m *mem) { m.queue("viewer_one", "silksong pls", 300) },
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: m.state.Pending[0].ID, Name: "Silksong"})
		}},
	{"split_bid", "split a queue bid into two lots",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Game A"})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Game B", Amount: 10})
			m.queue("viewer_one", "30 Game A, 70 Game B", 100)
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdQueueSplit, auction.SplitBid{BidID: m.state.Pending[0].ID, Parts: []auction.SplitPart{
				{LotID: m.lot("Game A"), Amount: 30}, {LotID: m.lot("Game B"), Amount: 70}}})
		}},
	{"merge_lots", "merge two lots into a third",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 100})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "B", Amount: 50})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "C", Amount: 30})
			m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: m.queue("viewer_one", "", 5), LotID: m.lot("C")})
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotMerge, auction.MergeLots{TargetLotID: m.lot("A"), SourceLotIDs: []string{m.lot("B"), m.lot("C")}})
		}},
	{"lock_effective_changes", "lock with other lots locked (effective of an untouched lot changes)",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 100})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "B", Amount: 300})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "C", Amount: 100})
			bp := 2500
			m.mustRun(auction.CmdLotLock, auction.LockLot{LotID: m.lot("A"), LockedBP: &bp})
		},
		func(m *mem) []dto.LiveEvent {
			bp := 2500
			return m.mustRun(auction.CmdLotLock, auction.LockLot{LotID: m.lot("C"), LockedBP: &bp})
		}},
	{"clear_all", "clear all (queue bids return to the queue)", tableWithQueueBids,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdLotsClear, auction.ClearLots{}) }},
	{"undo_clear", "undo of clear all",
		func(m *mem) { tableWithQueueBids(m); m.mustRun(auction.CmdLotsClear, auction.ClearLots{}) },
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdUndo, auction.Undo{Seqs: []int64{m.state.Seq}})
		}},
	{"load_replace", "load a save (replace)", tableWithQueueBids,
		func(m *mem) []dto.LiveEvent {
			bp := 3000
			return m.mustRun(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeReplace, Reason: auction.ReplaceReasonLoad, SourceName: "Friday",
				Lots: []auction.SavedLot{{Name: "Elden Ring", Amount: 500, Pinned: true}, {Name: "Celeste", LockedBP: &bp}}})
		}},
	{"import_append", "import lots (append)", tableWithQueueBids,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeAppend, Reason: auction.ReplaceReasonImport,
				Lots: []auction.SavedLot{{Name: "Elden Ring", Amount: 500}, {Name: "Celeste"}}})
		}},
	{"timer_start_pause", "timer start and pause", nil,
		func(m *mem) []dto.LiveEvent {
			a := m.mustRun(auction.CmdTimerStart, auction.StartTimer{})
			m.now = m.now.Add(90 * time.Second)
			return seqs(a, m.mustRun(auction.CmdTimerPause, auction.PauseTimer{}))
		}},
	{"timer_extend", "auto-extend on a new lot",
		func(m *mem) {
			m.rules.ExtendOnNewLotMs = 30_000
			m.mustRun(auction.CmdTimerSet, auction.SetTime{RemainingMs: 60_000})
			m.mustRun(auction.CmdTimerStart, auction.StartTimer{})
			m.now = m.now.Add(10 * time.Second)
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Late entry"})
		}},
	{"timer_ended", "timer runs out (TimerEnded)",
		func(m *mem) {
			m.mustRun(auction.CmdTimerSet, auction.SetTime{RemainingMs: 5_000})
			m.mustRun(auction.CmdTimerStart, auction.StartTimer{})
			m.now = m.now.Add(6 * time.Second)
		},
		func(m *mem) []dto.LiveEvent {
			evs, err := m.runCmd(auction.ExpireTimerCommand())
			if err != nil {
				m.t.Fatal(err)
			}
			return evs
		}},
	{"end_auction", "end the auction with the top lot",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 300})
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Hades II", Amount: 100})
			m.mustRun(auction.CmdTimerStart, auction.StartTimer{})
		},
		func(m *mem) []dto.LiveEvent {
			top := m.lot("Silksong")
			return m.mustRun(auction.CmdAuctionEnd, auction.EndAuction{WinnerLotID: &top})
		}},
	{"wheel_spin", "spin the auction wheel (spin op; lots unchanged)", wheelTable,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdWheelSpin, auction.WheelSpin{}) }},
	{"wheel_respin", "spin again after the first spin stopped (prevStopPos/prevTotal set)", spun,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdWheelSpin, auction.WheelSpin{}) }},
	{"wheel_stale_after_lot_change", "a lot amount changes after a spin (spin.current → false)", spun,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: m.lot("Silksong"), Amount: 50})
		}},
	{"wheel_rename_keeps_current", "a renamed lot keeps the spin current (slot name follows)", spun,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotRename, auction.RenameLot{LotID: m.lot("Hades II"), Name: "Hades 2"})
		}},
	{"wheel_undo_restores_current", "undo restores the spun weights (spin.current → true)",
		func(m *mem) {
			spun(m)
			m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: m.lot("Silksong"), Amount: 50})
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdUndo, auction.Undo{Seqs: []int64{m.state.Seq}})
		}},
	{"wheel_confirm", "confirm the spin: the auction ends with method wheel", spun,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdWheelConfirm, auction.WheelConfirm{SpinSeq: m.state.Spin.Seq})
		}},
	{"wheel_exclude", "a lot is taken off the wheel (wheel.out; the spin goes stale)", spun,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdWheelExclude, auction.WheelExclude{LotID: m.lot("Silksong"), Out: true})
		}},
	{"wheel_seal", "a seal is prepared (op seal)", wheelTable,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdWheelSeal, auction.WheelSeal{}) }},
	{"game_dropout_start", "a verifiable dropout starts (op game, next seal)",
		func(m *mem) {
			wheelTable(m)
			m.wheel.Verifiable = true
			m.mustRun(auction.CmdWheelSeal, auction.WheelSeal{})
		},
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdWheelStart, auction.WheelStart{Format: "dropout"})
		}},
	{"game_battle_round", "a battle round (op game.round, then spin)", battling,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdWheelSpin, auction.WheelSpin{}) }},
	{"game_stale", "a lot changes during a game (game.current → false)", battling,
		func(m *mem) []dto.LiveEvent {
			return m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: m.lot("Silksong"), Amount: 50})
		}},
	{"game_cancel", "the game is given up (op game without a game)", battling,
		func(m *mem) []dto.LiveEvent { return m.mustRun(auction.CmdWheelCancel, auction.WheelCancel{}) }},
	{"reset_over_500_ops", "an event with more than 500 ops arrives as one reset",
		func(m *mem) {
			m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: "Target"})
			for i := range auction.MaxMergeSources {
				m.mustRun(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("Source %02d", i)})
				id := m.lot(fmt.Sprintf("Source %02d", i))
				for range 10 {
					m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: id, Amount: 1})
				}
			}
		},
		func(m *mem) []dto.LiveEvent {
			var sources []string
			for _, l := range m.state.Lots[1:] {
				sources = append(sources, l.ID)
			}
			return m.mustRun(auction.CmdLotMerge, auction.MergeLots{TargetLotID: m.lot("Target"), SourceLotIDs: sources})
		}},
}...)

// TestOpsFixtures writes (with -update) or checks the golden fixtures the frontend's
// applyOps test reads. Run `go test ./internal/engine -run TestOpsFixtures -update`.
func TestOpsFixtures(t *testing.T) {
	for _, sc := range opsScenarios {
		t.Run(sc.file, func(t *testing.T) {
			m := newMem(t, auction.Entitlements{})
			if sc.setup != nil {
				sc.setup(m)
			}
			before := m.v.state(&m.state)
			m.client = before
			events := sc.act(m)
			after := m.v.state(&m.state)
			m.sync(events, sc.file)
			writeFixture(t, sc.file, opsFixture{Name: sc.name, Before: before, Events: events, After: after})
			if maskedFixtures[sc.file] {
				// The same scenario as a moderator without View amounts sees it (m4-design
				// §6.3): TestOpsFixturesApply then proves masked ops keep a masked copy exact.
				masked := make([]dto.LiveEvent, len(events))
				for i, ev := range events {
					masked[i] = dto.MaskAmounts(ev)
				}
				fx := opsFixture{Name: sc.name + " (masked audience)", Before: dto.MaskState(before), Events: masked, After: dto.MaskState(after)}
				data := writeFixture(t, "masked_"+sc.file, fx)
				assertNoAmounts(t, "masked fixture", data)
			}
		})
	}
}

// maskedFixtures are the scenarios also written for the masked audience: those whose ops
// carry bids (bid.add, lot.add with bids, reset).
var maskedFixtures = map[string]bool{
	"queue_add_place_delete":     true,
	"delete_lot_with_queue_bids": true,
	"split_bid":                  true,
	"undo_clear":                 true,
	"receive_queue":              true,
}

// writeFixture writes (with -update) or checks testdata/ops/<file>.json and returns its bytes.
func writeFixture(t *testing.T, file string, fx opsFixture) []byte {
	t.Helper()
	data, err := json.MarshalIndent(fx, "", "  ")
	if len(data) > 64<<10 {
		data, err = json.Marshal(fx) // keep the big reset fixture small
	}
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("testdata", "ops", file+".json")
	if *update {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return data
	}
	old, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(old, data) {
		t.Fatalf("%s is stale or missing; run: go test ./internal/engine -run TestOpsFixtures -update", path)
	}
	return data
}

// notImplemented reports whether a domain command is still a stub of a later story.
func notImplemented(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not implemented")
}

// battling is wheelTable with a battle on.
func battling(m *mem) {
	wheelTable(m)
	m.mustRun(auction.CmdWheelStart, auction.WheelStart{Format: "battle"})
}
