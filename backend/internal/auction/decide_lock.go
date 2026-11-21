package auction

// Locked-percentage lots (M1-07, m1-design §2.2).

// decideLockLot checks lot.lock; sumCode is the code of a lock sum ≥ 100 % (invalid for a
// command, conflict for an undo).
func decideLockLot(s *Auction, c LockLot, sumCode Code) ([]Payload, error) {
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	if !validBP(c.LockedBP) {
		return nil, errorf(CodeInvalid, "lockedBp must be 1..%d or null", MaxBP-1)
	}
	if sameBP(lot.LockedBP, c.LockedBP) {
		return nil, nil
	}
	if err := checkLockSum(sumCode, lockSum(s, map[string]*int{lot.ID: c.LockedBP})); err != nil {
		return nil, err
	}
	return []Payload{LotLockChanged{LotID: lot.ID, FromBP: cloneBP(lot.LockedBP), ToBP: cloneBP(c.LockedBP)}}, nil
}

func sameBP(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
