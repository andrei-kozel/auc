package engine

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promdto "github.com/prometheus/client_model/go"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// M3 engine tests (m3-design §4, §10.2 A).

const conn = "0193a000-0000-7000-8000-00000000c0c0"

// inboxRow inserts a pending inbox row (with its participant and, when msg is not empty, its
// bid text) as ingest does, and returns it as Deliver gets it.
func (h *harness) inboxRow(amount int64, nick, msg string) auction.IncomingBid {
	h.t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7()).String()
	pid := uuid.Must(uuid.NewV7()).String()
	at := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := h.pool.Exec(ctx, `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
		VALUES ($1, $2, 'twitch', $3, $4)`, pid, h.user, "tw-"+id, nick); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, `INSERT INTO inbox (id, streamer_id, source, external_id, participant_id, amount, received_at)
		VALUES ($1, $2, 'twitch', $3, $4, $5, $6)`, id, h.user, "redemption-"+id, pid, amount, at); err != nil {
		h.t.Fatal(err)
	}
	if msg != "" {
		if _, err := h.pool.Exec(ctx, `INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
			VALUES ($1, $2, $3, $4, $5::timestamptz, $5::timestamptz + interval '12 months')`, id, h.user, pid, msg, at); err != nil {
			h.t.Fatal(err)
		}
	}
	return auction.IncomingBid{
		InboxID: id, ParticipantID: pid, Source: auction.SourceTwitch, ExternalID: "redemption-" + id,
		Amount: amount, ReceivedAt: at, Nickname: nick, Message: msg,
	}
}

type inboxState struct {
	State, RedemptionStatus string
	AuctionID, Wanted       *string
	Seq                     *int64
	StatusError, By         *string
}

func (h *harness) inbox(id string) inboxState {
	h.t.Helper()
	var r inboxState
	err := h.pool.QueryRow(context.Background(), `SELECT state, redemption_status, auction_id::text, status_wanted,
		consumed_seq, status_error, status_requested_by::text FROM inbox WHERE id = $1`, id).
		Scan(&r.State, &r.RedemptionStatus, &r.AuctionID, &r.Wanted, &r.Seq, &r.StatusError, &r.By)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) deliver(e *Engine, in auction.IncomingBid) DeliverResult {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.Deliver(ctx, h.user, conn, in)
	if err != nil {
		h.t.Fatalf("deliver: %v", err)
	}
	return res
}

func (h *harness) countEvents(id string, typ auction.EventType) int {
	h.t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_events WHERE auction_id = $1 AND type = $2`, id, string(typ)).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestDeliverQueuesTheRowOnce(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	in := h.inboxRow(500, "Twitch_Viewer", "silksong pls")

	res := h.deliver(e, in)
	if res.Outcome != DeliverDelivered || res.AuctionID != id || res.Seq < 2 {
		t.Fatalf("deliver = %+v", res)
	}
	st := h.state(e, id)
	if len(st.Pending) != 1 || st.Pending[0].ID != in.InboxID || st.Pending[0].Nickname != "Twitch_Viewer" ||
		st.Pending[0].Message != "silksong pls" || *st.Pending[0].Amount != 500 || st.Pending[0].RedemptionID != in.InboxID {
		t.Fatalf("pending = %+v", st.Pending)
	}
	row := h.inbox(in.InboxID)
	if row.State != "delivered" || str(row.AuctionID) != id || row.Seq == nil || *row.Seq != res.Seq {
		t.Fatalf("inbox row = %+v", row)
	}
	var textAuction *string
	if err := h.pool.QueryRow(context.Background(), `SELECT auction_id::text FROM bid_texts WHERE bid_id = $1`, in.InboxID).Scan(&textAuction); err != nil || str(textAuction) != id {
		t.Fatalf("bid text auction = %v, %v", textAuction, err)
	}
	var actorKind, actorID string
	if err := h.pool.QueryRow(context.Background(), `SELECT actor_kind, actor_id::text FROM auction_events WHERE auction_id = $1 AND seq = $2`, id, res.Seq).Scan(&actorKind, &actorID); err != nil ||
		actorKind != "integration" || actorID != conn {
		t.Fatalf("actor = %s %s, %v", actorKind, actorID, err)
	}

	// Again: a duplicate with the same seq, nothing new.
	again := h.deliver(e, in)
	if again.Outcome != DeliverDuplicate || again.Seq != res.Seq || again.AuctionID != id {
		t.Fatalf("again = %+v", again)
	}
	if n := h.countEvents(id, auction.EventBidQueued); n != 1 {
		t.Fatalf("%d BidQueued events", n)
	}
	h.verify(e, id)

	// After a restart the consumed rows come from the database.
	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("b")
	if r := h.deliver(e2, in); r.Outcome != DeliverDuplicate || r.Seq != res.Seq {
		t.Fatalf("after restart = %+v", r)
	}
	if n := h.countEvents(id, auction.EventBidQueued); n != 1 {
		t.Fatalf("%d BidQueued events after restart", n)
	}
}

// An in-flight delivery that read a message before erasure ran must not re-insert into
// bid_texts after the participant has been marked erased.
func TestDeliverDoesNotRestoreErasedBidText(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	_ = h.create(e, "Friday", "games")
	in := h.inboxRow(500, "Erased_Viewer", "secret msg")

	// Simulate erasure completing after deliver loaded the pending message, before commit.
	if _, err := h.pool.Exec(context.Background(), `UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(context.Background(), `DELETE FROM bid_texts WHERE participant_id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}

	res := h.deliver(e, in)
	if res.Outcome != DeliverDelivered {
		t.Fatalf("deliver = %+v, want delivered", res)
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM bid_texts WHERE participant_id = $1`, in.ParticipantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("bid_texts count = %d, want 0 (erased message must not be restored)", n)
	}
}

