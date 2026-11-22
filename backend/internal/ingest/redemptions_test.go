package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch"
)

// §6.6 redemptions.apply: grouped by reward, ≤ 50 ids per call, omitted ids re-read.
func TestApplyBatchesByRewardAndRereadsOmitted(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	var cancel, accept []string
	for i := range 120 {
		reward := ourReward
		if i%3 == 0 {
			reward = "reward-2"
		}
		id, ext := f.addRow(row{auctionID: ended, reward: reward, wanted: "canceled"})
		f.twitch.add(ext, reward, "unfulfilled")
		cancel = append(cancel, id)
	}
	for range 5 {
		id, ext := f.addRow(row{auctionID: ended, wanted: "fulfilled"})
		f.twitch.add(ext, ourReward, "unfulfilled")
		accept = append(accept, id)
	}
	// Settled elsewhere before our call: one accepted on Twitch, one unknown to Twitch.
	elsewhere, ext := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.twitch.add(ext, ourReward, "fulfilled")
	gone, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})

	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.twitch.calls {
		var n int
		if strings.HasPrefix(c, "update ") {
			fmt.Sscanf(strings.Fields(c)[2], "%d", &n)
			if n > 50 || n < 1 {
				t.Fatalf("call %q", c)
			}
		}
	}
	for _, id := range cancel {
		if _, _, st, w, se := f.inbox(id); st != "canceled" || w != "" || se != "" {
			t.Fatalf("cancel row: %s %q %q", st, w, se)
		}
	}
	for _, id := range accept {
		if _, _, st, w, _ := f.inbox(id); st != "fulfilled" || w != "" {
			t.Fatalf("accept row: %s %q", st, w)
		}
	}
	if _, _, st, w, se := f.inbox(elsewhere); st != "fulfilled" || w != "" || se != "settled_on_twitch" {
		t.Fatalf("settled elsewhere: %s %q %q", st, w, se)
	}
	if _, _, st, w, se := f.inbox(gone); st != "unfulfilled" || w != "" || se != errNotOnTwitch {
		t.Fatalf("unknown on Twitch: %s %q %q", st, w, se)
	}
	// reward-2: 40 rows → 1 call; ours: 80 + 2 canceled → 2 calls, 5 fulfilled → 1 call.
	updates := 0
	for _, c := range f.twitch.calls {
		if strings.HasPrefix(c, "update") {
			updates++
		}
	}
	if updates != 4 {
		t.Fatalf("%d update calls (%v), want 4", updates, f.twitch.calls)
	}
	if f.changes.Load() == 0 {
		t.Fatal("no redemptions message")
	}
}

