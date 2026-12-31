package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
)

// effectLog records the after-commit effects of a block.
type effectLog struct {
	mu    sync.Mutex
	calls []string
}

func (e *effectLog) add(s string) { e.mu.Lock(); e.calls = append(e.calls, s); e.mu.Unlock() }

func (e *effectLog) take() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.calls
	e.calls = nil
	return out
}

func (e *effectLog) Block(_ context.Context, id string) error {
	e.add("engine.block " + id)
	return nil
}
func (e *effectLog) Unblock(id string) { e.add("engine.unblock " + id) }
func (e *effectLog) SetListening(_ context.Context, id string, on bool) error {
	if on {
		e.add("listening.on " + id)
	} else {
		e.add("listening.off " + id)
	}
	return nil
}

func (f *fixture) recordEffects() *effectLog {
	log := &effectLog{}
	f.handlers.effects = BlockEffects{Engine: log, Listening: log,
		ForgetUser: func(id string) { log.add("forget " + id) }, CloseUser: func(id string) { log.add("close " + id) }}
	return log
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestBlockAndUnblock(t *testing.T) {
	f := newFixture(t)
	effects := f.recordEffects()
	adminID := f.user("1", "Boss", "", "admin")
	streamer := f.user("200", "S", "streamer_one", "user")
	viewer := f.user("300", "V", "", "user")
	f.exec(`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
		VALUES (gen_random_uuid(), $1, 'twitch', '200', 'streamer_one', 'active', '{}')`, streamer)
	rec := httptest.NewRecorder()
	if err := f.appSess.Create(context.Background(), rec, streamer, "test"); err != nil {
		t.Fatal(err)
	}
	token := rec.Result().Cookies()[0]
	c := f.admin("1")

	body := dto.AdminReason{Reason: "abuse"}
	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/block", dto.AdminReason{}); r.StatusCode != 400 {
		t.Fatalf("no reason: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/block", body); r.StatusCode != 204 {
		t.Fatalf("block: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM users WHERE id = $1 AND blocked_at IS NOT NULL AND blocked_reason = 'abuse'`, streamer) != 1 ||
		f.count(`SELECT count(*) FROM sessions WHERE user_id = $1`, streamer) != 0 ||
		f.count(`SELECT count(*) FROM integration_connections WHERE streamer_id = $1 AND NOT listening`, streamer) != 1 ||
		f.count(`SELECT count(*) FROM cdn_purges WHERE tag = 's:streamer_one'`) != 1 {
		t.Fatal("block transaction incomplete")
	}
	if got := effects.take(); !slices.Equal(got, []string{"forget " + streamer, "close " + streamer, "engine.block " + streamer, "listening.off " + streamer}) {
		t.Fatalf("effects %v", got)
	}
	// The session lookup refuses a blocked user even with a live row.
	f.exec(`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (sha256(convert_to($2::text, 'UTF8')), $1, now() + interval '1 day')`, streamer, token.Value)
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(token)
	if _, err := f.appSess.Lookup(r); err != auth.ErrNotFound {
		t.Fatalf("blocked lookup: %v", err)
	}

	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/block", body); r.StatusCode != 409 {
		t.Fatalf("second block: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", "/admin/api/users/"+adminID+"/block", body); r.StatusCode != 409 {
		t.Fatalf("self block: %d", r.StatusCode)
	}
	// A viewer (no handle): sessions end, no streamer effects.
	if r := f.do(c, "POST", "/admin/api/users/"+viewer+"/block", body); r.StatusCode != 204 {
		t.Fatalf("block viewer: %d", r.StatusCode)
	}
	if got := effects.take(); !slices.Equal(got, []string{"forget " + viewer, "close " + viewer}) {
		t.Fatalf("viewer effects %v", got)
	}

	// Re-login: after 10 minutes, block and unblock answer 401 reauth_required.
	f.advance(10*time.Minute + time.Second)
	for _, path := range []string{"/block", "/unblock"} {
		if r := f.do(c, "POST", "/admin/api/users/"+streamer+path, body); r.StatusCode != 401 || r.code() != dto.CodeReauthRequired {
			t.Fatalf("%s stale: %d %s", path, r.StatusCode, r.Body)
		}
	}
	f.clock.Store(0)
	c = f.admin("1")

	f.exec(`DELETE FROM cdn_purges`)
	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/unblock", dto.AdminReason{Reason: "appeal"}); r.StatusCode != 204 {
		t.Fatalf("unblock: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM users WHERE id = $1 AND blocked_at IS NULL AND blocked_reason IS NULL`, streamer) != 1 ||
		f.count(`SELECT count(*) FROM integration_connections WHERE streamer_id = $1 AND NOT listening`, streamer) != 1 ||
		f.count(`SELECT count(*) FROM cdn_purges WHERE tag = 's:streamer_one'`) != 1 {
		t.Fatal("unblock transaction incomplete (listening must stay off)")
	}
	if got := effects.take(); !slices.Equal(got, []string{"engine.unblock " + streamer}) {
		t.Fatalf("unblock effects %v", got)
	}
	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/unblock", dto.AdminReason{Reason: "x"}); r.StatusCode != 409 {
		t.Fatalf("second unblock: %d", r.StatusCode)
	}
	if got := f.auditRows(); !slices.Equal(got, []string{"user.block user " + streamer, "user.block user " + viewer, "user.unblock user " + streamer}) {
		t.Fatalf("audit %v", got)
	}
}

func TestReportsQueueAndResolve(t *testing.T) {
	f := newFixture(t)
	effects := f.recordEffects()
	f.user("1", "Boss", "", "admin")
	s1 := f.user("200", "S", "streamer_one", "user")
	s2 := f.user("201", "T", "streamer_two", "user")
	auction, lot2, lot3 := "0193b000-0000-7000-8000-000000000001", "0193b000-0000-7000-8000-0000000000a2", "0193b000-0000-7000-8000-0000000000a3"
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'A', 'games', now())`, auction, s1)
	f.exec(`INSERT INTO auction_snapshots (auction_id, seq, v, state) VALUES ($1, 1, 1, $2)`, auction,
		`{"lots":[{"id":"`+lot2+`","number":2,"name":"Bad"}]}`)
	f.exec(`INSERT INTO history_lots (auction_id, lot_id, streamer_id, ended_at, number, name, type, lot_key, total, effective, place, won, bid_count, bidder_count)
		VALUES ($1, $2, $3, now(), 3, 'Three', 'games', 'name:three', 0, 0, 1, false, 0, 0)`, auction, lot3, s1)
	p1 := "0193b000-0000-7000-8000-0000000000b1"
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '9', 'rude')`, p1, s1)
	p2 := "0193b000-0000-7000-8000-0000000000b2"
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '9', 'rude')`, p2, s2)

	n := 0
	report := func(streamer, kind string, lot *int, text, category, message string) string {
		n++
		id := "0193c000-0000-7000-8000-" + strings.Repeat("0", 10) + string(rune('a'+n/10)) + string(rune('0'+n%10))
		var auctionID any
		if kind == "lot" {
			auctionID = auction
		}
		f.exec(`INSERT INTO reports (id, streamer_id, target_kind, auction_id, lot_number, target_text, category, message, created_at)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, now() + make_interval(secs => $9))`,
			id, streamer, kind, auctionID, lot, text, category, message, n)
		return id
	}
	two, three := 2, 3
	lotA := report(s1, "lot", &two, "Bad", "offensive", "a slur")
	lotB := report(s1, "lot", &two, "bad", "other", "")
	nick := report(s1, "nickname", nil, "rude", "offensive", "")
	page := report(s2, "page", nil, "", "impersonation", "")
	lot3r := report(s1, "lot", &three, "Three", "other", "")
	c := f.admin("1")

	r := f.do(c, "GET", "/admin/api/reports?status=open", nil)
	var groups dto.AdminReportGroups
	r.decode(t, &groups)
	if r.StatusCode != 200 || len(groups.Groups) != 4 || groups.NextCursor != "" {
		t.Fatalf("groups: %d %s", r.StatusCode, r.Body)
	}
	g := groups.Groups[0]
	if g.Count != 2 || !slices.Equal(g.ReportIDs, []string{lotA, lotB}) || g.Handle != "streamer_one" || *g.LotNumber != 2 ||
		g.Categories["offensive"] != 1 || g.Categories["other"] != 1 {
		t.Fatalf("lot group %+v", g)
	}

	r = f.do(c, "GET", "/admin/api/reports/"+lotA, nil)
	var rep dto.AdminReport
	r.decode(t, &rep)
	if !rep.HasMessage || rep.Message != "" {
		t.Fatalf("collapsed: %s", r.Body)
	}
	r = f.do(c, "GET", "/admin/api/reports/"+lotA+"?reveal=1", nil)
	r.decode(t, &rep)
	if rep.Message != "a slur" {
		t.Fatalf("reveal: %s", r.Body)
	}

	resolve := func(body dto.ReportResolve) response { return f.do(c, "POST", "/admin/api/reports/resolve", body) }
	if r := resolve(dto.ReportResolve{IDs: []string{lotA, nick}, Action: "hide_lot_name", Reason: "x"}); r.StatusCode != 400 {
		t.Fatalf("lot name for a nickname report: %d", r.StatusCode)
	}
	if r := resolve(dto.ReportResolve{IDs: []string{lotA, page}, Action: "hide_nickname", ParticipantID: p1, Reason: "x"}); r.StatusCode != 400 {
		t.Fatalf("two streamers: %d", r.StatusCode)
	}
	if r := resolve(dto.ReportResolve{IDs: []string{lotA, lotB}, Action: "hide_lot_name", Reason: "slur"}); r.StatusCode != 204 {
		t.Fatalf("hide lot name: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM public_redactions WHERE kind = 'lot' AND lot_id = $1 AND by_admin`, lot2) != 1 ||
		f.count(`SELECT count(*) FROM reports WHERE status = 'actioned' AND resolution = 'hide_lot_name' AND resolved_at IS NOT NULL`) != 2 ||
		f.count(`SELECT count(*) FROM cdn_purges WHERE tag = 's:streamer_one'`) != 1 {
		t.Fatal("hide_lot_name incomplete")
	}
	if r := resolve(dto.ReportResolve{IDs: []string{lotA}, Action: "dismiss", Reason: "x"}); r.StatusCode != 409 {
		t.Fatalf("closed: %d", r.StatusCode)
	}
	// An ended auction's lot is found in the read model; the streamer's own redaction of it
	// becomes the admin's.
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id) VALUES (gen_random_uuid(), $1, 'lot', $2, $3)`, s1, auction, lot3)
	if r := resolve(dto.ReportResolve{IDs: []string{lot3r}, Action: "hide_lot_name", Reason: "x"}); r.StatusCode != 204 {
		t.Fatalf("history lot: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM public_redactions WHERE lot_id = $1 AND by_admin`, lot3) != 1 {
		t.Fatal("existing redaction not taken over")
	}
	// A lot added to the running auction after its last snapshot is found in the live state.
	freshLot, seven := newUUID(), 7
	f.live.states = map[string]dto.AuctionState{auction: {Lots: []dto.Lot{{ID: freshLot, Number: seven, Name: "Fresh"}}}}
	fresh := report(s1, "lot", &seven, "Fresh", "offensive", "")
	if r := resolve(dto.ReportResolve{IDs: []string{fresh}, Action: "hide_lot_name", Reason: "x"}); r.StatusCode != 204 {
		t.Fatalf("fresh live lot: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM public_redactions WHERE auction_id = $1 AND lot_id = $2 AND by_admin`, auction, freshLot) != 1 {
		t.Fatal("fresh live lot not hidden")
	}
	if r := resolve(dto.ReportResolve{IDs: []string{nick}, Action: "hide_nickname", ParticipantID: p2, Reason: "x"}); r.StatusCode != 400 {
		t.Fatalf("other streamer's participant: %d", r.StatusCode)
	}
	if r := resolve(dto.ReportResolve{IDs: []string{nick}, Action: "hide_nickname", ParticipantID: p1, Reason: "x"}); r.StatusCode != 204 {
		t.Fatalf("hide nickname: %d", r.StatusCode)
	}
	if f.count(`SELECT count(*) FROM public_redactions WHERE kind = 'participant' AND participant_id = $1 AND by_admin`, p1) != 1 {
		t.Fatal("nickname redaction")
	}

	// block_streamer needs a fresh login.
	f.advance(11 * time.Minute)
	if r := resolve(dto.ReportResolve{IDs: []string{page}, Action: "block_streamer", Reason: "x"}); r.StatusCode != 401 || r.code() != dto.CodeReauthRequired {
		t.Fatalf("stale block: %d", r.StatusCode)
	}
	f.clock.Store(0)
	c = f.admin("1")
	if r := resolve(dto.ReportResolve{IDs: []string{page}, Action: "block_streamer", Reason: "impersonation"}); r.StatusCode != 204 {
		t.Fatalf("block streamer: %d %s", r.StatusCode, r.Body)
	}
	if f.count(`SELECT count(*) FROM users WHERE id = $1 AND blocked_at IS NOT NULL`, s2) != 1 {
		t.Fatal("not blocked")
	}
	if got := effects.take(); !slices.Contains(got, "engine.block "+s2) {
		t.Fatalf("effects %v", got)
	}

	r = f.do(c, "GET", "/admin/api/reports?status=closed", nil)
	r.decode(t, &groups)
	if len(groups.Groups) != 5 || groups.Groups[0].ReportIDs[0] != fresh || groups.Groups[1].ReportIDs[0] != lot3r {
		t.Fatalf("closed groups: %s", r.Body)
	}
	if r := f.do(c, "GET", "/admin/api/reports?status=open", nil); !strings.Contains(string(r.Body), `"groups":[]`) {
		t.Fatalf("open after resolve: %s", r.Body)
	}

	want := []string{"report.list report ", "report.view report " + lotA, "report.reveal report " + lotA,
		"report.resolve report " + lotA + "," + lotB, "report.resolve report " + lot3r, "report.resolve report " + fresh, "report.resolve report " + nick,
		"report.resolve report " + page, "report.list report ", "report.list report "}
	if got := f.auditRows(); !slices.Equal(got, want) {
		t.Fatalf("audit\n got %v\nwant %v", got, want)
	}
}

