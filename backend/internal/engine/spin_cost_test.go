package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// bigTable loads 2,000 lots with 200-character names (the worst case for spin size).
func bigTable(n int) []auction.SavedLot {
	lots := make([]auction.SavedLot, n)
	for i := range lots {
		lots[i] = auction.SavedLot{Name: fmt.Sprintf("%04d %s", i, strings.Repeat("x", auction.MaxLotNameLength-5)), Amount: int64(1 + i%97)}
	}
	return lots
}

func bigMem(t testing.TB, spin bool) *mem {
	m := newMem(t, auction.Entitlements{})
	if _, err := m.run(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeReplace, Reason: auction.ReplaceReasonLoad,
		Lots: bigTable(auction.DefaultMaxLots)}); err != nil {
		t.Fatal(err)
	}
	if spin {
		if _, err := m.run(auction.CmdWheelSpin, auction.WheelSpin{}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// TestSpinOpsStaySmall (review, major 1): with 2,000 long-named lots the spin op carries
// no names, and renames or flips of current after it cost a few hundred bytes, not the
// spin again.
func TestSpinOpsStaySmall(t *testing.T) {
	m := bigMem(t, false)
	m.client = m.v.state(&m.state)
	evs := m.mustRun(auction.CmdWheelSpin, auction.WheelSpin{})
	m.sync(evs, "spin")
	spinBytes := len(mustJSONBytes(t, evs))
	if spinBytes > 300<<10 {
		t.Fatalf("spin event = %d bytes, want ≤ 300 KiB", spinBytes)
	}
	if strings.Contains(string(mustJSONBytes(t, evs)), "xxxxxxxxxx") {
		t.Fatal("the auction spin carries lot names")
	}
	var after int
	for i := range 120 {
		ev := m.mustRun(auction.CmdLotRename, auction.RenameLot{LotID: m.state.Lots[i].ID, Name: fmt.Sprintf("renamed %d %s", i, strings.Repeat("y", 150))})
		for _, e := range ev {
			for _, op := range e.Ops {
				if op.Op == dto.OpSpin || op.Op == dto.OpSpinCurrent {
					t.Fatalf("rename %d sent %s", i, op.Op)
				}
			}
		}
		after += len(mustJSONBytes(t, ev))
		m.sync(ev, "rename")
	}
	// Weight changes flip current only.
	ev := m.mustRun(auction.CmdLotAddCost, auction.AddCost{LotID: m.state.Lots[0].ID, Amount: 1})
	flip := len(mustJSONBytes(t, ev))
	m.sync(ev, "add cost")
	if after > 120*1024 || flip > 2048 {
		t.Fatalf("120 renames = %d bytes, a stale flip = %d bytes", after, flip)
	}
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestSpinTailStaysSmall: the actor's tail after a 2,000-lot spin and 120 renames holds the
// spin once, not once per rename.
func TestSpinTailStaysSmall(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Random = seededRandom(9) })
	id := h.create(e, "Big", "games")
	h.submit(e, id, cmdReq(auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeReplace, Reason: auction.ReplaceReasonLoad,
		Lots: bigTable(auction.DefaultMaxLots)}))
	tailBytes := func() int {
		a, _, _, err := e.get(context.Background(), id, h.user)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := a.query(context.Background(), func(a *actor) { n = a.tail.bytes }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	afterSpin := tailBytes()
	st := h.state(e, id)
	for i := range 120 {
		h.submit(e, id, cmdReq(auction.CmdLotRename, auction.RenameLot{LotID: st.Lots[i].ID, Name: fmt.Sprintf("renamed %d %s", i, strings.Repeat("y", 150))}))
	}
	if grew := tailBytes() - afterSpin; grew > 512<<10 {
		t.Fatalf("120 renames after a spin grew the tail by %d bytes, want ≤ 512 KiB", grew)
	}
	if total := tailBytes(); total > 4<<20 {
		t.Fatalf("tail = %d bytes", total)
	}
}

// TestSpinCurrentMatchesTheDomain: the differ's allocation-free current flag equals
// auction.SpinCurrent over random command sequences.
func TestSpinCurrentMatchesTheDomain(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	m := newMem(t, auction.Entitlements{})
	seen := map[bool]int{}
	for i := range 600 {
		if i%15 == 0 && m.state.Spin != nil {
			m.now = m.state.Spin.EndsAt()
		}
		typ, payload := m.randomCommand(r)
		if i%7 == 0 {
			typ, payload = auction.CmdWheelSpin, auction.WheelSpin{}
		}
		evs, err := m.run(typ, payload)
		if err != nil && auction.CodeOf(err) == "" {
			t.Fatal(err)
		}
		m.sync(evs, typ)
		m.now = m.now.Add(time.Second)
		if got, want := spinCurrent(&m.state, auction.Effective(m.state.Lots)), auction.SpinCurrent(m.state); got != want {
			t.Fatalf("step %d (%s): spinCurrent = %v, auction.SpinCurrent = %v", i, typ, got, want)
		} else if m.state.Spin != nil {
			seen[got]++
		}
		if m.state.Status != auction.StatusLive {
			break
		}
	}
	if seen[true] == 0 || seen[false] == 0 {
		t.Fatalf("the sequence never covered both flags: %v", seen)
	}
}

// renameBytes is the bytes allocated per rename (decide and diff) on m, averaged over runs.
func renameBytes(m *mem) uint64 {
	id := m.state.Lots[len(m.state.Lots)-1].ID
	const runs = 50
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for n := range runs {
		raw, _ := json.Marshal(auction.RenameLot{LotID: id, Name: fmt.Sprintf("name %03d", n)})
		cmd, _ := auction.DecodeCommand(auction.CmdLotRename, raw)
		d, err := auction.DecideCommand(m.state, cmd, m.ctx())
		if err != nil {
			panic(err)
		}
		for _, ev := range d.Events {
			if _, err := m.d.apply(&m.state, ev); err != nil {
				panic(err)
			}
		}
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / runs
}

// TestSpinAddsNoPerEventCost (review, major 1): an existing spin adds nothing to an event
// that does not change it, whatever the table size. Building the spin DTO per event cost
// ~500 KB on 2,000 lots; the check allows 16 KiB of noise.
func TestSpinAddsNoPerEventCost(t *testing.T) {
	plain, spun := bigMem(t, false), bigMem(t, true)
	eff := auction.Effective(spun.state.Lots)
	if a := testing.AllocsPerRun(20, func() { spinCurrent(&spun.state, eff) }); a != 0 {
		t.Fatalf("spinCurrent allocates %.0f times", a)
	}
	without, with := renameBytes(plain), renameBytes(spun)
	if with > without+16<<10 {
		t.Fatalf("a rename allocates %d bytes with a spin, %d without", with, without)
	}
}

func BenchmarkDiffRenameWithSpin(b *testing.B) {
	for _, spin := range []bool{false, true} {
		b.Run(fmt.Sprintf("spin=%v", spin), func(b *testing.B) {
			m := bigMem(b, spin)
			id := m.state.Lots[len(m.state.Lots)-1].ID
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				raw, _ := json.Marshal(auction.RenameLot{LotID: id, Name: fmt.Sprintf("name %d", i)})
				cmd, _ := auction.DecodeCommand(auction.CmdLotRename, raw)
				d, err := auction.DecideCommand(m.state, cmd, m.ctx())
				if err != nil {
					b.Fatal(err)
				}
				for _, ev := range d.Events {
					if _, err := m.d.apply(&m.state, ev); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
