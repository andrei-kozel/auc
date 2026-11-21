package auction

import (
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// Fairness of the wheel (m2-design §10.1, the M2 "Done when"). Every random source here is
// math/rand/v2 ChaCha8 with a fixed seed, read as an io.Reader through the production
// sampler RandomFrom, so the code under test is the code that runs in production and the
// results are reproducible: there are no flakes, and a failure is a real failure.
//
// Exactness comes from enumeration: TestFairnessExactEndToEnd walks every ticket through
// wheel.spin and TestFairnessExactMapping every ticket through the layout, so any weight or
// mapping error, however small, fails. The statistical tests below only add that the drawn
// tickets are uniform. Their verdict is Pearson's chi-square goodness of fit,
// χ² = Σ (O−E)²/E with E = N·w/T, against the upper α = 0.001 quantile of the χ²
// distribution; each is paired with negative controls that must fail the same check. Their
// power is limited (estimated from the noncentral χ², relative error on the 15 % slot):
// at N = 10,000 per seed, +11 % is caught about a quarter to half of the time and 2–5 %
// essentially never — only gross errors; at N = 1,000,000, +2 % is caught ~99 % and +1 %
// ~20 % of the time.

// χ² upper quantiles at α = 0.001 (standard tables).
const (
	chi2Crit2  = 13.816 // df = 2
	chi2Crit6  = 22.458 // df = 6
	chi2Crit10 = 29.588 // df = 10
)

// fairnessSeeds are five fixed, unrelated seeds; all must pass.
var fairnessSeeds = []uint64{1, 0x5eed, 20261121, 0xdeadbeef, 9_007_199_254_740_991}

// chiSquare is Σ (O−E)²/E for observed counts against weights (E = N·w/T).
func chiSquare(counts, weights []int64) float64 {
	var n, total int64
	for i := range counts {
		n += counts[i]
		total += weights[i]
	}
	var chi2 float64
	for i, o := range counts {
		e := float64(n) * float64(weights[i]) / float64(total)
		chi2 += (float64(o) - e) * (float64(o) - e) / e
	}
	return chi2
}

// fairnessLots builds the §10.1 auction: ten lots with totals 100, 200, …, 1000 and, in the
// middle of the table, one lot locked at 15 % (its own total 300 is ignored by the lock).
// It returns the harness and the expected weights (Effective) in table order.
func fairnessLots(t *testing.T, seed uint64) (*harness, []int64) {
	h := newHarness(t)
	h.step = 0
	h.random = seededRandom(seed)
	h.wheel = WheelRules{MinMs: MinSpinMs, MaxMs: MinSpinMs}
	for i := 1; i <= 10; i++ {
		h.addLot(fmt.Sprint("lot ", i), int64(i*100))
		if i == 5 {
			locked := h.addLot("locked", 300)
			h.do(streamer, LockLot{LotID: locked.ID, LockedBP: ptr(1500)})
		}
	}
	return h, Effective(h.state.Lots)
}

// TestFairnessLayout pins the weights the chi-square tests rely on: the lock is honoured
// (971 of 6,471 ≈ 15.0 %) and the smallest expected count is about 155 at N = 10,000.
func TestFairnessLayout(t *testing.T) {
	h, w := fairnessLots(t, 1)
	want := []int64{100, 200, 300, 400, 500, 971, 600, 700, 800, 900, 1000}
	if !slices.Equal(w, want) {
		t.Fatalf("effective = %v, want %v", w, want)
	}
	slots := AuctionSlots(h.state)
	if len(slots) != 11 || slots[5].Key != h.state.Lots[5].ID {
		t.Fatalf("slots = %+v", slots)
	}
}

// TestFairnessExactEndToEnd makes the M2 "Done when" exact: a scripted source walks every
// ticket in [0, Total) through DecideCommand(wheel.spin) and Apply, and each lot must win
// exactly its effective amount of tickets (locks included). A weight off by one fails it.
func TestFairnessExactEndToEnd(t *testing.T) {
	h, weights := fairnessLots(t, 1)
	var total, next int64
	h.random = func(n int64) (int64, error) {
		if total == 0 {
			total = n
		} else if n != total {
			t.Fatalf("ticket range changed from %d to %d", total, n)
		}
		v := next
		next++
		return v, nil
	}
	index := map[string]int{}
	for i, l := range h.state.Lots {
		index[l.ID] = i
	}
	wins := make([]int64, len(weights))
	for total == 0 || next < total {
		d, err := DecideCommand(h.state, WheelSpin{}, h.ctx(streamer))
		if err != nil {
			t.Fatal(err)
		}
		if err := h.state.ApplyInPlace(d.Events[0]); err != nil {
			t.Fatal(err)
		}
		sp := h.state.Spin
		wins[index[sp.Slots[sp.WinnerIndex].Key]]++
		h.now = sp.EndsAt()
	}
	if err := Check(h.state); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(wins, weights) {
		t.Fatalf("wins per lot over all %d tickets = %v, want the effective amounts %v", total, wins, weights)
	}
}

// TestFairnessEndToEnd: 10,000 random spins through DecideCommand(wheel.spin) and Apply, the
// clock moved to each spin's EndsAt; winner frequencies match the effective shares
// (χ² ≤ 29.588, df = 10, α = 0.001) for each of five fixed seeds. This checks the seeded
// source end to end; it detects only gross errors (see the top of the file), exactness is
// TestFairnessExactEndToEnd.
func TestFairnessEndToEnd(t *testing.T) {
	const n = 10_000
	for _, seed := range fairnessSeeds {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			t.Parallel()
			h, weights := fairnessLots(t, seed)
			index := map[string]int{}
			for i, l := range h.state.Lots {
				index[l.ID] = i
			}
			counts := make([]int64, len(weights))
			for range n {
				d, err := DecideCommand(h.state, WheelSpin{}, h.ctx(streamer))
				if err != nil {
					t.Fatal(err)
				}
				if err := h.state.ApplyInPlace(d.Events[0]); err != nil {
					t.Fatal(err)
				}
				sp := h.state.Spin
				counts[index[sp.Slots[sp.WinnerIndex].Key]]++
				h.now = sp.EndsAt()
			}
			if err := Check(h.state); err != nil {
				t.Fatal(err)
			}
			chi2 := chiSquare(counts, weights)
			t.Logf("seed %d: χ² = %.3f (df 10, fail above %.3f); counts %v", seed, chi2, chi2Crit10, counts)
			if chi2 > chi2Crit10 {
				t.Fatalf("winner frequencies do not match the lot shares: χ² = %.3f > %.3f", chi2, chi2Crit10)
			}
		})
	}
}