func TestReportGroupPaging(t *testing.T) {
	f := newFixture(t)
	f.user("1", "Boss", "", "admin")
	s := f.user("200", "S", "streamer_one", "user")
	f.exec(`INSERT INTO reports (id, streamer_id, target_kind, target_text, category, created_at)
		SELECT gen_random_uuid(), $1, 'nickname', 'nick' || i, 'other', now() + make_interval(secs => i) FROM generate_series(1, 120) i`, s)
	c := f.admin("1")
	seen := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		r := f.do(c, "GET", "/admin/api/reports?status=open&cursor="+cursor, nil)
		var g dto.AdminReportGroups
		r.decode(t, &g)
		for _, x := range g.Groups {
			if seen[x.Key] {
				t.Fatalf("duplicate group %s", x.Key)
			}
			seen[x.Key] = true
		}
		if g.NextCursor == "" {
			break
		}
		cursor = g.NextCursor
		if page > 5 {
			t.Fatal("no end")
		}
	}
	if len(seen) != 120 {
		t.Fatalf("groups %d", len(seen))
	}
	if r := f.do(c, "GET", "/admin/api/reports?cursor=bad", nil); r.StatusCode != 400 {
		t.Fatalf("bad cursor: %d", r.StatusCode)
	}
}

func TestAuditViewer(t *testing.T) {
	f := newFixture(t)
	adminID := f.user("1", "Boss", "", "admin")
	f.exec(`INSERT INTO admin_audit (admin_id, action, target_kind, target_id) SELECT $1, 'user.view', 'user', 'u' || (i % 3) FROM generate_series(1, 150) i`, adminID)
	f.exec(`INSERT INTO admin_audit (action, target_kind, target_id) VALUES ('admin.grant', 'user', 'cli')`)
	c := f.admin("1")

	r := f.do(c, "GET", "/admin/api/audit", nil)
	var l dto.AuditList
	r.decode(t, &l)
	if len(l.Items) != 100 || l.NextCursor == "" || l.Items[0].Action != "admin.grant" || l.Items[0].AdminID != "" || string(l.Items[0].Summary) != "{}" {
		t.Fatalf("page 1: %d items, cursor %q, first %+v", len(l.Items), l.NextCursor, l.Items[0])
	}
	r = f.do(c, "GET", "/admin/api/audit?cursor="+l.NextCursor, nil)
	l = dto.AuditList{}
	r.decode(t, &l)
	// 151 seeded rows + the audit.view of page 1 (newer than the cursor): 51 left.
	if len(l.Items) != 51 || l.NextCursor != "" {
		t.Fatalf("page 2: %d %q", len(l.Items), l.NextCursor)
	}
	r = f.do(c, "GET", "/admin/api/audit?admin="+adminID+"&targetKind=user&targetId=u1", nil)
	r.decode(t, &l)
	if len(l.Items) != 50 {
		t.Fatalf("filtered: %d", len(l.Items))
	}
	if r := f.do(c, "GET", "/admin/api/audit?admin=x", nil); r.StatusCode != 400 {
		t.Fatalf("bad admin: %d", r.StatusCode)
	}
	if f.count(`SELECT count(*) FROM admin_audit WHERE action = 'audit.view'`) != 3 {
		t.Fatal("audit.view rows")
	}
}

