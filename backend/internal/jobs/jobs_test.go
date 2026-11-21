package jobs

import "testing"

func TestMaxWorkersLeavesConnectionsForHTTP(t *testing.T) {
	for pool, want := range map[int32]int{1: 1, 2: 1, 4: 1, 10: 4, 20: 9, 100: 10} {
		if got := maxWorkers(pool); got != want {
			t.Errorf("maxWorkers(%d) = %d, want %d", pool, got, want)
		}
	}
}