// TestFairnessNegativeControls: with the same seeds, N and verdict, broken pickers must fail
// — (a) a uniform pick over slots, (b) weights = lot totals ignoring the lock, (c) slots
// paired with reversed weights. If the check let these pass it would prove nothing.
func TestFairnessNegativeControls(t *testing.T) {
	const n = 10_000
	_, weights := fairnessLots(t, 1)
	totals := []int64{100, 200, 300, 400, 500, 300, 600, 700, 800, 900, 1000} // the locked lot's own total
	reversed := slices.Clone(weights)
	slices.Reverse(reversed)
	pickers := map[string]func(random func(int64) (int64, error)) (int, error){
		"uniform over slots": func(random func(int64) (int64, error)) (int, error) {
			v, err := random(int64(len(weights)))
			return int(v), err
		},
		"totals ignoring the lock": func(random func(int64) (int64, error)) (int, error) {
			return pickWith(random, totals)
		},
		"reversed weights": func(random func(int64) (int64, error)) (int, error) {
			return pickWith(random, reversed)
		},
	}
	for name, pick := range pickers {
		for _, seed := range fairnessSeeds {
			random := seededRandom(seed)
			counts := make([]int64, len(weights))
			for range n {
				i, err := pick(random)
				if err != nil {
					t.Fatal(err)
				}
				counts[i]++
			}
			chi2 := chiSquare(counts, weights)
			t.Logf("%s, seed %d: χ² = %.1f", name, seed, chi2)
			if chi2 <= chi2Crit10 {
				t.Errorf("%s passed the fairness check (χ² = %.3f ≤ %.3f) with seed %d", name, chi2, chi2Crit10, seed)
			}
		}
	}
}