func TestDeliverConcurrentDuplicatesCountOnce(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	rows := []auction.IncomingBid{h.inboxRow(100, "a", ""), h.inboxRow(200, "b", "x"), h.inboxRow(300, "c", "")}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results = map[string][]DeliverResult{}
	)
	for _, in := range rows {
		for range 10 {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				for {
					r, err := e.Deliver(ctx, h.user, conn, in)
					if errors.Is(err, ErrBusy) || errors.Is(err, ErrUnavailable) {
						continue // the caller retries (River snoozes)
					}
					if err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					results[in.InboxID] = append(results[in.InboxID], r)
					mu.Unlock()
					return
				}
			})
		}
	}
	wg.Wait()
	for _, in := range rows {
		delivered := 0
		var seq int64
		for _, r := range results[in.InboxID] {
			if r.Outcome == DeliverDelivered {
				delivered++
				seq = r.Seq
			}
		}
		if delivered != 1 {
			t.Fatalf("%s: delivered %d times: %+v", in.InboxID, delivered, results[in.InboxID])
		}
		for _, r := range results[in.InboxID] {
			if r.Seq != seq {
				t.Fatalf("%s: seqs differ: %+v", in.InboxID, results[in.InboxID])
			}
		}
	}
	st := h.state(e, id)
	var total int64
	for _, b := range st.Pending {
		total += *b.Amount
	}
	if len(st.Pending) != 3 || total != 600 || h.countEvents(id, auction.EventBidQueued) != 3 {
		t.Fatalf("pending %+v", st.Pending)
	}
	h.verify(e, id)
}

func TestDeliverToANewAuctionOfARowTheOldOneConsumedRollsBack(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	old := h.create(e, "Old", "games")
	in := h.inboxRow(500, "v", "")
	h.deliver(e, in)
	h.submit(e, old, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: in.InboxID, PaidBids: auction.PaidAccept}))
	h.submit(e, old, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": nil}))
	fresh := h.create(e, "New", "games")

	// A stale job: the new auction's actor never saw the row, the database guard refuses it.
	before := counterValue(t, e.m.inboxConflicts)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := e.Deliver(ctx, h.user, conn, in); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("stale delivery: err = %v, want unavailable (rolled back)", err)
	}
	if got := counterValue(t, e.m.inboxConflicts) - before; got != 1 {
		t.Fatalf("inbox conflicts = %v", got)
	}
	if st := h.state(e, fresh); len(st.Pending) != 0 || st.Seq != 1 {
		t.Fatalf("new auction = %+v", st)
	}
	if row := h.inbox(in.InboxID); str(row.AuctionID) != old {
		t.Fatalf("row moved to %s", str(row.AuctionID))
	}
	// The actor reloaded and keeps working.
	h.submit(e, fresh, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	h.verify(e, fresh)
}

