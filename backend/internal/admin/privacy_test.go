package admin

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/privacy"
)

// fakeLive is the engine's live read for the access export: one live auction per streamer.
type fakeLive struct {
	auctions map[string]dto.AuctionSummary
	states   map[string]dto.AuctionState
}

func (l *fakeLive) Current(_ context.Context, userID string) (*dto.AuctionSummary, error) {
	if s, ok := l.auctions[userID]; ok {
		return &s, nil
	}
	return nil, nil
}

func (l *fakeLive) AdminState(_ context.Context, _, auctionID string) (dto.AuctionState, error) {
	return l.states[auctionID], nil
}

func newUUID() string { return uuid.Must(uuid.NewV7()).String() }

// privacyWorld is two streamers and one viewer (Twitch id tw-77) with a Twitch identity at
// both, a typed name at one and a manual identity of their own account at the other, plus an
// ended auction with two of the viewer's bids.
type privacyWorld struct {
	s1, s2, viewer         string
	p1, p2, p3, p4, p5, p6 string // p1 s1 twitch; p2 s1 typed; p3 s2 twitch; p4 s2 user:viewer; p5 s1 someone else; p6 s2 typed, someone else
	ended, lot             string
	bidA, bidB, textKeyA   string
}

func (f *fixture) privacyWorld() privacyWorld {
	var w privacyWorld
	w.s1 = f.user("tw-s1", "S One", "priv_one", "user")
	w.s2 = f.user("tw-s2", "S Two", "priv_two", "user")
	w.viewer = f.user("tw-77", "Zyx_Quokka", "", "user")
	part := func(streamer, source, key, nick string) string {
		id := newUUID()
		f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, $3, $4, $5)`,
			id, streamer, source, key, nick)
		return id
	}
	w.p1 = part(w.s1, "twitch", "tw-77", "Zyx_Quokka")
	w.p2 = part(w.s1, "manual", "name:zyx_quokka", "Zyx_Quokka")
	w.p3 = part(w.s2, "twitch", "tw-77", "zyx_quokka")
	w.p4 = part(w.s2, "manual", "user:"+w.viewer, "Zyx_Quokka")
	w.p5 = part(w.s1, "twitch", "tw-88", "Someone")
	w.p6 = part(w.s2, "manual", "name:other", "Other")

	w.ended, w.lot = newUUID(), newUUID()
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, status, created_at, ended_at, end_method, final_seq, history_version)
		VALUES ($1, $2, 'Old one', 'games', 'ended', now() - interval '2 days', now() - interval '1 day', 'none', 10, 1)`, w.ended, w.s1)
	f.exec(`INSERT INTO history_lots (auction_id, lot_id, streamer_id, ended_at, number, name, type, lot_key, total, effective, place, won, bid_count, bidder_count)
		VALUES ($1, $2, $3, now() - interval '1 day', 1, 'Silksong', 'games', 'silksong', 300, 300, 1, true, 2, 1)`, w.ended, w.lot, w.s1)
	w.bidA, w.bidB, w.textKeyA = newUUID(), newUUID(), newUUID()
	for i, b := range []struct{ id, key string }{{w.bidA, w.textKeyA}, {w.bidB, w.bidB}} {
		f.exec(`INSERT INTO history_bids (auction_id, bid_id, streamer_id, lot_id, participant_id, text_key, source, amount, staff, created_at, ended_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'twitch', 150, false, now() - interval '36 hours' + $7 * interval '1 minute', now() - interval '1 day')`,
			w.ended, b.id, w.s1, w.lot, w.p1, b.key, i)
	}
	f.exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
		VALUES ($1, $2, $3, 'first message', now(), now() + interval '12 months')`, w.textKeyA, w.s1, w.p1)
	return w
}

func (f *fixture) privacyRequest(kind, status, twitchID string, handles, nicknames []string) string {
	id := newUUID()
	hash := sha256.Sum256([]byte(id))
	var closed *time.Time
	if status == "done" || status == "rejected" {
		now := time.Now()
		closed = &now
	}
	var tw *string
	if twitchID != "" {
		tw = &twitchID
	}
	f.exec(`INSERT INTO privacy_requests (id, kind, status, status_token_hash, handles, nicknames, details, twitch_user_id, closed_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'please', $7, $8)`, id, kind, status, hash[:], handles, nicknames, tw, closed)
	return id
}

func candidateIDs(ps []dto.AdminParticipant) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ParticipantID
	}
	slices.Sort(out)
	return out
}

func sorted(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// Participant lookup (§7.3): a verified Twitch id finds the Twitch identity at every streamer
// and the account's own manual identity; handle × nickname is exact and case-insensitive.
// Audited with the ids, never the nickname.
func TestParticipantLookup(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")

	var got dto.AdminParticipants
	f.do(c, "GET", "/admin/api/participants?twitchId=tw-77", nil).decode(t, &got)
	if ids := candidateIDs(got.Items); !slices.Equal(ids, sorted(w.p1, w.p3, w.p4)) {
		t.Errorf("by twitch id = %v", ids)
	}
	for _, p := range got.Items {
		if p.ParticipantID == w.p1 && (p.Bids != 2 || p.FirstAt == nil || p.LastAt == nil || p.Handle != "priv_one" || p.Source != "twitch") {
			t.Errorf("p1 = %+v", p)
		}
	}
	got = dto.AdminParticipants{}
	f.do(c, "GET", "/admin/api/participants?handle=priv_one&nickname=ZYX_QUOKKA", nil).decode(t, &got)
	if ids := candidateIDs(got.Items); !slices.Equal(ids, sorted(w.p1, w.p2)) {
		t.Errorf("by nickname = %v", ids)
	}
	for _, q := range []string{"", "?handle=priv_one", "?nickname=x", "?twitchId=1&handle=priv_one&nickname=x",
		"?handle=priv_one&nickname=" + strings.Repeat("x", 65)} {
		if r := f.do(c, "GET", "/admin/api/participants"+q, nil); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %d", q, r.StatusCode)
		}
	}
	rows := f.auditRows()
	if len(rows) != 2 || !strings.HasPrefix(rows[0], "participant.search participant ") || strings.Contains(strings.ToLower(strings.Join(rows, " ")), "quokka") {
		t.Errorf("audit %v", rows)
	}
	if n := f.count(`SELECT count(*) FROM admin_audit WHERE summary::text ILIKE '%quokka%'`); n != 0 {
		t.Errorf("nickname in audit summary")
	}
}

// Privacy queue and detail (§7.3): the working queue oldest first, closed ones apart, 50 per
// page; the detail suggests candidates. Each read leaves one privacy.view row.
func TestPrivacyQueueAndDetail(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")

	r1 := f.privacyRequest("erasure", "open", "tw-77", []string{"priv_one"}, []string{"Zyx_Quokka"})
	r2 := f.privacyRequest("access", "open", "", []string{"priv_two"}, []string{"nobody"})
	r3 := f.privacyRequest("erasure", "done", "", []string{"priv_one"}, nil)
	f.privacyRequest("erasure", "rejected", "", []string{"priv_one"}, nil)

	var list dto.AdminPrivacyRequests
	f.do(c, "GET", "/admin/api/privacy-requests", nil).decode(t, &list)
	if len(list.Items) != 2 || list.Items[0].ID != r1 || list.Items[1].ID != r2 || list.NextCursor != "" {
		t.Fatalf("queue %+v", list)
	}
	if it := list.Items[0]; it.Kind != "erasure" || it.TwitchUserID != "tw-77" || !slices.Equal(it.Handles, []string{"priv_one"}) || it.Candidates != nil {
		t.Errorf("row %+v", it)
	}
	list = dto.AdminPrivacyRequests{}
	f.do(c, "GET", "/admin/api/privacy-requests?status=done", nil).decode(t, &list)
	if len(list.Items) != 1 || list.Items[0].ID != r3 || list.Items[0].ClosedAt == nil {
		t.Errorf("done %+v", list)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests?status=bogus", nil); r.StatusCode != http.StatusBadRequest {
		t.Errorf("bogus status %d", r.StatusCode)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests?cursor=nope", nil); r.StatusCode != http.StatusBadRequest {
		t.Errorf("bad cursor %d", r.StatusCode)
	}

	var p dto.AdminPrivacyRequest
	f.do(c, "GET", "/admin/api/privacy-requests/"+r1, nil).decode(t, &p)
	if ids := candidateIDs(p.Candidates); !slices.Equal(ids, sorted(w.p1, w.p2, w.p3, w.p4)) {
		t.Errorf("candidates %v", ids)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+newUUID(), nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown %d", r.StatusCode)
	}

	// Paging: 50 more open requests.
	f.exec(`INSERT INTO privacy_requests (id, kind, status, status_token_hash, handles, created_at)
		SELECT gen_random_uuid(), 'erasure', 'open', sha256(i::text::bytea), '{priv_one}', now() + i * interval '1 second'
		FROM generate_series(1, 50) i`)
	var seen []string
	cursor := ""
	for range 3 {
		var page dto.AdminPrivacyRequests
		f.do(c, "GET", "/admin/api/privacy-requests?cursor="+cursor, nil).decode(t, &page)
		for _, it := range page.Items {
			seen = append(seen, it.ID)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	if len(seen) != 52 || seen[0] != r1 || seen[1] != r2 {
		t.Errorf("paged %d items", len(seen))
	}
	want := []string{"privacy.view privacy_request " + r1 + "," + r2, "privacy.view privacy_request " + r3,
		"privacy.view privacy_request " + r1}
	if rows := f.auditRows(); len(rows) != 5 || !slices.Equal(rows[:3], want) {
		t.Errorf("audit %v", rows)
	}
}

// Execute (§7.3, §8.2): re-login, erasure kind, open or failed, known participants; the
// request turns running with its scope and the job is queued in the same transaction.
func TestExecuteErasure(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	admin := f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")
	r1 := f.privacyRequest("erasure", "open", "tw-77", []string{"priv_one"}, []string{"Zyx_Quokka"})
	access := f.privacyRequest("access", "open", "tw-77", nil, nil)
	scope := []string{w.p1, w.p2, w.p3, w.p4}
	body := dto.PrivacyExecute{ParticipantIDs: scope, Reason: "verified by Twitch login"}
	path := "/admin/api/privacy-requests/" + r1 + "/execute"

	f.advance(11 * time.Minute)
	if r := f.do(c, "POST", path, body); r.StatusCode != http.StatusUnauthorized || r.code() != "reauth_required" {
		t.Fatalf("stale session: %d %s", r.StatusCode, r.Body)
	}
	f.clock.Store(0)
	for _, b := range []dto.PrivacyExecute{{Reason: "x"}, {ParticipantIDs: []string{"nope"}, Reason: "x"},
		{ParticipantIDs: scope}, {ParticipantIDs: []string{newUUID()}, Reason: "x"}} {
		if r := f.do(c, "POST", path, b); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%+v: %d", b, r.StatusCode)
		}
	}
	// PD5-17: beyond the verified Twitch identity only the streamers named in the request.
	free := f.privacyRequest("erasure", "open", "", []string{"priv_one"}, []string{"Zyx_Quokka"})
	for id, ids := range map[string][]string{r1: {w.p1, w.p6}, free: {w.p2, w.p3}} {
		r := f.do(c, "POST", "/admin/api/privacy-requests/"+id+"/execute", dto.PrivacyExecute{ParticipantIDs: ids, Reason: "x"})
		if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(r.Body), "named in the request") {
			t.Errorf("out of scope: %d %s", r.StatusCode, r.Body)
		}
	}
	if r := f.do(c, "POST", "/admin/api/privacy-requests/"+access+"/execute", body); r.StatusCode != http.StatusConflict {
		t.Errorf("access request: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", path, body); r.StatusCode != http.StatusAccepted {
		t.Fatalf("execute: %d %s", r.StatusCode, r.Body)
	}
	if n := f.count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'running' AND cardinality(scope) = 4
		AND decided_by = $2 AND decision_reason = 'verified by Twitch login'`, r1, admin); n != 1 {
		t.Error("request not running with its scope")
	}
	if n := f.count(`SELECT count(*) FROM river_job WHERE kind = 'privacy.erase' AND args->>'requestId' = $1`, r1); n != 1 {
		t.Errorf("jobs = %d", n)
	}
	if r := f.do(c, "POST", path, body); r.StatusCode != http.StatusConflict {
		t.Errorf("second execute: %d", r.StatusCode)
	}

	// The job (run here by hand) finishes it; the detail then shows the candidates erased.
	if _, err := privacy.NewEraser(privacy.EraserOptions{Pool: f.pool, Logger: slog.New(slog.DiscardHandler)}).Erase(context.Background(), r1); err != nil {
		t.Fatal(err)
	}
	var p dto.AdminPrivacyRequest
	f.do(c, "GET", "/admin/api/privacy-requests/"+r1, nil).decode(t, &p)
	if p.Status != "done" || p.ClosedAt == nil || len(p.Scope) != 4 {
		t.Errorf("after the job: %+v", p)
	}
	for _, cand := range p.Candidates {
		if cand.ParticipantID == w.p1 && (!cand.Erased || cand.Nickname != "Anonymous") {
			t.Errorf("p1 after erasure %+v", cand)
		}
	}
	if n := f.count(`SELECT count(*) FROM erasure_log WHERE request_id = $1 AND executed_by = $2`, r1, admin); n != 4 {
		t.Errorf("erasure_log = %d", n)
	}
	// A failed request may be executed again.
	f.exec(`UPDATE privacy_requests SET status = 'failed', closed_at = NULL WHERE id = $1`, r1)
	if r := f.do(c, "POST", path, dto.PrivacyExecute{ParticipantIDs: scope[:1], Reason: "retry"}); r.StatusCode != http.StatusAccepted {
		t.Errorf("re-execute failed request: %d", r.StatusCode)
	}
	if rows := f.auditRows(); slices.Index(rows, "privacy.execute privacy_request "+r1) < 0 || len(rows) != 3 {
		t.Errorf("audit %v", rows)
	}
}