func TestApplyErrors(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	add := func() string {
		id, ext := f.addRow(row{auctionID: ended, wanted: "canceled"})
		f.twitch.add(ext, ourReward, "unfulfilled")
		return id
	}
	// 404 with the reward still ours on Twitch: the ids are unknown, not a deleted reward.
	f.exec(`INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, twitch_reward_id, state)
		VALUES (gen_random_uuid(), $1, 100, '#9147FF', 'Auction 100', 0, $2, 'ok')`, f.connID, ourReward)
	stray, _ := f.addRow(row{auctionID: ended, wanted: "canceled"}) // unknown to Twitch
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(stray); st != "unfulfilled" || w != "" || se != errNotOnTwitch {
		t.Fatalf("404 for unknown ids: %s %q %q", st, w, se)
	}
	// The same when the re-read answers 404 too (real Twitch may): our row says the reward
	// is still there, so it is not "deleted".
	stray2, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.twitch.getErr = twitch.ErrNotFound
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	f.twitch.getErr = nil
	if _, _, st, w, se := f.inbox(stray2); st != "unfulfilled" || w != "" || se != errNotOnTwitch {
		t.Fatalf("404 twice, reward present: %s %q %q", st, w, se)
	}
	// 404 and the reward is gone on Twitch (our row says deleted): Twitch fulfilled them.
	id := add()
	f.twitch.missing[ourReward] = true
	f.exec(`UPDATE twitch_rewards SET state = 'missing', twitch_reward_id = NULL WHERE connection_id = $1`, f.connID)
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(id); st != "fulfilled" || w != "" || se != "reward_deleted" {
		t.Fatalf("404: %s %q %q", st, w, se)
	}
	delete(f.twitch.missing, ourReward)
	// 403: not manageable.
	id = add()
	f.twitch.failNext = twitch.ErrNotManageable
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(id); st != "unfulfilled" || w != "" || se != "not_manageable" {
		t.Fatalf("403: %s %q %q", st, w, se)
	}
	// 401 that cannot be refreshed: stop, rows keep status_wanted.
	id = add()
	f.twitch.failNext = twitch.ErrNeedsReauth
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(id); st != "unfulfilled" || w != "canceled" || se != "needs_reauth" {
		t.Fatalf("401: %s %q %q", st, w, se)
	}
	// 429: the worker snoozes until the reset; 5xx: a short snooze. The rows stay wanted.
	w := &applyWorker{s: f.svc}
	var snooze *river.JobSnoozeError
	f.twitch.failNext = &twitch.RateLimited{Reset: time.Now().Add(3 * time.Second)}
	if err := w.Work(f.ctx, &river.Job[ApplyArgs]{Args: ApplyArgs{ConnectionID: f.connID}}); !errors.As(err, &snooze) || snooze.Duration < 2*time.Second {
		t.Fatalf("429: %v", err)
	}
	f.twitch.failNext = twitch.ErrUnavailable
	if err := w.Work(f.ctx, &river.Job[ApplyArgs]{Args: ApplyArgs{ConnectionID: f.connID}}); !errors.As(err, &snooze) {
		t.Fatalf("5xx: %v", err)
	}
	if _, _, _, wanted, _ := f.inbox(id); wanted != "canceled" {
		t.Fatalf("wanted lost after a transient error: %q", wanted)
	}
	// Then it goes through.
	if err := f.svc.apply(f.ctx, f.connID); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(id); st != "canceled" || w != "" || se != "" {
		t.Fatalf("retry: %s %q %q", st, w, se)
	}
	// Rows of a disconnected connection cannot be applied: the sweep ends them.
	orphan, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})
	f.exec(`UPDATE inbox SET connection_id = NULL WHERE id = $1`, orphan)
	if err := f.svc.sweep(f.ctx, f.streamer); err != nil {
		t.Fatal(err)
	}
	if _, _, st, w, se := f.inbox(orphan); st != "unfulfilled" || w != "" || se != "needs_reauth" {
		t.Fatalf("orphan: %s %q %q", st, w, se)
	}
}

