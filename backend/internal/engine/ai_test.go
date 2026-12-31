package engine

import (
	"context"
	"errors"
	"sync"
	"testing"

	"auc/backend/internal/auction"
)

type fakeAI struct {
	mu    sync.Mutex
	ai    auction.AIIntake
	err   error
	reads int
}

func (f *fakeAI) set(ai auction.AIIntake, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ai, f.err = ai, err
}

func (f *fakeAI) intake(context.Context, string) (auction.AIIntake, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.ai, f.err
}

func TestAIIntakeIsReadAgainAfterAChange(t *testing.T) {
	h, l, f := newHarness(t), &checkLog{}, &fakeAI{}
	e := h.engine("a", l.hook, func(o *Options) { o.AIIntake = f.intake })
	h.create(e, "Friday", "games")
	want := func(n int, msg string) {
		t.Helper()
		l.mu.Lock()
		defer l.mu.Unlock()
		if len(l.reqs) != n {
			t.Fatalf("%s: %d checks, want %d", msg, len(l.reqs), n)
		}
	}
	bid := func(text string) { h.deliver(e, h.inboxRow(100, "v", text)) }

	bid("one")
	want(0, "AI is off")
	f.set(auction.AIIntake{On: true}, nil)
	bid("two")
	want(0, "nobody told the engine")
	e.AIChanged(h.user)
	bid("three")
	want(1, "the streamer turned it on")
	reads := f.reads
	bid("four")
	want(2, "still on")
	if f.reads != reads {
		t.Error("read again without a change")
	}
	// A failed read must not let bids past the rules.
	f.set(auction.AIIntake{}, errors.New("database"))
	e.AIChanged("")
	bid("five")
	want(3, "the settings cannot be read")
	f.set(auction.AIIntake{}, nil)
	bid("six")
	want(3, "off, and readable again")
	// Other settings do not touch it.
	f.set(auction.AIIntake{On: true}, nil)
	e.AIChanged("")
	e.SettingsChanged(h.user, 5, auction.TimerRules{InitialMs: 600_000}, auction.WheelRules{}, auction.IntakeRules{})
	bid("seven")
	want(4, "on for everyone")
}

func TestAIRefundsStopWhenSettingsCannotBeRead(t *testing.T) {
	h, l, f := newHarness(t), &checkLog{}, &fakeAI{}
	f.set(auction.AIIntake{On: true, AutoRefund: true, Version: 1}, nil)
	e := h.engine("a", l.hook, func(o *Options) { o.AIIntake = f.intake })
	id := h.create(e, "Friday", "games")
	in := h.inboxRow(100, "v", "хадес")
	h.deliver(e, in)
	f.set(auction.AIIntake{}, errors.New("database"))
	e.AIChanged("")
	res := checkResult(auction.RouteRejected, 1)
	res.Verdicts = []auction.CheckVerdict{{RuleID: "r", Text: "t", Hard: true, Result: "fail"}}
	if ok, err := e.ApplyCheck(context.Background(), id, in.InboxID, l.reqs[0].Run, res, nil); !ok || err != nil {
		t.Fatalf("apply: %v, %v", ok, err)
	}
	if st := h.state(e, id); len(st.Pending) != 1 {
		t.Errorf("the bid was refunded: %+v", st)
	}
}
