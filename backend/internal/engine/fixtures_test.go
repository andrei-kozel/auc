package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"auc/backend/internal/httpapi/dto"
)

// opsFixture is the file format the frontend reads (docs/architecture/m1-design.md §6.5).
type opsFixture struct {
	Name   string           `json:"name"`
	Before dto.AuctionState `json:"before"`
	Events []dto.LiveEvent  `json:"events"`
	After  dto.AuctionState `json:"after"`
}

// TestOpsFixturesApply checks every fixture with a reference applyOps written from the op
// table in §6.4, the same rules the client implements.
func TestOpsFixturesApply(t *testing.T) {
	files, _ := filepath.Glob("testdata/ops/*.json")
	if len(files) == 0 {
		t.Fatal("no ops fixtures")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.DisallowUnknownFields()
			var fx opsFixture
			if err := dec.Decode(&fx); err != nil {
				t.Fatalf("decode: %v", err)
			}
			got := applyOps(t, fx.Before, fx.Events)
			if !reflect.DeepEqual(normState(got), normState(fx.After)) {
				g, _ := json.MarshalIndent(got, "", " ")
				w, _ := json.MarshalIndent(fx.After, "", " ")
				t.Fatalf("applyOps(before, events) != after\n got: %s\nwant: %s", g, w)
			}
		})
	}
}

// applyOps is the reference client: it applies ops in order, then sets seq per event.
func applyOps(t testing.TB, s dto.AuctionState, events []dto.LiveEvent) dto.AuctionState {
	t.Helper()
	s = cloneState(s)
	for _, e := range events {
		if e.Seq <= s.Seq {
			continue
		}
		if e.Seq != s.Seq+1 {
			t.Fatalf("gap: event %d after %d", e.Seq, s.Seq)
		}
		for _, op := range e.Ops {
			switch op.Op {
			case dto.OpAuction:
				s.Auction = *op.Auction
			case dto.OpTimer:
				s.Timer = *op.Timer
			case dto.OpLotAdd:
				i := clampIndex(*op.Index, len(s.Lots))
				s.Lots = slices.Insert(s.Lots, i, cloneLot(*op.Lot))
			case dto.OpLotUpdate:
				i := lotIndex(s, op.Header.ID)
				if i < 0 {
					t.Fatalf("seq %d: lot.update of unknown lot %s", e.Seq, op.Header.ID)
				}
				s.Lots[i].LotHeader = *op.Header
			case dto.OpLotRemove:
				if i := lotIndex(s, op.LotID); i >= 0 {
					s.Lots = slices.Delete(s.Lots, i, i+1)
				}
			case dto.OpLotOrder:
				byID := map[string]dto.Lot{}
				for _, l := range s.Lots {
					byID[l.ID] = l
				}
				if len(op.LotIDs) != len(s.Lots) {
					t.Fatalf("seq %d: lot.order is not a permutation", e.Seq)
				}
				out := make([]dto.Lot, len(op.LotIDs))
				for i, id := range op.LotIDs {
					l, ok := byID[id]
					if !ok {
						t.Fatalf("seq %d: lot.order names unknown lot %s", e.Seq, id)
					}
					out[i] = l
				}
				s.Lots = out
			case dto.OpBidAdd:
				if op.Where == dto.WherePending {
					s.Pending = slices.Insert(s.Pending, clampIndex(*op.Index, len(s.Pending)), *op.Bid)
					break
				}
				i := lotIndex(s, op.Where)
				if i < 0 {
					t.Fatalf("seq %d: bid.add into unknown lot %s", e.Seq, op.Where)
				}
				s.Lots[i].Bids = slices.Insert(s.Lots[i].Bids, clampIndex(*op.Index, len(s.Lots[i].Bids)), *op.Bid)
			case dto.OpBidRemove:
				isBid := func(b dto.Bid) bool { return b.ID == op.BidID }
				s.Pending = slices.DeleteFunc(s.Pending, isBid)
				for i := range s.Lots {
					s.Lots[i].Bids = slices.DeleteFunc(s.Lots[i].Bids, isBid)
				}
			case dto.OpBidCheck:
				for i := range s.Pending {
					if s.Pending[i].ID == op.BidID {
						s.Pending[i].Check = op.Check
					}
				}
			case dto.OpNames:
				rename := func(bids []dto.Bid) {
					for i := range bids {
						if n, ok := op.Names[bids[i].ParticipantID]; ok {
							bids[i].Nickname = n
						}
					}
				}
				rename(s.Pending)
				for i := range s.Lots {
					rename(s.Lots[i].Bids)
				}
			case dto.OpSpin:
				s.Spin = op.Spin
			case dto.OpSpinCurrent:
				if s.Spin == nil || op.Current == nil {
					t.Fatalf("seq %d: spin.current without a spin or a value", e.Seq)
				}
				sp := *s.Spin
				sp.Current = *op.Current
				s.Spin = &sp
			case dto.OpGame:
				s.Game = op.Game
			case dto.OpGameRound:
				g := *s.Game
				g.Left, g.Round, g.Out = op.Round.Left, op.Round.Round, append(slices.Clone(g.Out), op.Round.Out...)
				s.Game = &g
			case dto.OpGameCurrent:
				g := *s.Game
				g.Current = *op.Current
				s.Game = &g
			case dto.OpSeal:
				s.Seal = op.Seal
			case dto.OpWheelOut:
				s.WheelOut = append([]string{}, op.LotIDs...)
			case dto.OpReset:
				s = cloneState(*op.State)
			default:
				t.Fatalf("seq %d: unknown op %q", e.Seq, op.Op)
			}
		}
		s.Seq = e.Seq
	}
	return s
}

func lotIndex(s dto.AuctionState, id string) int {
	return slices.IndexFunc(s.Lots, func(l dto.Lot) bool { return l.ID == id })
}

func clampIndex(i, n int) int { return max(0, min(i, n)) }

func cloneState(s dto.AuctionState) dto.AuctionState {
	s.Lots = slices.Clone(s.Lots)
	for i := range s.Lots {
		s.Lots[i] = cloneLot(s.Lots[i])
	}
	s.Pending = slices.Clone(s.Pending)
	return s
}

func cloneLot(l dto.Lot) dto.Lot {
	l.Bids = slices.Clone(l.Bids)
	return l
}

// normState makes nil and empty slices compare equal.
func normState(s dto.AuctionState) dto.AuctionState {
	s = cloneState(s)
	if s.Lots == nil {
		s.Lots = []dto.Lot{}
	}
	if s.Pending == nil {
		s.Pending = []dto.Bid{}
	}
	for i := range s.Lots {
		if s.Lots[i].Bids == nil {
			s.Lots[i].Bids = []dto.Bid{}
		}
		if s.Lots[i].Links == nil {
			s.Lots[i].Links = []dto.Link{}
		}
	}
	return s
}
