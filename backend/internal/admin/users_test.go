package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
)

func TestAdminLogin(t *testing.T) {
	f := newFixture(t)
	f.user("1", "Boss", "", "admin")
	f.user("2", "Viewer", "", "user")
	blocked := f.user("3", "Gone", "", "admin")
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, blocked)

	// Not an admin, unknown account (never created), blocked admin: refused.
	for _, sub := range []string{"2", "99", "3"} {
		c := browser()
		if loc := f.login(c, sub, "/users"); loc != "/?error=not_admin" {
			t.Errorf("sub %s → %q", sub, loc)
		}
		if r := f.do(c, "GET", "/admin/api/me", nil); r.StatusCode != 401 {
			t.Errorf("sub %s: me %d", sub, r.StatusCode)
		}
	}
	var users int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&users)
	if users != 3 {
		t.Fatalf("the admin login must never create users: %d", users)
	}

	c := browser()
	if loc := f.login(c, "1", "/users/x"); loc != "/users/x" {
		t.Fatalf("admin → %q", loc)
	}
	r := f.do(c, "GET", "/admin/api/me", nil)
	var me dto.AdminMe
	r.decode(t, &me)
	if r.StatusCode != 200 || me.Name != "Boss" || me.SessionAgeS > 5 {
		t.Fatalf("me: %d %s", r.StatusCode, r.Body)
	}
	var kind string
	_ = f.pool.QueryRow(context.Background(), `SELECT kind FROM sessions WHERE user_id = $1`, me.UserID).Scan(&kind)
	if kind != "admin" {
		t.Fatalf("session kind %q", kind)
	}

	// The admin session is absolute: 8 hours, never extended.
	f.advance(7 * time.Hour)
	if r := f.do(c, "GET", "/admin/api/me", nil); r.StatusCode != 200 {
		t.Fatalf("7 h: %d", r.StatusCode)
	}
	f.advance(time.Hour + time.Second)
	if r := f.do(c, "GET", "/admin/api/me", nil); r.StatusCode != 401 {
		t.Fatalf("8 h: %d", r.StatusCode)
	}
	f.clock.Store(0)

	// Revoking the role ends access at once.
	c = f.admin("1")
	f.exec(`UPDATE users SET role = 'user' WHERE id = $1`, me.UserID)
	if r := f.do(c, "GET", "/admin/api/me", nil); r.StatusCode != 401 {
		t.Fatalf("after role revoke: %d", r.StatusCode)
	}
	f.exec(`UPDATE users SET role = 'admin' WHERE id = $1`, me.UserID)

	// Logout ends the session.
	c = f.admin("1")
	if r := f.do(c, "POST", "/admin/api/auth/logout", nil); r.StatusCode != 204 {
		t.Fatalf("logout: %d", r.StatusCode)
	}
	if r := f.do(c, "GET", "/admin/api/me", nil); r.StatusCode != 401 {
		t.Fatalf("after logout: %d", r.StatusCode)
	}

	// Wrong host: the normal 404.
	req, _ := http.NewRequest("GET", f.srv.URL+"/admin/api/me", nil)
	req.Host = strings.Replace(req.URL.Host, "127.0.0.1", "localhost", 1)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("app host: %d", resp.StatusCode)
	}
}

// App cookies never authenticate on the admin host, admin cookies never on the app host.
func TestSessionKindsDoNotCross(t *testing.T) {
	f := newFixture(t)
	admin := f.user("1", "Boss", "boss", "admin")

	rec := httptest.NewRecorder()
	if err := f.appSess.Create(context.Background(), rec, admin, "test"); err != nil {
		t.Fatal(err)
	}
	appToken := rec.Result().Cookies()[0].Value
	req, _ := http.NewRequest("GET", f.srv.URL+"/admin/api/me", nil)
	req.AddCookie(&http.Cookie{Name: f.sessions.CookieName(), Value: appToken})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("app token as admin cookie: %d", resp.StatusCode)
	}

	rec = httptest.NewRecorder()
	if err := f.sessions.Create(context.Background(), rec, admin, "test"); err != nil {
		t.Fatal(err)
	}
	adminToken := rec.Result().Cookies()[0].Value
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: f.appSess.CookieName(), Value: adminToken})
	if _, err := f.appSess.Lookup(r); err != auth.ErrNotFound {
		t.Fatalf("admin token as app cookie: %v", err)
	}
}

