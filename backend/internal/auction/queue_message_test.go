package auction

import "testing"

func TestQueueMessageSingular(t *testing.T) {
	for n, want := range map[int]string{1: "1 bid is still in the queue", 2: "2 bids are still in the queue"} {
		if got := queueMessage(n); got != want {
			t.Errorf("queueMessage(%d) = %q, want %q", n, got, want)
		}
	}
}