// Reject closes an open or failed request; anything else is a conflict.
func TestRejectPrivacy(t *testing.T) {
	f := newFixture(t)
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")
	open := f.privacyRequest("access", "open", "", []string{"someone"}, nil)
	done := f.privacyRequest("erasure", "done", "", []string{"someone"}, nil)

	if r := f.do(c, "POST", "/admin/api/privacy-requests/"+open+"/reject", dto.AdminReason{}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("no reason: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", "/admin/api/privacy-requests/"+done+"/reject", dto.AdminReason{Reason: "x"}); r.StatusCode != http.StatusConflict {
		t.Errorf("done: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", "/admin/api/privacy-requests/"+open+"/reject", dto.AdminReason{Reason: "no such streamer"}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("reject: %d %s", r.StatusCode, r.Body)
	}
	if n := f.count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'rejected' AND closed_at IS NOT NULL
		AND decision_reason = 'no such streamer'`, open); n != 1 {
		t.Error("not rejected")
	}
	if r := f.do(c, "POST", "/admin/api/privacy-requests/"+open+"/reject", dto.AdminReason{Reason: "x"}); r.StatusCode != http.StatusConflict {
		t.Errorf("again: %d", r.StatusCode)
	}
	if rows := f.auditRows(); !slices.Equal(rows, []string{"privacy.reject privacy_request " + open}) {
		t.Errorf("audit %v", rows)
	}
}

// Access export (§8.3): ended bids from history_bids, live ones from the engine as the
// streamer, messages from bid_texts; the first export closes the request.
func TestAccessExport(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")
	req := f.privacyRequest("access", "open", "tw-77", nil, nil)
	erasure := f.privacyRequest("erasure", "open", "tw-77", nil, nil)

	live, liveBid, splitPart, splitGroup := newUUID(), newUUID(), newUUID(), newUUID()
	f.exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
		VALUES ($1, $2, $3, 'live message', now(), now() + interval '12 months')`, liveBid, w.s2, w.p3)
	amount := int64(70)
	f.live.auctions = map[string]dto.AuctionSummary{w.s2: {ID: live, Name: "Tonight"}}
	f.live.states = map[string]dto.AuctionState{live: {
		Lots: []dto.Lot{{LotHeader: dto.LotHeader{ID: newUUID(), Number: 1, Name: "Hades"}, Bids: []dto.Bid{
			{ID: liveBid, ParticipantID: w.p3, Amount: &amount, CreatedAt: time.Now()},
			{ID: newUUID(), ParticipantID: w.p4, Amount: &amount, CreatedAt: time.Now()}, // not exported
		}}},
		Pending: []dto.Bid{{ID: splitPart, SplitGroupID: splitGroup, ParticipantID: w.p3, Amount: &amount, CreatedAt: time.Now()}},
	}}

	path := "/admin/api/privacy-requests/" + req + "/export?participantIds=" + w.p1 + "," + w.p3
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+req+"/export", nil); r.StatusCode != http.StatusBadRequest {
		t.Errorf("no ids: %d", r.StatusCode)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+req+"/export?participantIds="+newUUID(), nil); r.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown id: %d", r.StatusCode)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+erasure+"/export?participantIds="+w.p1, nil); r.StatusCode != http.StatusConflict {
		t.Errorf("erasure request: %d", r.StatusCode)
	}
	// PD5-17 as for an erasure: beyond the verified Twitch identity only the streamers named.
	free := f.privacyRequest("access", "open", "", []string{"priv_one"}, []string{"Zyx_Quokka"})
	for id, ids := range map[string]string{req: w.p1 + "," + w.p6, free: w.p2 + "," + w.p3} {
		r := f.do(c, "GET", "/admin/api/privacy-requests/"+id+"/export?participantIds="+ids, nil)
		if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(r.Body), "named in the request") {
			t.Errorf("out of scope: %d %s", r.StatusCode, r.Body)
		}
	}
	if n := f.count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'open'`, free); n != 1 {
		t.Error("a refused export closed the request")
	}
	f.advance(11 * time.Minute)
	if r := f.do(c, "GET", path, nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("stale: %d", r.StatusCode)
	}
	f.clock.Store(0)

	r := f.do(c, "GET", path, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.Header.Get("Content-Disposition"), "privacy-export-"+req+".json") {
		t.Fatalf("export: %d %v %s", r.StatusCode, r.Header, r.Body)
	}
	var out dto.AccessExport
	r.decode(t, &out)
	if len(out.Participants) != 2 {
		t.Fatalf("participants %+v", out.Participants)
	}
	ended, liveP := out.Participants[0], out.Participants[1]
	if ended.Handle != "priv_one" || ended.Nickname != "Zyx_Quokka" || len(ended.Bids) != 2 {
		t.Fatalf("ended participant %+v", ended)
	}
	if b := ended.Bids[0]; b.AuctionID != w.ended || b.AuctionName != "Old one" || b.LotName != "Silksong" || b.Amount != 150 ||
		b.EndedAt == nil || b.Message == nil || *b.Message != "first message" {
		t.Errorf("ended bid %+v", b)
	}
	if b := ended.Bids[1]; b.Message != nil {
		t.Errorf("bid without a text has message %q", *b.Message)
	}
	if liveP.Handle != "priv_two" || len(liveP.Bids) != 2 {
		t.Fatalf("live participant %+v", liveP)
	}
	if b := liveP.Bids[0]; b.AuctionID != live || b.AuctionName != "Tonight" || b.LotName != "Hades" || b.EndedAt != nil ||
		b.Amount != 70 || b.Message == nil || *b.Message != "live message" {
		t.Errorf("live bid %+v", b)
	}
	if b := liveP.Bids[1]; b.LotName != "" || b.Message != nil {
		t.Errorf("pending bid %+v", b)
	}
	if n := f.count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'done' AND closed_at IS NOT NULL AND cardinality(scope) = 2`, req); n != 1 {
		t.Error("request not done")
	}
	if r := f.do(c, "GET", path, nil); r.StatusCode != http.StatusOK {
		t.Errorf("second download: %d", r.StatusCode)
	}
	// Re-downloading without participantIds uses the recorded scope; differing IDs are rejected (409).
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+req+"/export", nil); r.StatusCode != http.StatusOK {
		t.Errorf("re-download using saved scope: %d %s", r.StatusCode, r.Body)
	}
	if r := f.do(c, "GET", "/admin/api/privacy-requests/"+req+"/export?participantIds="+w.p5, nil); r.StatusCode != http.StatusConflict {
		t.Errorf("re-download with different participantIds: %d %s", r.StatusCode, r.Body)
	}
	want := []string{"privacy.export privacy_request " + req, "privacy.export privacy_request " + req, "privacy.export privacy_request " + req}
	if rows := f.auditRows(); !slices.Equal(rows, want) {
		t.Errorf("audit %v", rows)
	}
}

