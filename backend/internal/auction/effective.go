package auction

import (
	"math"
	"math/bits"
)

// Effective returns each lot's effective amount, aligned with lots (m1-design §2.2):
//
//	unlocked lot:  effective = Total
//	locked lot:    effective = round_half_up( U × bp / (10000 − ΣbpLocked) )
//
// where U is the sum of the totals of unlocked lots. If U ≤ 0 every locked lot is 0. A
// locked lot thus holds exactly bp/10000 of the pool Σeffective (up to rounding).
func Effective(lots []Lot) []int64 {
	out := make([]int64, len(lots))
	var unlocked, sumBP int64
	for _, l := range lots {
		if l.LockedBP != nil {
			sumBP += int64(*l.LockedBP)
		} else if l.Total > 0 {
			unlocked = satAdd(unlocked, l.Total)
		}
	}
	den := MaxBP - sumBP
	for i, l := range lots {
		switch {
		case l.LockedBP == nil:
			out[i] = l.Total
		case unlocked <= 0 || den <= 0 || *l.LockedBP <= 0:
			out[i] = 0
		default:
			out[i] = mulDivHalfUp(unlocked, int64(*l.LockedBP), den)
		}
	}
	return out
}

// mulDivHalfUp is round_half_up(u·bp/den) for u, bp, den > 0, computed in 128 bits and
// saturated at MaxInt64, so no plan limit can overflow it.
func mulDivHalfUp(u, bp, den int64) int64 {
	hi, lo := bits.Mul64(uint64(u), uint64(2*bp))
	lo, carry := bits.Add64(lo, uint64(den), 0)
	hi += carry
	d := uint64(2 * den)
	if hi >= d {
		return math.MaxInt64
	}
	q, _ := bits.Div64(hi, lo, d)
	if q > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(q)
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// Leader is the id of the unique lot with the strictly highest effective amount > 0, or ""
// when there is none (no lots, all zero, or a tie at the top).
func Leader(s Auction) string {
	return leaderOf(s.Lots, Effective(s.Lots))
}

func leaderOf(lots []Lot, eff []int64) string {
	best, id, tie := int64(0), "", false
	for i, e := range eff {
		switch {
		case e > best:
			best, id, tie = e, lots[i].ID, false
		case e == best && e > 0:
			tie = true
		}
	}
	if tie {
		return ""
	}
	return id
}