func TestDeliverWithoutALiveAuction(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	in := h.inboxRow(500, "v", "")
	if r := h.deliver(e, in); r.Outcome != DeliverNoAuction {
		t.Fatalf("deliver = %+v", r)
	}
	if row := h.inbox(in.InboxID); row.State != "pending" {
		t.Fatalf("row = %+v", row)
	}
	// Ended: still no auction.
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": nil}))
	if r := h.deliver(e, in); r.Outcome != DeliverNoAuction {
		t.Fatalf("after the end = %+v", r)
	}
}

func TestDeliverAtTheBidCap(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a", func(o *Options) { o.Entitlements = auction.Entitlements{MaxBids: 2} })
	id := h.create(e, "Friday", "games")
	h.deliver(e, h.inboxRow(1, "a", ""))
	h.deliver(e, h.inboxRow(2, "b", ""))
	in := h.inboxRow(3, "c", "")
	if r := h.deliver(e, in); r.Outcome != DeliverLimit || r.AuctionID != id {
		t.Fatalf("over the cap = %+v", r)
	}
	if row := h.inbox(in.InboxID); row.State != "pending" {
		t.Fatalf("row = %+v", row)
	}
}

func TestDeliverAutoAddsWithTheIntakeRules(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Silksong"}))
	e.SettingsChanged(h.user, 99, auction.TimerRules{InitialMs: 600_000}, auction.WheelRules{}, auction.IntakeRules{AutoAdd: auction.AutoAddAlways})
	h.deliver(e, h.inboxRow(100, "v", "silksong"))
	h.deliver(e, h.inboxRow(50, "w", "Hades II"))
	st := h.state(e, id)
	if len(st.Pending) != 0 || len(st.Lots) != 2 || lotByName(st, "Silksong").Total != 100 || lotByName(st, "Hades II").Total != 50 {
		t.Fatalf("state = %+v", st)
	}
	h.verify(e, id)
}