// Identity matches (verified Twitch ID) are flagged separately from nickname-only suggestions.
func TestPrivacyCandidateIdentityProvenance(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	// Another Twitch user at s1 who happens to share the requested nickname.
	otherTwitch := newUUID()
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', 'tw-999', 'Zyx_Quokka')`,
		otherTwitch, w.s1)
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")
	req := f.privacyRequest("erasure", "open", "tw-77", []string{"priv_one"}, []string{"Zyx_Quokka"})

	var detail dto.AdminPrivacyRequest
	f.do(c, "GET", "/admin/api/privacy-requests/"+req, nil).decode(t, &detail)
	byID := map[string]dto.AdminParticipant{}
	for _, cand := range detail.Candidates {
		byID[cand.ParticipantID] = cand
	}
	for _, id := range []string{w.p1, w.p3, w.p4} {
		if !byID[id].IdentityMatch {
			t.Errorf("expected identityMatch=true for %s, got %+v", id, byID[id])
		}
	}
	for _, id := range []string{w.p2, otherTwitch} {
		cand, ok := byID[id]
		if !ok {
			t.Fatalf("missing nickname candidate %s", id)
		}
		if cand.IdentityMatch {
			t.Errorf("expected identityMatch=false for nickname match %s, got %+v", id, cand)
		}
	}
}