// do calls a redemptions handler as the fixture's streamer.
func (f *fixture) do(method, path string, h http.HandlerFunc, body any, out any) int {
	f.t.Helper()
	var raw string
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(method+" /api/v1/auctions/{id}/redemptions", h)
	mux.HandleFunc(method+" /api/v1/auctions/{id}/redemptions/settle", h)
	mux.HandleFunc(method+" /api/v1/redemptions", h)
	mux.HandleFunc(method+" /api/v1/redemptions/actions", h)
	r := httptest.NewRequestWithContext(auth.WithUser(context.Background(), auth.User{ID: f.streamer}), method, path, strings.NewReader(raw))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			f.t.Fatalf("%s %s: %v %s", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

// §6.6 actions table.
func TestRedemptionActions(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	live, ended := f.addAuction(false), f.addAuction(true)
	inLive, _ := f.addRow(row{auctionID: live})
	inEnded, _ := f.addRow(row{auctionID: ended})
	inEnded2, _ := f.addRow(row{auctionID: ended})
	pending, _ := f.addRow(row{state: "pending"})
	dropped, _ := f.addRow(row{state: "dropped", reason: "no_auction", wanted: "canceled"})
	settled, _ := f.addRow(row{auctionID: ended, status: "fulfilled"})
	wanted, _ := f.addRow(row{auctionID: ended, wanted: "canceled"})
	missing := "0190aaaa-0000-7000-8000-000000000000"

	var res dto.RedemptionActionResult
	all := []string{inLive, inEnded, pending, dropped, settled, wanted, missing}
	if code := f.do("POST", "/api/v1/redemptions/actions", h.Actions, dto.RedemptionAction{Action: "accept", IDs: all}, &res); code != 200 {
		t.Fatalf("accept: %d", code)
	}
	skips := map[string]string{}
	for _, s := range res.Skipped {
		skips[s.ID] = s.Reason
	}
	want := map[string]string{inLive: "live_auction", pending: "in_progress", dropped: "in_progress", settled: "settled", wanted: "in_progress", missing: "not_found"}
	if res.Accepted != 1 || len(skips) != len(want) {
		t.Fatalf("accept result = %+v", res)
	}
	for id, reason := range want {
		if skips[id] != reason {
			t.Errorf("skip %s = %q, want %q", id, skips[id], reason)
		}
	}
	if _, _, _, w, _ := f.inbox(inEnded); w != "fulfilled" {
		t.Fatalf("accepted row wanted = %q", w)
	}
	// Refund: the live bid goes through the engine (RefundCommand as the user), the ended one
	// gets status_wanted canceled.
	res = dto.RedemptionActionResult{}
	if code := f.do("POST", "/api/v1/redemptions/actions", h.Actions, dto.RedemptionAction{Action: "refund", IDs: []string{inLive, inEnded2, inEnded}}, &res); code != 200 {
		t.Fatalf("refund: %d", code)
	}
	if res.Refunded != 2 || len(res.Skipped) != 1 || res.Skipped[0].Reason != "in_progress" {
		t.Fatalf("refund result = %+v", res)
	}
	if len(f.eng.submits) != 1 || f.eng.submits[0] != f.streamer+"|"+live {
		t.Fatalf("engine refunds = %v", f.eng.submits)
	}
	if _, _, _, w, _ := f.inbox(inEnded2); w != "canceled" {
		t.Fatalf("refunded row wanted = %q", w)
	}
	// A dropped row with a settled status is "settled".
	f.exec(`UPDATE inbox SET status_wanted = NULL, redemption_status = 'canceled' WHERE id = $1`, dropped)
	res = dto.RedemptionActionResult{}
	f.do("POST", "/api/v1/redemptions/actions", h.Actions, dto.RedemptionAction{Action: "refund", IDs: []string{dropped}}, &res)
	if len(res.Skipped) != 1 || res.Skipped[0].Reason != "settled" {
		t.Fatalf("dropped: %+v", res)
	}
	// Bad bodies.
	for _, b := range []dto.RedemptionAction{{Action: "keep", IDs: []string{inEnded}}, {Action: "refund"}, {Action: "refund", IDs: []string{"nope"}},
		{Action: "refund", IDs: slices.Repeat([]string{inEnded}, 501)}} {
		if code := f.do("POST", "/api/v1/redemptions/actions", h.Actions, b, nil); code != 400 {
			t.Errorf("%+v: %d, want 400", b.Action, code)
		}
	}
	if n := f.jobsOf("redemptions.apply"); n != 0 {
		// RedemptionsWanted only notifies; Run enqueues. Not running here.
		t.Fatalf("%d apply jobs before Run", n)
	}
	if err := f.svc.sweep(f.ctx, f.streamer); err != nil {
		t.Fatal(err)
	}
	if n := f.jobsOf("redemptions.apply"); n != 1 {
		t.Fatalf("%d apply jobs after the sweep", n)
	}
}

// §6.6 end of auction: preview groups and the four settle modes; the 9,999 cap.
func TestSettleModes(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	live := f.addAuction(false)
	if code := f.do("GET", "/api/v1/auctions/"+live+"/redemptions", h.Preview, nil, nil); code != http.StatusConflict {
		t.Fatalf("preview of a live auction: %d, want 409", code)
	}
	if code := f.do("GET", "/api/v1/auctions/0190aaaa-0000-7000-8000-000000000000/redemptions", h.Preview, nil, nil); code != 404 {
		t.Fatalf("unknown auction: %d", code)
	}
	for _, mode := range []string{"acceptAll", "refundAll", "refundAllExceptWinner", "refundAllExceptFirst"} {
		ended := f.addAuction(true)
		w1, _ := f.addRow(row{auctionID: ended, amount: 500})
		first, _ := f.addRow(row{auctionID: ended, amount: 300})
		other, _ := f.addRow(row{auctionID: ended, amount: 50})
		other2, _ := f.addRow(row{auctionID: ended, amount: 70})
		f.eng.groups = map[string]auction.SettleFlags{w1: {Winner: true, First: true}, first: {First: true}, other: {}}
		f.eng.winner = &auction.Winner{LotID: "lot-w"}

		var p dto.SettlePreview
		if code := f.do("GET", "/api/v1/auctions/"+ended+"/redemptions", h.Preview, nil, &p); code != 200 {
			t.Fatalf("preview: %d", code)
		}
		if p.Count != 4 || p.Limit != SettleLimit || !p.HasWinner || len(p.Groups) != 3 ||
			p.Groups[0].Count != 1 || p.Groups[0].Amount != 500 || p.Groups[1].Count != 1 ||
			p.Groups[2].Count != 2 || p.Groups[2].Amount != 120 || p.Groups[2].TopAmount != 70 || p.Groups[2].TopNickname == "" {
			t.Fatalf("preview = %+v", p)
		}
		// Modes: exact counts and amounts per mode (w1 is winner and first, first is first).
		wantModes := map[string][4]int64{
			"acceptAll":             {4, 920, 0, 0},
			"refundAll":             {0, 0, 4, 920},
			"refundAllExceptWinner": {1, 500, 3, 420},
			"refundAllExceptFirst":  {2, 800, 2, 120},
		}
		if len(p.Modes) != 4 {
			t.Fatalf("modes = %+v", p.Modes)
		}
		for _, m := range p.Modes {
			w := wantModes[m.Mode]
			if [4]int64{int64(m.Accepted), m.AcceptedAmount, int64(m.Refunded), m.RefundedAmount} != w {
				t.Errorf("mode %s = %+v, want %v", m.Mode, m, w)
			}
		}
		var res dto.SettleResult
		if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: mode}, &res); code != 200 {
			t.Fatalf("%s: %d", mode, code)
		}
		want := map[string]string{
			"acceptAll":             "ffff",
			"refundAll":             "cccc",
			"refundAllExceptWinner": "fccc",
			"refundAllExceptFirst":  "ffcc",
		}[mode]
		got := ""
		for _, id := range []string{w1, first, other, other2} {
			_, _, _, w, _ := f.inbox(id)
			got += w[:1]
		}
		if got != want || res.Remaining != 0 || res.Accepted+res.Refunded != 4 {
			t.Errorf("%s: wanted %q, want %q; %+v", mode, got, want, res)
		}
		// Settled rows are not offered again.
		if code := f.do("GET", "/api/v1/auctions/"+ended+"/redemptions", h.Preview, nil, &p); code != 200 || p.Count != 0 {
			t.Fatalf("after settle: %d %+v", code, p)
		}
	}
	// Without a winner, "refund all except the winner" is refused.
	ended := f.addAuction(true)
	f.addRow(row{auctionID: ended})
	f.eng.winner = nil
	if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: "refundAllExceptWinner"}, nil); code != 400 {
		t.Fatalf("no winner: %d", code)
	}
	if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: "everything"}, nil); code != 400 {
		t.Fatalf("bad mode: %d", code)
	}
}