func TestRefundAndRemovalSettleRedemptions(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	told := 0
	e := h.engine("a", func(o *Options) {
		o.OnRedemptions = func(streamerID string) {
			if streamerID == h.user {
				mu.Lock()
				told++
				mu.Unlock()
			}
		}
	})
	id := h.create(e, "Friday", "games")
	a, b, c := h.inboxRow(100, "a", ""), h.inboxRow(200, "b", ""), h.inboxRow(300, "c", "")
	for _, in := range []auction.IncomingBid{a, b, c} {
		h.deliver(e, in)
	}
	// Removing a paid bid without a choice is refused with the count.
	_, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: a.InboxID}))
	status, body := ErrorResponse(err)
	if status != http.StatusConflict || body.Code != dto.CodePaidChoiceRequired || body.Count == nil || *body.Count != 1 {
		t.Fatalf("no choice: %d %+v", status, body)
	}
	// Remove without refund: fulfilled.
	h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: a.InboxID, PaidBids: auction.PaidAccept}))
	if row := h.inbox(a.InboxID); str(row.Wanted) != "fulfilled" || str(row.By) != h.user || row.StatusError != nil {
		t.Fatalf("accepted row = %+v", row)
	}
	// Refund of a row that was settled on Twitch meanwhile: the bid leaves, the row records it.
	if _, err := h.pool.Exec(context.Background(), `UPDATE inbox SET redemption_status = 'fulfilled' WHERE id = $1`, b.InboxID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, err = e.SubmitCommand(ctx, h.user, id, "refund-1", auction.RefundCommand([]string{b.InboxID, c.InboxID}))
	var skipped *RedemptionsSkippedError
	if !errors.As(err, &skipped) || len(skipped.Skipped) != 1 || skipped.Skipped[0] != (dto.RedemptionSkip{ID: b.InboxID, Reason: dto.SkipSettled}) {
		t.Fatalf("refund of a settled row: err = %v, want it skipped as settled", err)
	}
	if row := h.inbox(b.InboxID); row.Wanted != nil || str(row.StatusError) != "settled_on_twitch" {
		t.Fatalf("settled-on-twitch row = %+v", row)
	}
	if row := h.inbox(c.InboxID); str(row.Wanted) != "canceled" {
		t.Fatalf("refunded row = %+v", row)
	}
	if st := h.state(e, id); len(st.Pending) != 0 {
		t.Fatalf("pending = %+v", st.Pending)
	}
	// A refund of bids that are gone commits no event, but still settles.
	if _, err := h.pool.Exec(ctx, `UPDATE inbox SET status_wanted = NULL WHERE id = $1`, c.InboxID); err != nil {
		t.Fatal(err)
	}
	seq := h.state(e, id).Seq
	res, err := e.SubmitCommand(ctx, h.user, id, "refund-2", auction.RefundCommand([]string{c.InboxID}))
	if err != nil || res.Seq != seq || res.FirstSeq != 0 {
		t.Fatalf("refund of gone bids = %+v, %v", res, err)
	}
	if row := h.inbox(c.InboxID); str(row.Wanted) != "canceled" {
		t.Fatalf("refund of a gone bid did not settle: %+v", row)
	}
	// Idempotent by clientCmdId.
	if again, err := e.SubmitCommand(ctx, h.user, id, "refund-2", auction.RefundCommand([]string{c.InboxID})); err != nil || again != res {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	// SubmitCommand checks access like Submit.
	other := h.newStreamer("other_" + uuid.NewString()[:8])
	if _, err := e.SubmitCommand(ctx, other, id, "refund-3", auction.RefundCommand([]string{c.InboxID})); !errors.Is(err, ErrForbidden) {
		t.Fatalf("another user: err = %v", err)
	}
	waitFor(t, "OnRedemptions", func() bool { mu.Lock(); defer mu.Unlock(); return told > 0 })
	h.verify(e, id)
}

func TestSubmitIntegrationCancel(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	ctx := context.Background()
	if _, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand("x")); auction.CodeOf(err) != auction.CodeEnded {
		t.Fatalf("no live auction: err = %v, want ended", err)
	}
	if _, err := e.SubmitIntegration(ctx, h.user, conn, auction.RefundCommand([]string{"x"})); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("not a cancellation: err = %v", err)
	}
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	in := h.inboxRow(100, "v", "")
	h.deliver(e, in)
	st := h.state(e, id)
	a, b := lotByName(st, "A").ID, lotByName(st, "B").ID
	h.submit(e, id, cmdReq(auction.CmdQueueSplit, auction.SplitBid{BidID: in.InboxID, Parts: []auction.SplitPart{{LotID: a, Amount: 40}, {LotID: b, Amount: 60}}}))
	h.submit(e, id, cmdReq(auction.CmdLotSetAmount, map[string]any{"lotId": b, "amount": 10})) // B: 60 − 50

	_, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand(in.InboxID))
	if !errors.Is(err, ErrStillCounted) {
		t.Fatalf("partial cancel: err = %v, want ErrStillCounted", err)
	}
	st = h.state(e, id)
	if lotByName(st, "A").Total != 0 || lotByName(st, "B").Total != 10 {
		t.Fatalf("after cancel: A %d, B %d", lotByName(st, "A").Total, lotByName(st, "B").Total)
	}
	if row := h.inbox(in.InboxID); row.Wanted != nil {
		t.Fatalf("a cancel asks for no status: %+v", row)
	}
	// Nothing left to remove: no events, still counted.
	seq := st.Seq
	if res, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand(in.InboxID)); !errors.Is(err, ErrStillCounted) || res.Seq != seq {
		t.Fatalf("again: %+v, %v", res, err)
	}
	// Empty: no records of the id (unknown, or already gone) → success, nothing written.
	seq = h.state(e, id).Seq
	if res, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand("unknown")); err != nil || res.Seq != seq || res.FirstSeq != 0 {
		t.Fatalf("unknown id: %+v, %v", res, err)
	}
	// Full: every record leaves → success with the PaidBidsRemoved committed.
	full := h.inboxRow(70, "w", "")
	h.deliver(e, full)
	h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: full.InboxID, LotID: a}))
	res, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand(full.InboxID))
	if err != nil || res.FirstSeq == 0 || res.Seq != res.FirstSeq {
		t.Fatalf("full cancel: %+v, %v", res, err)
	}
	if st := h.state(e, id); lotByName(st, "A").Total != 0 || h.countEvents(id, auction.EventPaidBidsRemoved) != 2 {
		t.Fatalf("after full cancel: A %d", lotByName(st, "A").Total)
	}
	h.verify(e, id)
}

