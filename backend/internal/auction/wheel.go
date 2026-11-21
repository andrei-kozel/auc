package auction

import "errors"

// PickWinner returns the index of the slot that a ticket lands on. Weights are lot totals;
// a slot with weight w owns the half-open range of w consecutive tickets, so every lot wins
// with exactly its share of the total (SPEC "Wheel").
//
// The ticket must be uniform in [0, sum(weights)). It is drawn by the caller (crypto/rand on
// the server, or a random.org signed ticket for verifiable random) and recorded in the
// WheelSpun event, so replay never re-draws (ADR-0004). M2 builds the wheel on this.
func PickWinner(weights []int64, ticket uint64) (int, error) {
	var total uint64
	for _, w := range weights {
		if w < 0 {
			return -1, errors.New("auction: negative wheel weight")
		}
		next := total + uint64(w)
		if next < total {
			return -1, errors.New("auction: wheel weights overflow")
		}
		total = next
	}
	if total == 0 {
		return -1, errors.New("auction: the wheel has no weight")
	}
	if ticket >= total {
		return -1, errors.New("auction: ticket out of range")
	}
	var acc uint64
	for i, w := range weights {
		acc += uint64(w)
		if ticket < acc {
			return i, nil
		}
	}
	return -1, errors.New("auction: unreachable")
}

// WheelTotal is the exclusive upper bound for a ticket.
func WheelTotal(weights []int64) uint64 {
	var total uint64
	for _, w := range weights {
		if w > 0 {
			total += uint64(w)
		}
	}
	return total
}
