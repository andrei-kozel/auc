package engine

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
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

var opsScenarios = []opsScenario{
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
}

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
			fx := opsFixture{Name: sc.name, Before: before, Events: events, After: after}
			data, err := json.MarshalIndent(fx, "", "  ")
			if len(data) > 64<<10 {
				data, err = json.Marshal(fx) // keep the big reset fixture small
			}
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, '\n')
			path := filepath.Join("testdata", "ops", sc.file+".json")
			if *update {
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			old, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(old, data) {
				t.Fatalf("%s is stale or missing; run: go test ./internal/engine -run TestOpsFixtures -update", path)
			}
		})
	}
}

// notImplemented reports whether a domain command is still a stub of a later story.
func notImplemented(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not implemented")
}
