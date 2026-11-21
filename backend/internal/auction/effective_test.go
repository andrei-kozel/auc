package auction

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// lots builds lots from (total, bp) pairs; bp 0 = unlocked.
func lots(spec ...[2]int64) []Lot {
	out := make([]Lot, len(spec))
	for i, s := range spec {
		out[i] = Lot{ID: fmt.Sprint("l", i), Number: i + 1, Total: s[0]}
		if s[1] > 0 {
			out[i].LockedBP = ptr(int(s[1]))
		}
	}
	return out
}

func TestEffective(t *testing.T) {
	cases := []struct {
		name string
		lots []Lot
		want []int64
	}{
		{"no lots", nil, []int64{}},
		{"unlocked only", lots([2]int64{100, 0}, [2]int64{0, 0}, [2]int64{300, 0}), []int64{100, 0, 300}},
		{"QA M1-07: A=100 locked 50%, B=300", lots([2]int64{100, 5000}, [2]int64{300, 0}), []int64{300, 300}},
		{"QA M1-07: B grows to 400", lots([2]int64{100, 5000}, [2]int64{400, 0}), []int64{400, 400}},
		{"locked total is irrelevant", lots([2]int64{999999, 2500}, [2]int64{300, 0}), []int64{100, 300}},
		{"U = 0: locked lots are 0", lots([2]int64{100, 2500}, [2]int64{0, 0}), []int64{0, 0}},
		{"all locked: 0", lots([2]int64{100, 2500}, [2]int64{50, 2500}), []int64{0, 0}},
		{"two locks", lots([2]int64{0, 2000}, [2]int64{0, 3000}, [2]int64{500, 0}), []int64{200, 300, 500}},
		{"Σbp near 10000", lots([2]int64{0, 9998}, [2]int64{1, 0}), []int64{4999, 1}},
		{"Σbp = 9999 with 1 bp lock", lots([2]int64{0, 1}, [2]int64{0, 9998}, [2]int64{7, 0}), []int64{7, 69986, 7}},
		{"round half up: 0.5 -> 1", lots([2]int64{0, 1}, [2]int64{5000, 0}), []int64{1, 5000}},
		{"round down below .5", lots([2]int64{0, 1}, [2]int64{4999, 0}), []int64{0, 4999}},
		{"round 33.33…", lots([2]int64{0, 2500}, [2]int64{100, 0}), []int64{33, 100}},
		{"round 66.66…", lots([2]int64{0, 4000}, [2]int64{100, 0}), []int64{67, 100}},
		{"beyond any plan: saturates, no overflow", lots([2]int64{0, 9999}, [2]int64{math.MaxInt64, 0}, [2]int64{math.MaxInt64, 0}), []int64{math.MaxInt64, math.MaxInt64, math.MaxInt64}},
		{"128-bit product, exact quotient", lots([2]int64{0, 5000}, [2]int64{math.MaxInt64 / 2, 0}), []int64{math.MaxInt64 / 2, math.MaxInt64 / 2}},
		{"max magnitude", lots([2]int64{0, 9999}, [2]int64{10_000 * MaxBidAmount, 0}), []int64{9999 * 10_000 * MaxBidAmount, 10_000 * MaxBidAmount}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Effective(c.lots); !slices.Equal(got, c.want) {
				t.Fatalf("Effective = %v, want %v", got, c.want)
			}
		})
	}
}

// TestEffectiveShareProperty: a locked lot holds its share of the pool up to rounding
// (|eff − bp/10000 · Σeff| < number of locked lots).
func TestEffectiveShareProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	for range 2000 {
		var spec [][2]int64
		left := int64(MaxBP - 1)
		for range 1 + rng.IntN(6) {
			var bp int64
			if left > 0 && rng.IntN(2) == 0 {
				bp = 1 + rng.Int64N(left)
				left -= bp
			}
			spec = append(spec, [2]int64{rng.Int64N(1_000_000), bp})
		}
		ls := lots(spec...)
		eff := Effective(ls)
		var sum, locked int64
		for _, e := range eff {
			sum += e
		}
		for _, l := range ls {
			if l.LockedBP != nil {
				locked++
			}
		}
		for i, l := range ls {
			if l.LockedBP == nil || sum == 0 || eff[i] == 0 {
				continue
			}
			ideal := float64(*l.LockedBP) / MaxBP * float64(sum)
			if d := float64(eff[i]) - ideal; d > float64(locked) || d < -float64(locked) {
				t.Fatalf("lots %v: eff %v, lot %d off its share by %.2f", spec, eff, i, d)
			}
		}
	}
}

func TestLeader(t *testing.T) {
	cases := []struct {
		name string
		lots []Lot
		want string
	}{
		{"no lots", nil, ""},
		{"all zero", lots([2]int64{0, 0}, [2]int64{0, 0}), ""},
		{"unique top", lots([2]int64{10, 0}, [2]int64{30, 0}, [2]int64{20, 0}), "l1"},
		{"tie at the top", lots([2]int64{30, 0}, [2]int64{30, 0}, [2]int64{20, 0}), ""},
		{"tie below the top", lots([2]int64{10, 0}, [2]int64{10, 0}, [2]int64{20, 0}), "l2"},
		{"locked lot leads by effective", lots([2]int64{1, 6000}, [2]int64{300, 0}), "l0"},
		{"locked equal to top is a tie", lots([2]int64{100, 5000}, [2]int64{300, 0}), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Leader(Auction{Lots: c.lots}); got != c.want {
				t.Fatalf("Leader = %q, want %q", got, c.want)
			}
		})
	}
}