// Access export deduplicates bids present in both live state and history_bids (preferring
// the ended record) and refuses to close while an ended auction awaits projection.
func TestAccessExportDeduplicatesAndWaitsForProjection(t *testing.T) {
	f := newFixture(t)
	w := f.privacyWorld()
	f.user("tw-admin", "Admin", "", "admin")
	c := f.admin("tw-admin")
	req := f.privacyRequest("access", "open", "tw-77", nil, nil)

	// Simulate an auction that was still live when liveBids ran, and projected before the tx:
	// w.bidA appears in both live state and history_bids.
	amount := int64(150)
	f.live.auctions = map[string]dto.AuctionSummary{w.s1: {ID: w.ended, Name: "Old one"}}
	f.live.states = map[string]dto.AuctionState{w.ended: {
		Lots: []dto.Lot{{LotHeader: dto.LotHeader{ID: w.lot, Number: 1, Name: "Silksong"}, Bids: []dto.Bid{
			{ID: w.bidA, ParticipantID: w.p1, Amount: &amount, CreatedAt: time.Now()},
		}}},
	}}

	// While another ended auction at s1 is still unprojected (history_version IS NULL), export
	// returns 503 without marking the request done.
	unprojected := newUUID()
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, status, created_at, ended_at, end_method, final_seq)
		VALUES ($1, $2, 'Just ended', 'games', 'ended', now() - interval '1 hour', now(), 'none', 3)`, unprojected, w.s1)
	path := "/admin/api/privacy-requests/" + req + "/export?participantIds=" + w.p1
	if r := f.do(c, "GET", path, nil); r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unprojected ended auction: got %d %s, want 503", r.StatusCode, r.Body)
	}
	if n := f.count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'open'`, req); n != 1 {
		t.Fatal("request must remain open while projection is pending")
	}

	// Once projected, the export succeeds and includes w.bidA once (with endedAt set).
	f.exec(`UPDATE auctions SET history_version = 1 WHERE id = $1`, unprojected)
	r := f.do(c, "GET", path, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("export after projection: %d %s", r.StatusCode, r.Body)
	}
	var out dto.AccessExport
	r.decode(t, &out)
	if len(out.Participants) != 1 || len(out.Participants[0].Bids) != 2 {
		t.Fatalf("expected 2 deduplicated bids, got %+v", out.Participants)
	}
	for _, b := range out.Participants[0].Bids {
		if b.EndedAt == nil {
			t.Errorf("expected ended record to take precedence over live duplicate: %+v", b)
		}
	}
}
