package engine

import (
	"context"
	"sync"
)

// notifier calls OnAuctionOpen and OnRedemptions off the actors' goroutines (m3-design §4.1):
// actors record what happened and return at once; one goroutine makes the calls in order.
// Both signals are levels, so a streamer's pending signal is replaced by a newer one: a slow
// hook delays them but never makes them pile up or arrive out of order.
type notifier struct {
	onOpen        func(streamerID, auctionID string, open bool)
	onRedemptions func(streamerID string)

	mu     sync.Mutex
	opens  map[string]openSignal // streamer → latest open state not yet told
	reds   map[string]bool       // streamers whose redemptions changed, not yet told
	order  []string              // streamers in the order they first became pending
	wake   chan struct{}
	closed bool
	done   chan struct{}
}

type openSignal struct {
	auctionID string
	open      bool
}

func newNotifier(onOpen func(string, string, bool), onRedemptions func(string)) *notifier {
	n := &notifier{
		onOpen: onOpen, onRedemptions: onRedemptions,
		opens: map[string]openSignal{}, reds: map[string]bool{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	if onOpen == nil && onRedemptions == nil {
		close(n.done) // nothing to call: no goroutine (tests that never Drain leak none)
		return n
	}
	go n.run()
	return n
}

func (n *notifier) open(streamerID, auctionID string, open bool) {
	if n.onOpen == nil {
		return
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	if _, pending := n.opens[streamerID]; !pending && !n.reds[streamerID] {
		n.order = append(n.order, streamerID)
	}
	n.opens[streamerID] = openSignal{auctionID: auctionID, open: open}
	n.mu.Unlock()
	n.poke()
}

func (n *notifier) redemptions(streamerID string) {
	if n.onRedemptions == nil {
		return
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	if _, pending := n.opens[streamerID]; !pending && !n.reds[streamerID] {
		n.order = append(n.order, streamerID)
	}
	n.reds[streamerID] = true
	n.mu.Unlock()
	n.poke()
}

func (n *notifier) poke() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// close tells what is still pending, then stops the goroutine. It waits at most until ctx is
// done: a hung hook never blocks shutdown (the goroutine then ends when the hook returns).
// Signals after close are dropped.
func (n *notifier) close(ctx context.Context) error {
	n.mu.Lock()
	if !n.closed {
		n.closed = true
		n.mu.Unlock()
		n.poke()
	} else {
		n.mu.Unlock()
	}
	select {
	case <-n.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *notifier) run() {
	defer close(n.done)
	for range n.wake {
		for {
			n.mu.Lock()
			if len(n.order) == 0 {
				closed := n.closed
				n.mu.Unlock()
				if closed {
					return
				}
				break
			}
			id := n.order[0]
			n.order[0] = "" // the backing array outlives the slice
			n.order = n.order[1:]
			sig, open := n.opens[id]
			red := n.reds[id]
			delete(n.opens, id)
			delete(n.reds, id)
			n.mu.Unlock()
			if open {
				n.onOpen(id, sig.auctionID, sig.open)
			}
			if red {
				n.onRedemptions(id)
			}
		}
	}
}