// Resolving 200 reports keeps all 200 UUIDs in target_id and summary without truncation.
func TestResolve200ReportsAuditPreservesAllIDs(t *testing.T) {
	f := newFixture(t)
	f.user("1", "Boss", "", "admin")
	s := f.user("200", "S", "streamer_one", "user")
	c := f.admin("1")

	ids := make([]string, 200)
	for i := range ids {
		ids[i] = newUUID()
		f.exec(`INSERT INTO reports (id, streamer_id, target_kind, target_text, category) VALUES ($1, $2, 'page', 'spam', 'other')`, ids[i], s)
	}
	r := f.do(c, "POST", "/admin/api/reports/resolve", dto.ReportResolve{IDs: ids, Action: "dismiss", Reason: "spam wave"})
	if r.StatusCode != 204 {
		t.Fatalf("resolve 200: %d %s", r.StatusCode, r.Body)
	}
	var targetID string
	var summaryBytes []byte
	if err := f.pool.QueryRow(context.Background(), `SELECT target_id, summary FROM admin_audit WHERE action = 'report.resolve' ORDER BY id DESC LIMIT 1`).
		Scan(&targetID, &summaryBytes); err != nil {
		t.Fatal(err)
	}
	gotTarget := strings.Split(targetID, ",")
	for _, id := range gotTarget {
		if len(id) != 36 {
			t.Fatalf("target_id contains truncated uuid %q", id)
		}
	}
	var sum struct {
		ReportIDs []string `json:"reportIds"`
	}
	if err := json.Unmarshal(summaryBytes, &sum); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sum.ReportIDs, ids) {
		t.Fatalf("summary reportIds len=%d, want 200 matching ids", len(sum.ReportIDs))
	}
	// Audit viewer finds the batch row when filtering by even the 200th report ID.
	r = f.do(c, "GET", "/admin/api/audit?targetKind=report&targetId="+ids[199], nil)
	if r.StatusCode != 200 {
		t.Fatalf("audit filter by 200th report id: %d %s", r.StatusCode, r.Body)
	}
	var list dto.AuditList
	r.decode(t, &list)
	if len(list.Items) != 1 || list.Items[0].Action != "report.resolve" {
		t.Fatalf("audit filter result: %+v", list.Items)
	}
}
