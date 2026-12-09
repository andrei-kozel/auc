package auction

import (
	"bytes"
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Animation reference vectors (m2-design §2.4). The frontend's rotationAt(spin, p) must
// match rotationDeg of every sample within ±1e-6°. Regenerate after a deliberate change with
//
//	go test ./internal/auction -run TestWheelVectors -update
//
// Each file holds {name, description, spin, startAtMs, segments, stopPos, startDeg, endDeg,
// turns, deltaDeg, samples: [{p, rotationDeg}]}. spin is the domain Spin; the fields the
// formula reads (total, prevStopPos, prevTotal, durationMs) have the same names in dto.Spin,
// and stopPos/segments/startAtMs are given next to it as dto.Spin carries them.

var updateVectors = flag.Bool("update", false, "rewrite testdata/wheel/*.json")

const vectorsDir = "testdata/wheel"

type rotationSample struct {
	P           float64 `json:"p"`
	RotationDeg float64 `json:"rotationDeg"`
}

type wheelVector struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Spin        Spin             `json:"spin"`
	StartAtMs   int64            `json:"startAtMs"`
	Segments    []Segment        `json:"segments"`
	StopPos     int64            `json:"stopPos"`
	StartDeg    float64          `json:"startDeg"`
	EndDeg      float64          `json:"endDeg"`
	Turns       int64            `json:"turns"`
	DeltaDeg    float64          `json:"deltaDeg"`
	Samples     []rotationSample `json:"samples"`
}

// --- reference implementation of §2.4 (what the frontend implements) --------------------
//
// JavaScript rounds after every operation. Go may fuse x*y + z into one fused multiply-add
// (arm64 does; amd64 does not), which rounds once and changes the last digit of the
// vectors. Every product that feeds an addition or subtraction is therefore wrapped in an
// explicit float64 conversion, which the Go spec defines as rounding and so prevents fusion.

// mod360 is x mod 360 in [0, 360).
func mod360(x float64) float64 {
	m := math.Mod(x, 360)
	if m < 0 {
		m += 360
	}
	return m
}

// stopDeg is the wheel rotation that puts position pos under the pointer (12 o'clock):
// (360 − (pos + 0.5)/T·360) mod 360, and 0 when T = 0. Evaluate in this order.
func stopDeg(pos, total int64) float64 {
	if total == 0 {
		return 0
	}
	return mod360(360 - float64((float64(pos)+0.5)/float64(total)*360))
}

// spinTurns is max(2, round(DurationMs / 1500)), round half up (as JS Math.round for
// positive values).
func spinTurns(durationMs int64) int64 {
	return max(2, int64(math.Floor(float64(durationMs)/1500+0.5)))
}

// rotationAt is rotation(p) = startDeg + delta·ease(p), ease(p) = 1 − (1 − p)³, p clamped.
func rotationAt(sp Spin, p float64) float64 {
	p = min(max(p, 0), 1)
	start := stopDeg(sp.PrevStopPos, sp.PrevTotal)
	end := stopDeg(sp.StopPos(), sp.Total)
	delta := float64(360*float64(spinTurns(sp.DurationMs))) + mod360(end-start)
	q := 1 - p
	return start + float64(delta*(1-float64(q*q*q)))
}

// --- cases ---------------------------------------------------------------------------------

type vectorCase struct {
	name, description string
	slots             []WheelSlot
	prev              string // name of the case whose spin precedes this one ("" = first spin)
	rules             WheelRules
	ticket, extraMs   int64 // what the scripted source draws: ticket, then duration offset
}

func keyed(weights ...int64) []WheelSlot {
	out := make([]WheelSlot, len(weights))
	for i, w := range weights {
		out[i] = WheelSlot{Key: "lot-" + string(rune('a'+i)), Weight: w}
	}
	return out
}

var fixedMs = func(ms int64) WheelRules { return WheelRules{MinMs: ms, MaxMs: ms} }