func TestSettleCap(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	ended := f.addAuction(true)
	part := f.addParticipant()
	f.exec(`INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount, reward_id,
		received_at, state, auction_id, consumed_seq)
		SELECT gen_random_uuid(), $1, $2, 'twitch', 'ext-' || g, $3, 10, $4, now() + g * interval '1 ms', 'delivered', $5, g
		  FROM generate_series(1, 10001) g`, f.streamer, f.connID, part, ourReward, ended)
	var res dto.SettleResult
	if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: "refundAll"}, &res); code != 200 {
		t.Fatalf("settle: %d", code)
	}
	if res.Refunded != SettleLimit || res.Remaining != 2 {
		t.Fatalf("first request = %+v", res)
	}
	// Oldest first: the two newest remain.
	if n := f.count(`SELECT count(*) FROM inbox WHERE status_wanted IS NULL AND external_id IN ('ext-10000', 'ext-10001')`); n != 2 {
		t.Fatalf("the newest rows were settled first (%d)", n)
	}
	if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: "refundAll"}, &res); code != 200 || res.Refunded != 2 || res.Remaining != 0 {
		t.Fatalf("second request: %d %+v", code, res)
	}
}

func (f *fixture) addParticipant() string {
	var id string
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
		VALUES (gen_random_uuid(), $1, 'twitch', 'bulk', 'Bulk') RETURNING id::text`, f.streamer).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// GET /api/v1/redemptions: views, keyset pages, the unsettled count.
func TestRedemptionList(t *testing.T) {
	f := newFixture(t)
	h := f.svc.Handlers()
	ended := f.addAuction(true)
	base := time.Now().Add(-time.Hour)
	var open []string
	for i := range 60 {
		id, _ := f.addRow(row{auctionID: ended, received: base.Add(time.Duration(i) * time.Second)})
		open = append(open, id)
	}
	f.addRow(row{state: "dropped", reason: "no_auction", received: base.Add(2 * time.Hour)})
	var page dto.RedemptionList
	if code := f.do("GET", "/api/v1/redemptions?view=recent", h.List, nil, &page); code != 200 {
		t.Fatalf("recent: %d", code)
	}
	if len(page.Items) != 50 || page.NextCursor == "" || page.Unsettled != 60 || page.Items[0].State != "dropped" || page.Items[0].Reason != "no_auction" {
		t.Fatalf("first page: %d items, cursor %q, unsettled %d, first %+v", len(page.Items), page.NextCursor, page.Unsettled, page.Items[0])
	}
	if page.Items[1].AuctionName != "Ended" || page.Items[1].Nickname == "" {
		t.Fatalf("row = %+v", page.Items[1])
	}
	var next dto.RedemptionList
	if code := f.do("GET", "/api/v1/redemptions?view=recent&cursor="+page.NextCursor, h.List, nil, &next); code != 200 || len(next.Items) != 11 || next.NextCursor != "" {
		t.Fatalf("second page: %d, %d items, cursor %q", code, len(next.Items), next.NextCursor)
	}
	if next.Items[len(next.Items)-1].ID != open[0] {
		t.Fatal("keyset order broken")
	}
	var uns dto.RedemptionList
	if code := f.do("GET", "/api/v1/redemptions?view=unsettled&limit=10", h.List, nil, &uns); code != 200 || len(uns.Items) != 10 || uns.Items[0].State != "delivered" {
		t.Fatalf("unsettled: %d %+v", code, uns)
	}
	for _, q := range []string{"view=all", "limit=0", "limit=51", "cursor=zzz"} {
		if code := f.do("GET", "/api/v1/redemptions?"+q, h.List, nil, nil); code != 400 {
			t.Errorf("%s: %d, want 400", q, code)
		}
	}
	// Another streamer sees none of these.
	other := f.addStreamer()
	r := httptest.NewRequestWithContext(auth.WithUser(context.Background(), auth.User{ID: other}), "GET", "/api/v1/redemptions", nil)
	rec := httptest.NewRecorder()
	h.List(rec, r)
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("another streamer: %s", rec.Body)
	}
}

// A wheel end where the winner lot is not the first one, with a split redemption that has
// one part in the winner lot and one elsewhere: the flags come from the domain's
// SettleGroups, and every mode's preview equals what settling with it does.
func TestSettlePreviewModesMatchSettleForWheelWinnerAndSplit(t *testing.T) {
	for _, mode := range dto.SettleModes {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			h := f.svc.Handlers()
			ended := f.addAuction(true)
			split, _ := f.addRow(row{auctionID: ended, amount: 400}) // 100 in the winner lot, 300 in "other"
			top, _ := f.addRow(row{auctionID: ended, amount: 500})   // the first lot
			small, _ := f.addRow(row{auctionID: ended, amount: 60})  // the winner lot
			rest, _ := f.addRow(row{auctionID: ended, amount: 30})   // "other"
			state := auction.Auction{
				Lots: []auction.Lot{
					{ID: "first", Total: 500, Bids: []auction.Bid{{ID: top, InboxID: top, Amount: 500}}},
					{ID: "winner", Total: 160, Bids: []auction.Bid{
						{ID: "part-1", InboxID: split, SplitGroupID: split, Amount: 100},
						{ID: small, InboxID: small, Amount: 60}}},
					{ID: "other", Total: 330, Bids: []auction.Bid{
						{ID: "part-2", InboxID: split, SplitGroupID: split, Amount: 300},
						{ID: rest, InboxID: rest, Amount: 30}}},
				},
				Winner: &auction.Winner{LotID: "winner", Method: auction.EndMethod("wheel")},
			}
			f.eng.groups = auction.SettleGroups(state)
			f.eng.winner = state.Winner

			var p dto.SettlePreview
			if code := f.do("GET", "/api/v1/auctions/"+ended+"/redemptions", h.Preview, nil, &p); code != 200 {
				t.Fatalf("preview: %d", code)
			}
			// Groups: the split redemption counts as the winner's; the top lot is "first".
			if p.Groups[0].Count != 2 || p.Groups[0].Amount != 460 || p.Groups[1].Count != 1 || p.Groups[1].Amount != 500 ||
				p.Groups[2].Count != 1 || p.Groups[2].Amount != 30 {
				t.Fatalf("groups = %+v", p.Groups)
			}
			want := map[string]dto.SettleModeSummary{
				dto.SettleAcceptAll:             {Accepted: 4, AcceptedAmount: 990},
				dto.SettleRefundAll:             {Refunded: 4, RefundedAmount: 990},
				dto.SettleRefundAllExceptWinner: {Accepted: 2, AcceptedAmount: 460, Refunded: 2, RefundedAmount: 530},
				dto.SettleRefundAllExceptFirst:  {Accepted: 1, AcceptedAmount: 500, Refunded: 3, RefundedAmount: 490},
			}
			var preview dto.SettleModeSummary
			for _, m := range p.Modes {
				w := want[m.Mode]
				w.Mode = m.Mode
				if m != w {
					t.Errorf("mode %s = %+v, want %+v", m.Mode, m, w)
				}
				if m.Mode == mode {
					preview = m
				}
			}
			var res dto.SettleResult
			if code := f.do("POST", "/api/v1/auctions/"+ended+"/redemptions/settle", h.Settle, dto.SettleRequest{Mode: mode}, &res); code != 200 {
				t.Fatalf("settle: %d", code)
			}
			if res.Accepted != preview.Accepted || res.Refunded != preview.Refunded {
				t.Fatalf("settle %+v differs from its preview %+v", res, preview)
			}
			var acceptedAmount, refundedAmount int64
			for id, amount := range map[string]int64{split: 400, top: 500, small: 60, rest: 30} {
				switch _, _, _, w, _ := f.inbox(id); w {
				case "fulfilled":
					acceptedAmount += amount
				case "canceled":
					refundedAmount += amount
				}
			}
			if acceptedAmount != preview.AcceptedAmount || refundedAmount != preview.RefundedAmount {
				t.Fatalf("settled amounts %d/%d, preview %+v", acceptedAmount, refundedAmount, preview)
			}
		})
	}
}
