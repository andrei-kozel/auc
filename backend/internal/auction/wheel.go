package auction

// PickWinner returns the index of the slot that a ticket lands on. Weights are lot totals;
// a slot with weight w owns the half-open range of w consecutive tickets, so every lot wins
// with exactly its share of the total (SPEC "Wheel").
//
// The ticket must be uniform in [0, WheelTotal(weights)). It is drawn by the caller
// (crypto/rand on the server, or a random.org signed ticket for verifiable random) and
// recorded in the WheelSpun event, so replay never re-draws (ADR-0004). M2 builds the wheel
// on this. Errors are CodeInvalid.
func PickWinner(weights []int64, ticket uint64) (int, error) {
	total, err := WheelTotal(weights)
	if err != nil {
		return -1, err
	}
	if ticket >= total {
		return -1, errorf(CodeInvalid, "ticket %d out of range [0, %d)", ticket, total)
	}
	var acc uint64
	for i, w := range weights {
		acc += uint64(w)
		if ticket < acc {
			return i, nil
		}
	}
	return -1, errorf(CodeInvalid, "ticket %d matched no slot", ticket)
}

// WheelTotal is the exclusive upper bound for a ticket. It rejects what PickWinner rejects:
// a negative weight, a total that overflows uint64, and a wheel with no weight (no ticket
// can be drawn from an empty range). Errors are CodeInvalid.
func WheelTotal(weights []int64) (uint64, error) {
	var total uint64
	for i, w := range weights {
		if w < 0 {
			return 0, errorf(CodeInvalid, "wheel weight %d is negative (%d)", i, w)
		}
		next := total + uint64(w)
		if next < total {
			return 0, errorf(CodeInvalid, "wheel weights overflow")
		}
		total = next
	}
	if total == 0 {
		return 0, errorf(CodeInvalid, "the wheel has no weight")
	}
	return total, nil
}