var vectorCases = []vectorCase{
	{name: "first-spin", description: "first spin on a wheel: no previous spin, rest angle 0; 100/200/700, no dividing",
		slots: keyed(100, 200, 700), rules: fixedMs(12_000), ticket: 450},
	{name: "no-dividing", description: "re-spin after first-spin: starts at its rest angle; random duration 8–16 s drew 9,876 ms",
		slots: keyed(100, 200, 700), prev: "first-spin", rules: WheelRules{MinMs: 8_000, MaxMs: 16_000}, ticket: 50, extraMs: 1_876},
	{name: "wrap-around", description: "end angle below the start angle: the extra turn fraction wraps (mod 360)",
		slots: keyed(100, 200, 700), prev: "no-dividing", rules: fixedMs(6_000), ticket: 999},
	{name: "one-slot", description: "a single slot of weight 1 (T = 1): stopPos 0, the pointer at the slot's middle",
		slots: keyed(1), prev: "wrap-around", rules: fixedMs(5_000), ticket: 0},
	{name: "tiny-slice", description: "a slice of weight 1 in a pool of 10^9 wins: stopPos = 999,999,999",
		slots: keyed(999_999_999, 1), rules: fixedMs(20_000), ticket: 999_999_999},
	{name: "turns-rounding", description: "3,750 ms → 2.5 turns rounds half up to 3",
		slots: keyed(1, 2, 3, 4), prev: "first-spin", rules: fixedMs(3_750), ticket: 7},
	{name: "minimum-turns", description: "1,000 ms → round(0.67) = 1, raised to the minimum of 2 turns",
		slots: keyed(1, 2, 3, 4), prev: "turns-rounding", rules: fixedMs(1_000), ticket: 2},
	{name: "own-list", description: "own wheel list: no keys, names in the slots; longest duration",
		slots: []WheelSlot{{Name: "Alice", Weight: 5}, {Name: "Bob", Weight: 1}, {Name: "Carol", Weight: 10}},
		prev:  "minimum-turns", rules: WheelRules{MinMs: 30_000, MaxMs: 60_000}, ticket: 5, extraMs: 30_000},
}

var dividingCases = []vectorCase{
	{name: "divide-one", description: "dividing 4: the 70 % slot is cut into 4 spread pieces, the 5 % slots stay whole; ticket 400 stops in piece 2",
		slots: keyed(700, 50, 50, 50, 50, 50, 50), prev: "own-list", rules: WheelRules{MinMs: 12_000, MaxMs: 12_000, Dividing: 4}, ticket: 400},
	{name: "divide-two", description: "dividing 3: two slots (40 %, 30 %) cut, five 6 % slots whole; the winner is a piece of the 30 % slot",
		slots: keyed(60, 400, 60, 300, 60, 60, 60), prev: "divide-one", rules: WheelRules{MinMs: 10_000, MaxMs: 10_000, Dividing: 3}, ticket: 777},
	{name: "divide-several", description: "dividing 8: five slots ≥ 10 % cut (one exactly 10 %), 9.9 %, 0.5 % and 0.7 % whole",
		slots: keyed(150, 120, 100, 99, 200, 5, 7, 319), prev: "divide-two", rules: WheelRules{MinMs: 15_000, MaxMs: 15_000, Dividing: 8}, ticket: 950},
	{name: "divide-one-slot", description: "a single slot cut into 4 pieces of 12/13/12/13: ticket 37 stops in the last piece",
		slots: keyed(50), rules: WheelRules{MinMs: 4_000, MaxMs: 4_000, Dividing: 4}, ticket: 37},
}

// hugeCases are pools where the rendered angle nears its float64 limit (wheel.go,
// MaxWheelTotal): compare start/end/delta at ~1e-12 relative there, not ±1e-6°.
var hugeCases = []vectorCase{
	{name: "huge-pool", description: "T = 10^12: a slice of weight 1 wins; endDeg resolves it only at ~1e-12 relative precision",
		slots: keyed(400_000_000_000, 599_999_999_999, 1), prev: "tiny-slice", rules: fixedMs(20_000), ticket: 999_999_999_999},
}

func init() {
	vectorCases = append(vectorCases, dividingCases...)
	vectorCases = append(vectorCases, hugeCases...)
}

var vectorSamples = []float64{0, 0.1, 0.25, 0.5, 0.75, 0.9, 0.999, 1}

// vectorNow is the decide time of the first case; each later case is 60 s later.
var vectorNow = time.Date(2026, 11, 21, 18, 30, 0, 250_000_000, time.UTC)