func TestUserLookupAndDetail(t *testing.T) {
	f := newFixture(t)
	adminID := f.user("1", "Boss", "", "admin")
	streamer := f.user("200", "Streamer_One", "streamer_one", "user")
	other := f.user("201", "Streamer Two", "streamer_two", "user")
	mod := f.user("300", "Helper", "", "user")
	f.exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status)
		VALUES (gen_random_uuid(), $1, $2, 'invite', 'helper', 1, 'active')`, streamer, mod)
	f.exec(`INSERT INTO reports (id, streamer_id, target_kind, category) VALUES (gen_random_uuid(), $1, 'page', 'other')`, streamer)
	c := f.admin("1")

	search := func(q string) []string {
		t.Helper()
		r := f.do(c, "GET", "/admin/api/users?q="+q, nil)
		if r.StatusCode != 200 {
			t.Fatalf("search %q: %d %s", q, r.StatusCode, r.Body)
		}
		var l dto.AdminUserList
		r.decode(t, &l)
		var ids []string
		for _, u := range l.Items {
			ids = append(ids, u.ID)
			if u.Plan.Plan != "free" || u.Plan.Source != "default" {
				t.Errorf("plan %+v", u.Plan)
			}
		}
		return ids
	}
	if got := search("%40Streamer_One"); !slices.Equal(got, []string{streamer}) {
		t.Errorf("exact handle: %v", got)
	}
	if got := search("str"); !slices.Equal(got, []string{streamer, other}) {
		t.Errorf("prefix: %v", got)
	}
	if got := search("st"); len(got) != 0 {
		t.Errorf("prefix < 3: %v", got)
	}
	if got := search("streamer%20two"); !slices.Equal(got, []string{other}) {
		t.Errorf("twitch name: %v", got)
	}
	if got := search("300"); !slices.Equal(got, []string{mod}) {
		t.Errorf("twitch id: %v", got)
	}
	if got := search(strings.ToUpper(mod)); !slices.Equal(got, []string{mod}) {
		t.Errorf("uuid: %v", got)
	}
	if got := search("stream_"); len(got) != 0 {
		t.Errorf("_ must not be a wildcard: %v", got)
	}
	if r := f.do(c, "GET", "/admin/api/users?q=", nil); r.StatusCode != 400 {
		t.Errorf("empty q: %d", r.StatusCode)
	}

	r := f.do(c, "GET", "/admin/api/users/"+streamer, nil)
	var u dto.AdminUser
	r.decode(t, &u)
	if r.StatusCode != 200 || u.Handle != "streamer_one" || u.TwitchID != "200" || len(u.Logins) != 1 ||
		len(u.Moderators) != 1 || u.Moderators[0].ID != mod || u.Reports.Open != 1 || u.Plan.Plan != "free" {
		t.Fatalf("detail: %d %s", r.StatusCode, r.Body)
	}
	r = f.do(c, "GET", "/admin/api/users/"+mod, nil)
	r.decode(t, &u)
	if len(u.ModeratorOf) != 1 || u.ModeratorOf[0].Handle != "streamer_one" {
		t.Fatalf("moderator of: %s", r.Body)
	}
	if r := f.do(c, "GET", "/admin/api/users/00000000-0000-0000-0000-000000000000", nil); r.StatusCode != 404 {
		t.Fatalf("unknown: %d", r.StatusCode)
	}

	rows := f.auditRows()
	views := 0
	for _, row := range rows {
		if strings.HasPrefix(row, "user.view user ") {
			views++
		}
		if !strings.HasPrefix(row, "user.") {
			t.Errorf("unexpected audit row %q", row)
		}
	}
	// 9 searches (the 400 is not one) and 2 views; the 404 view rolled back.
	if len(rows) != 9 || views != 2 || rows[0] != "user.search user "+streamer {
		t.Fatalf("audit rows %v", rows)
	}
	var admins int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM admin_audit WHERE admin_id = $1`, adminID).Scan(&admins)
	if admins != len(rows) {
		t.Fatalf("admin_id on %d of %d rows", admins, len(rows))
	}
}