// TestFairnessBiasedSourceInProductionPath: the χ² check must also fail when the bias sits
// in the injected source on the production path (h.random → DecideCommand), not in a
// hand-written picker: a sampler that uses only 12 random bits (tickets ≥ 4096 of 6,471 never
// drawn, so the last lots never win).
func TestFairnessBiasedSourceInProductionPath(t *testing.T) {
	const n = 10_000
	for _, seed := range fairnessSeeds {
		h, weights := fairnessLots(t, seed)
		r := chachaReader(seed)
		h.random = func(m int64) (int64, error) {
			var b [2]byte
			_, err := io.ReadFull(r, b[:])
			return int64(uint16(b[0])|uint16(b[1]&0x0f)<<8) % m, err
		}
		index := map[string]int{}
		for i, l := range h.state.Lots {
			index[l.ID] = i
		}
		counts := make([]int64, len(weights))
		for range n {
			d, err := DecideCommand(h.state, WheelSpin{}, h.ctx(streamer))
			if err != nil {
				t.Fatal(err)
			}
			if err := h.state.ApplyInPlace(d.Events[0]); err != nil {
				t.Fatal(err)
			}
			sp := h.state.Spin
			counts[index[sp.Slots[sp.WinnerIndex].Key]]++
			h.now = sp.EndsAt()
		}
		chi2 := chiSquare(counts, weights)
		t.Logf("12-bit source, seed %d: χ² = %.1f", seed, chi2)
		if chi2 <= chi2Crit10 {
			t.Errorf("a 12-bit source passed the fairness check (χ² = %.3f) with seed %d", chi2, seed)
		}
	}
}

func pickWith(random func(int64) (int64, error), weights []int64) (int, error) {
	var total int64
	for _, w := range weights {
		total += w
	}
	ticket, err := random(total)
	if err != nil {
		return 0, err
	}
	return PickWinner(weights, uint64(ticket))
}

// TestFairnessSamplerPower: 1,000,000 draws of RandomFrom + PickWinner over the same weights
// and the same verdict; at this N a +2 % relative error on the 15 % slot is detected about
// 99 % of the time, +1 % only about 20 %.
func TestFairnessSamplerPower(t *testing.T) {
	if testing.Short() {
		t.Skip("1,000,000 draws; CI runs without -short")
	}
	const n = 1_000_000
	_, weights := fairnessLots(t, 1)
	random := seededRandom(fairnessSeeds[2])
	counts := make([]int64, len(weights))
	for range n {
		i, err := pickWith(random, weights)
		if err != nil {
			t.Fatal(err)
		}
		counts[i]++
	}
	chi2 := chiSquare(counts, weights)
	t.Logf("χ² = %.3f (df 10, fail above %.3f)", chi2, chi2Crit10)
	if chi2 > chi2Crit10 {
		t.Fatalf("PickWinner over RandomFrom is biased: χ² = %.3f > %.3f", chi2, chi2Crit10)
	}
}