func buildVectors(t *testing.T) []wheelVector {
	t.Helper()
	spins := map[string]*Spin{}
	var out []wheelVector
	for i, c := range vectorCases {
		src := &scripted{values: []int64{c.ticket, c.extraMs}}
		id := "spin-" + c.name
		var prev *Spin
		if c.prev != "" {
			if prev = spins[c.prev]; prev == nil {
				t.Fatalf("%s: previous case %q must come first", c.name, c.prev)
			}
		}
		now := vectorNow.Add(time.Duration(i) * time.Minute)
		sp, err := DrawSpin(c.slots, prev, c.rules, now, src.draw, func() string { return id })
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		spins[c.name] = &sp
		v := wheelVector{
			Name: c.name, Description: c.description, Spin: sp, StartAtMs: sp.StartAt.UnixMilli(),
			Segments: sp.Segments(), StopPos: sp.StopPos(),
			StartDeg: stopDeg(sp.PrevStopPos, sp.PrevTotal), EndDeg: stopDeg(sp.StopPos(), sp.Total),
			Turns: spinTurns(sp.DurationMs),
		}
		v.DeltaDeg = float64(360*float64(v.Turns)) + mod360(v.EndDeg-v.StartDeg)
		for _, p := range vectorSamples {
			v.Samples = append(v.Samples, rotationSample{P: p, RotationDeg: rotationAt(sp, p)})
		}
		out = append(out, v)
	}
	return out
}

// TestWheelVectors checks the reference formula against the layout (at rest, the pointer
// is over the stop position, inside the winner's segment) and compares the generated vectors
// with testdata/wheel, rewriting them with -update.
func TestWheelVectors(t *testing.T) {
	vectors := buildVectors(t)
	if len(vectors) < 8 {
		t.Fatalf("%d vectors, m2-design §2.4 asks for at least 8", len(vectors))
	}
	want := map[string][]byte{}
	for _, v := range vectors {
		checkVector(t, v)
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want[v.Name+".json"] = append(data, '\n')
	}

	if *updateVectors {
		if err := os.RemoveAll(vectorsDir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(vectorsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range want {
			if err := os.WriteFile(filepath.Join(vectorsDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	entries, err := os.ReadDir(vectorsDir)
	if err != nil {
		t.Fatalf("%v (generate the vectors with -update)", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		got, err := os.ReadFile(filepath.Join(vectorsDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if w, ok := want[e.Name()]; !ok {
			t.Errorf("%s is not generated by this test; remove it or run -update", e.Name())
		} else if !bytes.Equal(got, w) {
			t.Errorf("%s is out of date; run go test ./internal/auction -run TestWheelVectors -update", e.Name())
		}
	}
	for name := range want {
		if !slices.Contains(names, name) {
			t.Errorf("%s is missing; run with -update", name)
		}
	}
}

func checkVector(t *testing.T, v wheelVector) {
	t.Helper()
	sp := v.Spin
	if err := checkSpin(sp); err != nil {
		t.Fatalf("%s: %v", v.Name, err)
	}
	if v.Samples[0].RotationDeg != v.StartDeg {
		t.Errorf("%s: rotation(0) = %v, want startDeg %v", v.Name, v.Samples[0].RotationDeg, v.StartDeg)
	}
	end := v.Samples[len(v.Samples)-1].RotationDeg
	if math.Abs(mod360(end)-v.EndDeg) > 1e-9 && math.Abs(mod360(end)-v.EndDeg) < 360-1e-9 {
		t.Errorf("%s: rotation(1) mod 360 = %v, want endDeg %v", v.Name, mod360(end), v.EndDeg)
	}
	if turns := (end - v.StartDeg) / 360; turns < float64(v.Turns) || turns >= float64(v.Turns+1) {
		t.Errorf("%s: rotated %.3f turns, want %d plus a fraction", v.Name, turns, v.Turns)
	}
	for k := 1; k < len(v.Samples); k++ {
		if v.Samples[k].RotationDeg < v.Samples[k-1].RotationDeg {
			t.Errorf("%s: rotation runs backwards between p=%v and p=%v", v.Name, v.Samples[k-1].P, v.Samples[k].P)
		}
	}
	// At rest the wheel is turned clockwise by endDeg; the position under the pointer is
	// ⌊((360 − endDeg) mod 360)/360·T⌋, which must be the stop position, inside the winner's
	// segment. (Checked on endDeg: rotation(1) adds whole turns, which costs precision in
	// pools of 10^12.)
	under := int64(math.Floor(mod360(360-v.EndDeg) / 360 * float64(sp.Total)))
	if under != v.StopPos {
		t.Errorf("%s: pointer rests over position %d, want stopPos %d", v.Name, under, v.StopPos)
	}
	in := false
	for _, sg := range v.Segments {
		if sg.Slot == sp.WinnerIndex && v.StopPos >= sg.From && v.StopPos < sg.From+sg.Len {
			in = true
		}
	}
	if !in {
		t.Errorf("%s: stopPos %d is not in a segment of the winner %d", v.Name, v.StopPos, sp.WinnerIndex)
	}
}
