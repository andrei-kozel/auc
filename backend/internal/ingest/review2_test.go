package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch/eventsub"
)

// Review L1: a final engine rejection drops and refunds the row instead of leaving it
// pending forever.
func TestDeliverFinalRejectionIsRefunded(t *testing.T) {
	f := newFixture(t)
	for _, code := range []auction.Code{auction.CodeConflict, auction.CodeInvalid} {
		f.eng.err = &auction.Error{Code: code, Msg: "a bid with this id exists"}
		id := f.insert("r-" + string(code))
		if err := f.svc.deliver(f.ctx, id); err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		state, reason, _, wanted, _ := f.inbox(id)
		if state != "dropped" || reason != dto.DropRejected || wanted != "canceled" {
			t.Fatalf("%s: %s %s %q", code, state, reason, wanted)
		}
	}
	if got := metricValue(f.svc.m.dropped.WithLabelValues(dto.DropRejected)); got != 2 {
		t.Fatalf("dropped{rejected} = %v", got)
	}
	// A temporary failure still snoozes and keeps the row pending.
	f.eng.err = engine.ErrUnavailable
	id := f.insert("r-temp")
	if err := f.svc.deliver(f.ctx, id); !transient(err) {
		t.Fatalf("temporary: %v", err)
	}
	if state, _, _, _, _ := f.inbox(id); state != "pending" {
		t.Fatalf("temporary failure: %s", state)
	}
	// The redemptions page shows the reason.
	var page dto.RedemptionList
	f.do("GET", "/api/v1/redemptions", f.svc.Handlers().List, nil, &page)
	found := false
	for _, it := range page.Items {
		found = found || (it.Reason == dto.DropRejected && it.State == "dropped")
	}
	if !found {
		t.Fatalf("no rejected row listed: %+v", page.Items)
	}
}

// Review L2: stale timestamps (Twitch's resends after an outage, clock drift) do not block
// the IP; a blocked IP is refused before its body is read.
func TestStaleMessagesDoNotBlockTheIP(t *testing.T) {
	f := newFixture(t)
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, ourReward))
	for range 30 {
		if rec := f.send(b, req{at: f.now.Load().Add(-11 * time.Minute), ip: "203.0.113.20"}); rec.Code != http.StatusForbidden {
			t.Fatalf("stale: %d", rec.Code)
		}
	}
	if rec := f.send(b, req{ip: "203.0.113.20"}); rec.Code != http.StatusNoContent {
		t.Fatalf("valid after 30 stale ones: %d", rec.Code)
	}
	// Forgeries still block, and a blocked IP gets 429 even for a request without headers.
	for range 20 {
		f.send(b, req{secret: "wrong-secret-xyz", ip: "203.0.113.21"})
	}
	if rec := f.send(b, req{ip: "203.0.113.21", skipHeaders: true}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked IP without headers: %d, want 429", rec.Code)
	}
}

// Review M4: the in-flight cap follows the configured value.
func TestWebhookInFlightLimit(t *testing.T) {
	if inFlightLimit(0) != maxInFlight || inFlightLimit(10) != 10 || inFlightLimit(10_000) != maxInFlight {
		t.Fatal("inFlightLimit")
	}
	f := newFixture(t)
	h := NewWebhook(WebhookOptions{Secrets: []string{testSecret}, Ingest: f.svc, Events: f.events, MaxInFlight: 1})
	send := func(id string) int {
		return sendTo(wrapServer(h), body(t, eventsub.TypeRedemptionAdd, redemption(id, "A", "", 100, ourReward)), req{}, time.Now()).Code
	}
	// A burst over the cap waits its turn: nothing is refused (QA 2026-12-31).
	var wg sync.WaitGroup
	codes := make([]int, 60)
	for i := range codes {
		wg.Go(func() { codes[i] = send(fmt.Sprint("burst-", i)) })
	}
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusNoContent {
			t.Fatalf("request %d of a burst: %d, want 204", i, code)
		}
	}
	for range maxInFlight { // the waiting line is full
		h.accepted <- struct{}{}
	}
	rec := sendTo(wrapServer(h), body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "A", "", 100, ourReward)), req{}, time.Now())
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("over the in-flight cap: %d, want 503", rec.Code)
	}
}