// TestRandomFromUniform: the sampler itself is uniform, for a small n (7 bins) and for a
// large n (3·2⁶¹, 3 equal ranges) where a 64-bit modulo would favour the low two thirds.
// The modulo samplers are the negative controls that must fail the same check.
func TestRandomFromUniform(t *testing.T) {
	cases := []struct {
		name   string
		n      int64
		bins   int64
		draws  int
		crit   float64
		biased func(r io.Reader) func(int64) (int64, error)
	}{
		{"n=7", 7, 7, 70_000, chi2Crit6, func(r io.Reader) func(int64) (int64, error) {
			return func(n int64) (int64, error) { // 3 random bits modulo 7: 0 twice as likely
				var b [1]byte
				_, err := io.ReadFull(r, b[:])
				return int64(b[0]&7) % n, err
			}
		}},
		{"n=3·2^61", 3 << 61, 3, 30_000, chi2Crit2, func(r io.Reader) func(int64) (int64, error) {
			return func(n int64) (int64, error) { // 64 random bits modulo n
				var b [8]byte
				_, err := io.ReadFull(r, b[:])
				u := uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
					uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
				return int64(u % uint64(n)), err
			}
		}},
	}
	for _, c := range cases {
		weights := make([]int64, c.bins)
		for i := range weights {
			weights[i] = 1
		}
		run := func(sample func(int64) (int64, error)) float64 {
			counts := make([]int64, c.bins)
			for range c.draws {
				v, err := sample(c.n)
				if err != nil || v < 0 || v >= c.n {
					t.Fatalf("%s: drew %d, %v", c.name, v, err)
				}
				counts[v/(c.n/c.bins)]++
			}
			return chiSquare(counts, weights)
		}
		for _, seed := range fairnessSeeds {
			if chi2 := run(seededRandom(seed)); chi2 > c.crit {
				t.Errorf("%s seed %d: RandomFrom is not uniform: χ² = %.3f > %.3f", c.name, seed, chi2, c.crit)
			}
			if chi2 := run(c.biased(chachaReader(seed))); chi2 <= c.crit {
				t.Errorf("%s seed %d: the modulo control passed (χ² = %.3f)", c.name, seed, chi2)
			}
		}
	}
}

func chachaReader(seed uint64) io.Reader {
	var key [32]byte
	for i := range 8 {
		key[i] = byte(seed >> (8 * i))
	}
	return rand.NewChaCha8(key)
}

