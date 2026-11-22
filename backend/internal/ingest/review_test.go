package ingest

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"auc/backend/internal/twitch/eventsub"
)

func (f *fixture) update(ev eventsub.RedemptionEvent, status string) int {
	f.t.Helper()
	ev.Status = status
	return f.send(body(f.t, eventsub.TypeRedemptionUpdate, ev), req{}).Code
}

// Review H1: an update that overtakes its add stores the redemption with the update's
// status, so the later add is a duplicate: canceled is never counted, fulfilled is counted
// and recorded as accepted.
func TestUpdateBeforeAdd(t *testing.T) {
	f := newFixture(t)
	canceled := redemption("r-canceled", "A", "Silksong", 100, ourReward)
	if code := f.update(canceled, eventsub.RedemptionCanceled); code != 204 {
		t.Fatalf("update: %d", code)
	}
	if code := f.send(body(t, eventsub.TypeRedemptionAdd, canceled), req{}); code.Code != 204 {
		t.Fatalf("add: %d", code.Code)
	}
	state, reason, status, _, _ := f.inbox(f.inboxID("r-canceled"))
	if state != "dropped" || reason != "canceled" || status != "canceled" {
		t.Fatalf("canceled before add: %s %s %s", state, reason, status)
	}
	if n := f.jobsOf("inbox.deliver"); n != 0 {
		t.Fatalf("%d deliver jobs for a canceled redemption", n)
	}
	if n := f.count(`SELECT count(*) FROM bid_texts`); n != 1 {
		t.Fatalf("the update's message was not kept: %d texts", n)
	}

	accepted := redemption("r-accepted", "B", "", 100, ourReward)
	if code := f.update(accepted, eventsub.RedemptionFulfilled); code != 204 {
		t.Fatalf("update: %d", code)
	}
	if code := f.send(body(t, eventsub.TypeRedemptionAdd, accepted), req{}); code.Code != 204 {
		t.Fatal(code.Code)
	}
	state, _, status, _, _ = f.inbox(f.inboxID("r-accepted"))
	if state != "pending" || status != "fulfilled" || f.jobsOf("inbox.deliver") != 1 {
		t.Fatalf("fulfilled before add: %s %s, %d jobs", state, status, f.jobsOf("inbox.deliver"))
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 2 {
		t.Fatalf("%d rows", n)
	}
	// An update for a reward that is not ours stores nothing.
	if code := f.update(redemption("r-foreign", "C", "", 100, "someone-elses"), eventsub.RedemptionCanceled); code != 204 {
		t.Fatal(code)
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE external_id = 'r-foreign'`); n != 0 {
		t.Fatal("stored a foreign redemption")
	}
}

// Review H1: adds and cancels of one redemption racing each other always end canceled.
func TestUpdateAndAddRace(t *testing.T) {
	f := newFixture(t)
	for i := range 10 {
		ev := redemption(fmt.Sprintf("race-%d", i), "A", "", 100, ourReward)
		var wg sync.WaitGroup
		for j := range 8 {
			wg.Go(func() {
				var code int
				if j%2 == 0 {
					code = f.send(body(t, eventsub.TypeRedemptionAdd, ev), req{}).Code
				} else {
					code = f.update(ev, eventsub.RedemptionCanceled)
				}
				if code != 204 {
					t.Errorf("request %d: %d", j, code)
				}
			})
		}
		wg.Wait()
		state, reason, status, _, _ := f.inbox(f.inboxID(ev.ID))
		if state != "dropped" || reason != "canceled" || status != "canceled" {
			t.Fatalf("race %d: %s %s %s", i, state, reason, status)
		}
	}
}

// Review H1: status updates of known rows do not depend on the reward still being ours
// (its Twitch id is cleared after a delete on Twitch).
func TestUpdateOfKnownRowAfterRewardGone(t *testing.T) {
	f := newFixture(t)
	ended := f.addAuction(true)
	id, ext := f.addRow(row{auctionID: ended})
	f.dir.mu.Lock()
	delete(f.dir.rewards, ourReward)
	f.dir.mu.Unlock()
	if code := f.update(redemption(ext, "A", "", 100, ourReward), eventsub.RedemptionFulfilled); code != 204 {
		t.Fatal(code)
	}
	if _, _, status, _, _ := f.inbox(id); status != "fulfilled" {
		t.Fatalf("status = %s", status)
	}
}

// Review M1: NUL anywhere in the event is stripped; the payment is stored.
func TestNULInEventIsStored(t *testing.T) {
	f := newFixture(t)
	ev := redemption("r-\x00nul", "Na\x00me", "lot\x00name", 100, ourReward)
	ev.UserID = "u-\x00x"
	ev.UserLogin = "lo\x00gin"
	b := body(t, eventsub.TypeRedemptionAdd, ev)
	if !strings.Contains(string(b), `\u0000`) {
		t.Fatal("the test body has no NUL")
	}
	for range 2 {
		if rec := f.send(b, req{}); rec.Code != 204 {
			t.Fatalf("NUL event: %d %s", rec.Code, rec.Body)
		}
	}
	var raw, msg, nick string
	if err := f.pool.QueryRow(f.ctx, `SELECT i.raw::text, t.message, p.nickname FROM inbox i
		JOIN bid_texts t ON t.bid_id = i.id JOIN participants p ON p.id = i.participant_id WHERE i.external_id = 'r-nul'`).
		Scan(&raw, &msg, &nick); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `\u0000`) || msg != "lotname" || nick == "" || !strings.Contains(raw, "lotname") {
		t.Fatalf("raw %s, message %q, nickname %q", raw, msg, nick)
	}
	if n := f.count(`SELECT count(*) FROM inbox`); n != 1 || f.jobsOf("inbox.deliver") != 1 {
		t.Fatalf("%d rows", n)
	}
}

func TestCleanRaw(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":"x"}`:              `{"a":"x"}`,
		`{"a":"x\u0000y"}`:       `{"a":"xy"}`,
		`{"a":"back\\u0000str"}`: `{"a":"back\\u0000str"}`, // an escaped backslash, not a NUL
		`{"a\u0000":["\u0000"]}`: `{"a":[""]}`,
		`{"a":"\u0000"`:          ``, // invalid JSON
	} {
		if got := string(cleanRaw([]byte(in))); got != want {
			t.Errorf("cleanRaw(%s) = %s, want %s", in, got, want)
		}
		if want != "" && !json.Valid([]byte(want)) {
			t.Errorf("want %s invalid", want)
		}
	}
	if !isDataError(&pgconn.PgError{Code: "22P05"}) || !isDataError(&pgconn.PgError{Code: "23514"}) || isDataError(&pgconn.PgError{Code: "40001"}) {
		t.Fatal("isDataError")
	}
}

// Review M1: a payload jsonb refuses for another reason (a lone surrogate) is retried
// without it; the payment is stored and nothing is counted as unstorable.
func TestRawRefusedByJSONBIsStoredWithoutIt(t *testing.T) {
	f := newFixture(t)
	b := body(t, eventsub.TypeRedemptionAdd, redemption("r-sur", "A", "x", 100, ourReward))
	b = []byte(strings.Replace(string(b), `"user_input":"x"`, `"user_input":"x\ud800"`, 1))
	if !strings.Contains(string(b), `\ud800`) {
		t.Fatal("no surrogate in the body")
	}
	if rec := f.send(b, req{}); rec.Code != 204 {
		t.Fatalf("lone surrogate: %d %s", rec.Code, rec.Body)
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE external_id = 'r-sur' AND raw IS NULL`); n != 1 {
		t.Fatalf("%d rows", n)
	}
	if got := metricValue(f.svc.m.unstorable.WithLabelValues("twitch")); got != 0 {
		t.Fatalf("unstorable = %v", got)
	}
}