// Review L6: a live refund that fails after some chunks committed answers 200 with what was
// done, the rest skipped as failed and the error code.
func TestLiveRefundPartialFailure(t *testing.T) {
	f := newFixture(t)
	live := f.addAuction(false)
	var ids []string
	for range 150 { // two chunks of ≤ 100
		id, _ := f.addRow(row{auctionID: live})
		ids = append(ids, id)
	}
	f.eng.failSubmitAt = 2
	var res dto.RedemptionActionResult
	if code := f.do("POST", "/api/v1/redemptions/actions", f.svc.Handlers().Actions, dto.RedemptionAction{Action: "refund", IDs: ids}, &res); code != 200 {
		t.Fatalf("partial failure: %d", code)
	}
	if res.Refunded != 100 || len(res.Skipped) != 50 || res.Skipped[0].Reason != dto.SkipFailed || res.Error != dto.CodeBusy {
		t.Fatalf("result = refunded %d, %d skipped, error %q", res.Refunded, len(res.Skipped), res.Error)
	}
	// Failing on the first chunk is a plain error.
	f.eng.submits, f.eng.failSubmitAt = nil, 1
	if code := f.do("POST", "/api/v1/redemptions/actions", f.svc.Handlers().Actions, dto.RedemptionAction{Action: "refund", IDs: ids[:5]}, nil); code != http.StatusServiceUnavailable {
		t.Fatalf("first chunk fails: %d, want 503", code)
	}
}

// A's RedemptionsSkippedError: the refund committed, some ids were not refunded. They are
// reported as skipped with the engine's reasons, never as a failure, and not retried.
func TestLiveRefundSkippedByTheEngine(t *testing.T) {
	f := newFixture(t)
	live := f.addAuction(false)
	a, _ := f.addRow(row{auctionID: live})
	b, _ := f.addRow(row{auctionID: live})
	f.eng.skipped = []dto.RedemptionSkip{{ID: b, Reason: dto.SkipInProgress}}
	var res dto.RedemptionActionResult
	if code := f.do("POST", "/api/v1/redemptions/actions", f.svc.Handlers().Actions, dto.RedemptionAction{Action: "refund", IDs: []string{a, b}}, &res); code != 200 {
		t.Fatalf("refund: %d", code)
	}
	if res.Refunded != 1 || len(res.Skipped) != 1 || res.Skipped[0] != (dto.RedemptionSkip{ID: b, Reason: dto.SkipInProgress}) || res.Error != "" {
		t.Fatalf("result = %+v", res)
	}
	if len(f.eng.submits) != 1 {
		t.Fatalf("%d engine calls, want 1 (no retry)", len(f.eng.submits))
	}
}

// Review L1 (engine side): Deliver's ErrUnavailable with a live auction is retried (the job
// snoozes), never refunded.
func TestDeliverUnavailableIsRetriedNotRefunded(t *testing.T) {
	f := newFixture(t)
	f.eng.err = engine.ErrUnavailable
	id := f.insert("r-unavailable")
	w := &deliverWorker{s: f.svc}
	var snooze *river.JobSnoozeError
	if err := w.Work(f.ctx, &river.Job[DeliverArgs]{Args: DeliverArgs{InboxID: id}}); !errors.As(err, &snooze) {
		t.Fatalf("unavailable: %v, want a snooze", err)
	}
	if state, reason, _, wanted, _ := f.inbox(id); state != "pending" || reason != "" || wanted != "" {
		t.Fatalf("row after unavailable: %s %s %q", state, reason, wanted)
	}
	if f.jobsOf("redemptions.apply") != 0 {
		t.Fatal("a refund was queued")
	}
}

// M3 QA-13: a request the browser aborted is not logged as an error.
func TestCanceledRequestIsNotAnError(t *testing.T) {
	f := newFixture(t)
	var logs strings.Builder
	f.svc.log = slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(auth.WithUser(context.Background(), auth.User{ID: f.streamer}))
	cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/redemptions", nil)
	f.svc.Handlers().List(httptest.NewRecorder(), r)
	if strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Fatalf("aborted request logged as an error: %s", logs.String())
	}
}