func TestRandomFromRangeAndErrors(t *testing.T) {
	random := seededRandom(3)
	for _, n := range []int64{1, 2, 7, MaxWheelTotal, math.MaxInt64} {
		seen := map[int64]bool{}
		for range 2_000 {
			v, err := random(n)
			if err != nil || v < 0 || v >= n {
				t.Fatalf("RandomFrom(%d) = %d, %v", n, v, err)
			}
			seen[v] = true
		}
		if n <= 7 && len(seen) != int(n) {
			t.Errorf("RandomFrom(%d) drew only %v in 2,000 tries", n, seen)
		}
	}
	for _, n := range []int64{0, -1} {
		if _, err := random(n); CodeOf(err) != CodeInvalid {
			t.Errorf("RandomFrom(%d): err = %v, want invalid", n, err)
		}
	}
	boom := errors.New("reader failed")
	if _, err := RandomFrom(failingReader{boom})(10); !errors.Is(err, boom) {
		t.Errorf("failing reader: err = %v, want %v", err, boom)
	}
	// Same seed, same stream: the seeded tests are reproducible (this would catch a
	// crypto/rand.Int that ignored its reader).
	a, b := seededRandom(9), seededRandom(9)
	for range 100 {
		x, _ := a(MaxWheelTotal)
		y, _ := b(MaxWheelTotal)
		if x != y {
			t.Fatal("RandomFrom over the same seed drew different values")
		}
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

// mappingWeightSets are the §10.1 item 1 weight sets (T ≤ 20,000): weights of 1, one
// dominant slot, slots on both sides of the 10 % dividing threshold, weights below the
// dividing count, a single slot, and a seeded random set.
func mappingWeightSets() map[string][]int64 {
	sets := map[string][]int64{
		"ones":           {1, 1, 1},
		"one slot":       {37},
		"one to twenty":  {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20},
		"dominant":       {19_000, 1, 1, 1, 997},
		"at threshold":   {1_000, 1_000, 1_000, 5, 7, 3_000, 1, 2_987, 1_000},
		"alternating":    {1, 9_999, 1, 9_999},
		"below dividing": {5, 3, 7, 2, 1},
	}
	rng := rand.New(rand.NewPCG(10, 1))
	random := make([]int64, 30)
	for i := range random {
		random[i] = 1 + rng.Int64N(600)
	}
	sets["random"] = random
	return sets
}

// TestFairnessExactMapping enumerates every ticket of every weight set for every dividing
// 1..8: each slot wins exactly w_i tickets, every ticket stops inside a segment of its
// winning slot, tickets map one-to-one onto wheel positions, segments tile [0, T) and each
// slot's pieces sum to its weight. This catches off-by-one and layout bugs that a
// statistical test cannot.
func TestFairnessExactMapping(t *testing.T) {
	cut := 0 // layouts where dividing cut a slot, so the test covers it
	defer func() {
		if !t.Failed() && cut == 0 {
			t.Error("no weight set was divided; the mapping test does not cover dividing")
		}
	}()
	for name, weights := range mappingWeightSets() {
		slots := make([]WheelSlot, len(weights))
		var total int64
		for i, w := range weights {
			slots[i] = WheelSlot{Key: fmt.Sprint("s", i), Weight: w}
			total += w
		}
		for d := 1; d <= MaxDividing; d++ {
			segs := Spin{Slots: slots, Total: total, Dividing: d}.Segments()
			if err := checkTiling(segs, weights); err != nil {
				t.Fatalf("%s, d=%d: %v", name, d, err)
			}
			if len(segs) > len(weights) {
				cut++
			}
			owner := make([]int, total) // wheel position -> slot
			for _, sg := range segs {
				for p := sg.From; p < sg.From+sg.Len; p++ {
					owner[p] = sg.Slot
				}
			}
			wins := make([]int64, len(weights))
			hit := make([]bool, total)
			for ticket := range total {
				win, err := PickWinner(weights, uint64(ticket))
				if err != nil {
					t.Fatal(err)
				}
				if got := slotOf(slots, ticket); got != win { // DrawSpin's winner, every ticket
					t.Fatalf("%s: slotOf(ticket %d) = %d, PickWinner = %d", name, ticket, got, win)
				}
				wins[win]++
				pos := stopPosIn(segs, slots, ticket)
				if pos < 0 || pos >= total || owner[pos] != win || hit[pos] {
					t.Fatalf("%s, d=%d: ticket %d (slot %d) stops at %d (owner %d, hit before %v)",
						name, d, ticket, win, pos, owner[min(max(pos, 0), total-1)], hit[min(max(pos, 0), total-1)])
				}
				hit[pos] = true
				// The production path, sampled: DrawSpin with this ticket, then StopPos.
				if ticket%97 == 0 || ticket == total-1 {
					src := &scripted{values: []int64{ticket}}
					sp, err := DrawSpin(slots, nil, WheelRules{MinMs: MinSpinMs, MaxMs: MinSpinMs, Dividing: d}, t0, src.draw, func() string { return "x" })
					if err != nil || sp.WinnerIndex != win || sp.StopPos() != pos {
						t.Fatalf("%s, d=%d: DrawSpin(ticket %d) = winner %d stop %d (%v), want %d, %d",
							name, d, ticket, sp.WinnerIndex, sp.StopPos(), err, win, pos)
					}
				}
			}
			if !slices.Equal(wins, weights) {
				t.Fatalf("%s, d=%d: wins per slot %v, want the weights %v", name, d, wins, weights)
			}
		}
	}
}

// checkTiling verifies that segments tile [0, Σw) in order with positive lengths, that each
// slot's pieces are numbered 0, 1, … in drawing order and sum to its weight.
func checkTiling(segs []Segment, weights []int64) error {
	var at int64
	sums := make([]int64, len(weights))
	next := make([]int, len(weights))
	for k, sg := range segs {
		if sg.From != at || sg.Len <= 0 {
			return fmt.Errorf("segment %d = %+v, want from %d with len > 0", k, sg, at)
		}
		if sg.Slot < 0 || sg.Slot >= len(weights) || sg.Piece != next[sg.Slot] {
			return fmt.Errorf("segment %d = %+v: slot out of range or piece out of order", k, sg)
		}
		next[sg.Slot]++
		sums[sg.Slot] += sg.Len
		at += sg.Len
	}
	if !slices.Equal(sums, weights) {
		return fmt.Errorf("per-slot lengths %v, want %v", sums, weights)
	}
	return nil
}