// TestPartialCancelResultIsCommitted: with ErrStillCounted the result is valid — the
// removable part is committed and its seq is returned (m3-design §4.1).
func TestPartialCancelResultIsCommitted(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	ctx := context.Background()
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	st := h.state(e, id)
	a, b := lotByName(st, "A").ID, lotByName(st, "B").ID
	in := h.inboxRow(100, "v", "")
	h.deliver(e, in)
	h.submit(e, id, cmdReq(auction.CmdQueueSplit, auction.SplitBid{BidID: in.InboxID, Parts: []auction.SplitPart{{LotID: a, Amount: 40}, {LotID: b, Amount: 60}}}))
	h.submit(e, id, cmdReq(auction.CmdLotSetAmount, map[string]any{"lotId": b, "amount": 10}))
	before := h.state(e, id).Seq
	res, err := e.SubmitIntegration(ctx, h.user, conn, auction.CanceledOnTwitchCommand(in.InboxID))
	if !errors.Is(err, ErrStillCounted) || res.FirstSeq != before+1 || res.Seq != before+1 {
		t.Fatalf("partial cancel: %+v, %v (seq before %d)", res, err, before)
	}
	var stored int
	if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM auction_events WHERE auction_id = $1 AND seq = $2 AND type = 'PaidBidsRemoved'`, id, res.FirstSeq).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("the partial removal is not committed: %d, %v", stored, err)
	}
}

// TestActivationReadsTheStoredIntakeRules: a freshly activated actor uses the streamer's
// stored bids settings (default: when matches), not never.
func TestActivationReadsTheStoredIntakeRules(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Silksong"}))
	h.deliver(e, h.inboxRow(100, "v", " SILKSONG "))
	if st := h.state(e, id); len(st.Pending) != 0 || lotByName(st, "Silksong").Total != 100 {
		t.Fatalf("default intake did not auto-add: %+v", st)
	}
}

func TestRedemptionGroups(t *testing.T) {
	h := newHarness(t)
	e := h.engine("a")
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	x, y := h.inboxRow(300, "x", ""), h.inboxRow(100, "y", "")
	h.deliver(e, x)
	h.deliver(e, y)
	st := h.state(e, id)
	a, b := lotByName(st, "A").ID, lotByName(st, "B").ID
	h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: x.InboxID, LotID: a}))
	h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: y.InboxID, LotID: b}))
	groups, winner, err := e.RedemptionGroups(context.Background(), h.user, id)
	if err != nil || winner != nil || !groups[x.InboxID].First || groups[y.InboxID].First {
		t.Fatalf("live: %v %v %v", groups, winner, err)
	}
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": a}))
	groups, winner, err = e.RedemptionGroups(context.Background(), h.user, id)
	if err != nil || winner == nil || winner.LotID != a || !groups[x.InboxID].Winner || groups[y.InboxID] != (auction.SettleFlags{}) {
		t.Fatalf("ended: %v %+v %v", groups, winner, err)
	}
	other := h.newStreamer("other_" + uuid.NewString()[:8])
	if _, _, err := e.RedemptionGroups(context.Background(), other, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("another user: %v", err)
	}
}

func TestOnAuctionOpenFollowsTheTimer(t *testing.T) {
	h := newHarness(t)
	var (
		mu   sync.Mutex
		seen []bool
	)
	e := h.engine("a", func(o *Options) {
		o.OnAuctionOpen = func(streamerID, _ string, open bool) {
			if streamerID == h.user {
				mu.Lock()
				seen = append(seen, open)
				mu.Unlock()
			}
		}
	})
	last := func() (bool, int) {
		mu.Lock()
		defer mu.Unlock()
		if len(seen) == 0 {
			return false, 0
		}
		return seen[len(seen)-1], len(seen)
	}
	waitOpen := func(want bool, what string) {
		t.Helper()
		waitFor(t, what, func() bool { v, n := last(); return n > 0 && v == want })
	}
	id := h.create(e, "Friday", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"})) // activates: closed
	waitOpen(false, "activation")
	h.submit(e, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	waitOpen(true, "start")
	h.submit(e, id, cmdReq(auction.CmdTimerPause, auction.PauseTimer{}))
	waitOpen(false, "pause")
	h.submit(e, id, cmdReq(auction.CmdTimerSet, auction.SetTime{RemainingMs: 300}))
	h.submit(e, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	waitOpen(true, "start again")
	waitOpen(false, "expiry") // the timer runs out by itself
	h.submit(e, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	waitOpen(true, "start after expiry")
	_, n := last()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"})) // no change: not told
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, map[string]any{"winnerLotId": nil}))
	waitOpen(false, "end")
	if _, m := last(); m != n+1 {
		t.Fatalf("told %d times after %d, want one more (the end)", m, n)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m promdto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetCounter().GetValue()
}