func TestPlanOverrides(t *testing.T) {
	f := newFixture(t)
	f.user("1", "Boss", "", "admin")
	streamer := f.user("200", "S", "streamer_one", "user")
	c := f.admin("1")
	ctx := context.Background()

	if e, _ := f.plans.For(ctx, streamer); e.Dashboard {
		t.Fatal("free by default")
	}
	until := f.now().Add(14 * 24 * time.Hour).UTC().Truncate(time.Second)
	r := f.do(c, "POST", "/admin/api/users/"+streamer+"/plan", dto.PlanOverrideCreate{Kind: "trial", Plan: "pro", ExpiresAt: &until, Reason: "QA M5-05"})
	var o dto.PlanOverride
	r.decode(t, &o)
	if r.StatusCode != 201 || o.Kind != "trial" || o.UserID != streamer || o.CreatedBy == "" || !o.ExpiresAt.Equal(until) {
		t.Fatalf("trial: %d %s", r.StatusCode, r.Body)
	}
	if e, _ := f.plans.For(ctx, streamer); !e.Dashboard || e.Source != "trial" {
		t.Fatalf("after trial: %+v", e)
	}
	var summary string
	_ = f.pool.QueryRow(ctx, `SELECT summary::text FROM admin_audit WHERE action = 'plan.trial'`).Scan(&summary)
	var s struct{ Before, After struct{ Plan, Source string } }
	_ = json.Unmarshal([]byte(summary), &s)
	if s.Before.Plan != "free" || s.After.Plan != "pro" || s.After.Source != "trial" {
		t.Fatalf("summary %s", summary)
	}

	for name, body := range map[string]dto.PlanOverrideCreate{
		"no reason":       {Kind: "grant", Plan: "pro"},
		"trial no end":    {Kind: "trial", Plan: "pro", Reason: "x"},
		"bad plan":        {Kind: "grant", Plan: "gold", Reason: "x"},
		"end in the past": {Kind: "grant", Plan: "pro", ExpiresAt: &time.Time{}, Reason: "x"},
	} {
		if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/plan", body); r.StatusCode != 400 || r.code() != dto.CodeInvalid {
			t.Errorf("%s: %d %s", name, r.StatusCode, r.Body)
		}
	}
	if r := f.do(c, "POST", "/admin/api/users/00000000-0000-0000-0000-000000000000/plan", dto.PlanOverrideCreate{Kind: "grant", Plan: "pro", Reason: "x"}); r.StatusCode != 404 {
		t.Errorf("unknown user: %d", r.StatusCode)
	}

	if r := f.do(c, "POST", "/admin/api/plan-overrides/"+o.ID+"/revoke", dto.AdminReason{}); r.StatusCode != 400 {
		t.Fatalf("revoke without reason: %d", r.StatusCode)
	}
	if r := f.do(c, "POST", "/admin/api/plan-overrides/"+o.ID+"/revoke", dto.AdminReason{Reason: "QA done"}); r.StatusCode != 204 {
		t.Fatalf("revoke: %d %s", r.StatusCode, r.Body)
	}
	if e, _ := f.plans.For(ctx, streamer); e.Dashboard {
		t.Fatal("revoked trial still active")
	}
	if r := f.do(c, "POST", "/admin/api/plan-overrides/"+o.ID+"/revoke", dto.AdminReason{Reason: "again"}); r.StatusCode != 409 {
		t.Fatalf("second revoke: %d", r.StatusCode)
	}
	if got := f.auditRows(); !slices.Equal(got, []string{"plan.trial user " + streamer, "plan.revoke plan_override " + o.ID}) {
		t.Fatalf("audit %v", got)
	}

	// A failing audit write rolls the change back (V6).
	f.exec(`CREATE FUNCTION audit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$`)
	f.exec(`CREATE TRIGGER audit_fail BEFORE INSERT ON admin_audit FOR EACH ROW EXECUTE FUNCTION audit_fail()`)
	if r := f.do(c, "POST", "/admin/api/users/"+streamer+"/plan", dto.PlanOverrideCreate{Kind: "grant", Plan: "pro", Reason: "x"}); r.StatusCode != 500 {
		t.Fatalf("audit failure: %d", r.StatusCode)
	}
	if r := f.do(c, "GET", "/admin/api/users/"+streamer, nil); r.StatusCode != 500 {
		t.Fatalf("a personal-data read without its audit row must fail: %d", r.StatusCode)
	}
	var n int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM plan_overrides`).Scan(&n)
	if n != 1 {
		t.Fatalf("overrides %d", n)
	}
}

// Effective plan and grant/revoke audit summaries must not be affected by the 100-row
// displayed override history cap.
func TestPlanEffectiveBeyondHistoryLimit(t *testing.T) {
	f := newFixture(t)
	adminID := f.user("1", "Boss", "", "admin")
	streamer := f.user("200", "S", "streamer_one", "user")
	c := f.admin("1")
	ctx := context.Background()

	// Seed an active open Pro grant followed by 105 newer revoked overrides.
	f.exec(`INSERT INTO plan_overrides (id, user_id, kind, plan, starts_at, reason, created_by, created_at)
		VALUES (gen_random_uuid(), $1, 'grant', 'pro', now() - interval '2 hours', 'keep pro', $2, now() - interval '2 hours')`,
		streamer, adminID)
	f.exec(`INSERT INTO plan_overrides (id, user_id, kind, plan, starts_at, reason, created_by, created_at, revoked_at, revoked_by)
		SELECT gen_random_uuid(), $1, 'grant', 'free', now() - interval '1 hour' + make_interval(secs => i),
		       'revoked ' || i, $2, now() - interval '1 hour' + make_interval(secs => i), now(), $2
		  FROM generate_series(1, 105) i`, streamer, adminID)

	var detail dto.AdminUser
	f.do(c, "GET", "/admin/api/users/"+streamer, nil).decode(t, &detail)
	if len(detail.Overrides) != 100 {
		t.Fatalf("displayed overrides = %d, want 100", len(detail.Overrides))
	}
	if detail.Plan.Plan != "pro" || detail.Plan.Source != "grant" {
		t.Fatalf("effective plan = %+v, want pro/grant", detail.Plan)
	}

	// Granting a free override records before=pro, after=free in the audit summary.
	var created dto.PlanOverride
	r := f.do(c, "POST", "/admin/api/users/"+streamer+"/plan", dto.PlanOverrideCreate{Kind: "grant", Plan: "free", Reason: "downgrade"})
	if r.StatusCode != 201 {
		t.Fatalf("grant: %d %s", r.StatusCode, r.Body)
	}
	r.decode(t, &created)
	var grantSummary string
	_ = f.pool.QueryRow(ctx, `SELECT summary::text FROM admin_audit WHERE action = 'plan.grant' ORDER BY id DESC LIMIT 1`).Scan(&grantSummary)
	var gs struct{ Before, After struct{ Plan string } }
	_ = json.Unmarshal([]byte(grantSummary), &gs)
	if gs.Before.Plan != "pro" || gs.After.Plan != "free" {
		t.Fatalf("grant summary = %s, want before=pro after=free", grantSummary)
	}

	// Revoking that free override restores Pro and records before=free, after=pro.
	if r := f.do(c, "POST", "/admin/api/plan-overrides/"+created.ID+"/revoke", dto.AdminReason{Reason: "restore"}); r.StatusCode != 204 {
		t.Fatalf("revoke: %d %s", r.StatusCode, r.Body)
	}
	var revokeSummary string
	_ = f.pool.QueryRow(ctx, `SELECT summary::text FROM admin_audit WHERE action = 'plan.revoke' ORDER BY id DESC LIMIT 1`).Scan(&revokeSummary)
	var rs struct{ Before, After struct{ Plan string } }
	_ = json.Unmarshal([]byte(revokeSummary), &rs)
	if rs.Before.Plan != "free" || rs.After.Plan != "pro" {
		t.Fatalf("revoke summary = %s, want before=free after=pro", revokeSummary)
	}
}

func TestRequireFreshAdmin(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		age  time.Duration
		code int
	}{{time.Minute, 0}, {10 * time.Minute, 0}, {10*time.Minute + time.Second, 401}} {
		r := httptest.NewRequest("POST", "/", nil)
		r = r.WithContext(auth.WithAdminSession(r.Context(), auth.AdminSession{User: auth.User{ID: "a", Role: "admin"}, CreatedAt: now.Add(-tt.age)}))
		w := httptest.NewRecorder()
		ok := auth.RequireFreshAdmin(w, r, now)
		if ok != (tt.code == 0) || (tt.code != 0 && (w.Code != tt.code || !strings.Contains(w.Body.String(), dto.CodeReauthRequired))) {
			t.Errorf("age %v: ok=%v %d %s", tt.age, ok, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	if auth.RequireFreshAdmin(w, httptest.NewRequest("POST", "/", nil), now) || w.Code != 401 {
		t.Error("no session")
	}
}
