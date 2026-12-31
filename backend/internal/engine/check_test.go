package engine

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

type checkLog struct {
	mu   sync.Mutex
	reqs []auction.CheckRequest
	fail error
}

func (l *checkLog) hook(o *Options) {
	o.OnChecks = func(ctx context.Context, tx pgx.Tx, streamerID, auctionID string, reqs []auction.CheckRequest) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.fail != nil {
			return l.fail
		}
		if _, err := tx.Exec(ctx, `SELECT 1`); err != nil || streamerID == "" || auctionID == "" {
			return errors.New("no transaction or ids")
		}
		l.reqs = append(l.reqs, reqs...)
		return nil
	}
}

func aiOn(e *Engine, h *harness) {
	e.SettingsChanged(h.user, 99, auction.TimerRules{InitialMs: 600_000}, auction.WheelRules{},
		auction.IntakeRules{AutoAdd: auction.AutoAddAlways, AI: auction.AIIntake{On: true}})
}

func TestApplyCheck(t *testing.T) {
	h, l, ctx := newHarness(t), &checkLog{}, context.Background()
	e := h.engine("a", l.hook)
	id := h.create(e, "Friday", "games")
	aiOn(e, h)
	in := h.inboxRow(100, "v", "хадес")
	h.deliver(e, in)
	if len(l.reqs) != 1 || l.reqs[0].InboxID != in.InboxID {
		t.Fatalf("checks = %+v", l.reqs)
	}
	run := l.reqs[0].Run
	if c := h.state(e, id).Pending[0].Check; c == nil || c.State != "checking" {
		t.Fatalf("check = %+v", c)
	}
	res := checkResult(auction.RouteAdd, 9)
	if ok, err := e.ApplyCheck(ctx, id, in.InboxID, run+1, res); ok || err != nil {
		t.Errorf("another run: %v, %v", ok, err)
	}
	if _, err := e.ApplyCheck(ctx, id, in.InboxID, run, auction.BidCheck{State: auction.CheckDone}); auction.CodeOf(err) != auction.CodeInvalid {
		t.Errorf("a broken result: %v", err)
	}
	if ok, err := e.ApplyCheck(ctx, id, in.InboxID, run, res); !ok || err != nil {
		t.Fatalf("apply: %v, %v", ok, err)
	}
	if ok, err := e.ApplyCheck(ctx, id, in.InboxID, run, res); ok || err != nil {
		t.Errorf("twice: %v, %v", ok, err)
	}
	st := h.state(e, id)
	if len(st.Pending) != 0 || lotByName(st, "Hades").Total != 100 {
		t.Errorf("state = %+v", st)
	}
	h.verify(e, id)

	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	if ok, err := e.ApplyCheck(ctx, id, in.InboxID, run, res); ok || err != nil {
		t.Errorf("after the end: %v, %v", ok, err)
	}
	if ok, err := e.ApplyCheck(ctx, "0193a000-0000-7000-8000-00000000dead", in.InboxID, run, res); ok || err != nil {
		t.Errorf("an unknown auction: %v, %v", ok, err)
	}
}

// A bid is never shown as being checked without its job: both or neither are committed.
func TestCheckJobFailureRollsTheBidBack(t *testing.T) {
	h, l := newHarness(t), &checkLog{fail: errors.New("no job")}
	e := h.engine("a", l.hook)
	id := h.create(e, "Friday", "games")
	aiOn(e, h)
	in := h.inboxRow(100, "v", "хадес")
	if _, err := e.Deliver(context.Background(), h.user, conn, in); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("deliver = %v", err)
	}
	if row := h.inbox(in.InboxID); row.State != "pending" || len(h.state(e, id).Pending) != 0 {
		t.Fatalf("row = %+v", row)
	}
	l.mu.Lock()
	l.fail = nil
	l.mu.Unlock()
	if res := h.deliver(e, in); res.Outcome != DeliverDelivered || len(l.reqs) != 1 {
		t.Fatalf("retry = %+v, checks %+v", res, l.reqs)
	}
}

func TestRechecksAreLimitedPerAuction(t *testing.T) {
	h, l, ctx := newHarness(t), &checkLog{}, context.Background()
	e := h.engine("a", l.hook, func(o *Options) { o.RecheckBurst = 2 })
	id := h.create(e, "Friday", "games")
	aiOn(e, h)
	in := h.inboxRow(100, "v", "хадес")
	h.deliver(e, in)
	finish := func() {
		t.Helper()
		if ok, err := e.ApplyCheck(ctx, id, in.InboxID, l.reqs[len(l.reqs)-1].Run, checkResult(auction.RouteReview, 5)); !ok || err != nil {
			t.Fatalf("finish: %v, %v", ok, err)
		}
	}
	finish()
	h.submit(e, id, cmdReq(auction.CmdAIRecheck, auction.RecheckBid{BidID: in.InboxID}))
	finish()
	h.submit(e, id, cmdReq(auction.CmdAIChoose, auction.ChooseCheckItem{BidID: in.InboxID, ItemID: "wd-Q2"}))
	if got := l.reqs[2].ItemID; got != "wd-Q2" {
		t.Errorf("chosen item = %q", got)
	}
	finish()
	_, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdAIRecheck, auction.RecheckBid{BidID: in.InboxID}))
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("third recheck: %v", err)
	}
	// A person's score costs nothing and is not limited.
	h.submit(e, id, cmdReq(auction.CmdAIOverride, auction.OverrideCheck{BidID: in.InboxID, Score: 8}))
}

// The public pages never carry a check (rule A7): it exists only on queued bids of the
// privileged state.
func TestCheckIsOnlyOnQueuedBids(t *testing.T) {
	m := newMem(t, auction.Entitlements{})
	checked(m)
	m.finishCheck("inbox-1", checkResult(auction.RouteReview, 5))
	if m.v.state(&m.state).Pending[0].Check == nil {
		t.Fatal("the queued bid has no check")
	}
	m.mustRun(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: "inbox-1", LotID: m.lot("Silksong")})
	for _, l := range m.v.state(&m.state).Lots {
		for _, b := range l.Bids {
			if b.Check != nil {
				t.Errorf("bid %s in a lot carries its check", b.ID)
			}
		}
	}
	var _ dto.PublicLot // has no bids at all (TestDTOFieldAllowlists)
}
