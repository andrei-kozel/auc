package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/platform/db/dbtest"
)

func TestCheckHandle(t *testing.T) {
	cases := map[string]HandleProblem{
		"cool_streamer":              HandleOK,
		"abc":                        HandleOK,
		"ab":                         HandleInvalid,
		"Upper":                      HandleInvalid, // callers normalise first
		"with-dash":                  HandleInvalid,
		"admin":                      HandleReserved,
		"live":                       HandleReserved,
		"login":                      HandleReserved,
		"a234567890123456789012345":  HandleOK,
		"a2345678901234567890123456": HandleInvalid,
	}
	for h, want := range cases {
		if got := CheckHandle(h); got != want {
			t.Errorf("CheckHandle(%q) = %q, want %q", h, got, want)
		}
	}
	if NormalizeHandle("  @Cool_Streamer ") != "cool_streamer" {
		t.Error("NormalizeHandle did not trim @ and lower-case")
	}
}

func TestSuggestHandle(t *testing.T) {
	for in, want := range map[string]string{
		"Cool_Streamer": "cool_streamer",
		"Стример":       "", // nothing Latin left
		"ab":            "", // too short
		"Admin":         "", // reserved
		"x.y-z!123":     "xyz123",
	} {
		if got := SuggestHandle(in); got != want {
			t.Errorf("SuggestHandle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeReturnTo(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "/",
		"/":                      "/",
		"/dashboard?tab=2":       "/dashboard?tab=2",
		"//evil.example":         "/",
		"/\\evil.example":        "/",
		"https://evil.example/x": "/",
		"dashboard":              "/",
		"/x\r\nSet-Cookie: a=b":  "/",
		"javascript:alert(1)":    "/",
	} {
		if got := SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSummarizeUA(t *testing.T) {
	ua := "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	if got := summarizeUA(ua); got != "Firefox on Linux" {
		t.Errorf("summarizeUA = %q", got)
	}
	if got := summarizeUA(""); got != "Browser on unknown OS" {
		t.Errorf("summarizeUA(empty) = %q", got)
	}
}

func TestUpsertLoginConcurrentFirstLogin(t *testing.T) {
	store := NewStore(dbtest.New(t))
	ctx := context.Background()
	id := Identity{Provider: ProviderTwitch, Subject: "777", DisplayName: "Racer"}

	var wg sync.WaitGroup
	ids := make([]string, 8)
	errs := make([]error, 8)
	for i := range ids {
		wg.Go(func() { ids[i], _, errs[i] = store.UpsertLogin(ctx, id) })
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("login %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("concurrent first logins produced different users: %v", ids)
		}
	}
	var users int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users != 1 {
		t.Fatalf("%d users after concurrent first logins, want 1 (orphans rolled back)", users)
	}

	id.DisplayName = "Renamed"
	again, created, err := store.UpsertLogin(ctx, id)
	if err != nil || created || again != ids[0] {
		t.Fatalf("second login: id=%s created=%v err=%v", again, created, err)
	}
	a, _ := store.Account(ctx, again)
	if a.DisplayName != "Renamed" {
		t.Errorf("display name not refreshed: %q", a.DisplayName)
	}
}

func TestSessionsSlidingExpiryAndCleanup(t *testing.T) {
	store := NewStore(dbtest.New(t))
	ctx := context.Background()
	userID, _, err := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "1", DisplayName: "u"})
	if err != nil {
		t.Fatal(err)
	}
	s := NewSessions(store, SessionOptions{TTL: time.Hour, TouchEvery: time.Minute, CacheTTL: time.Nanosecond})
	now := time.Now()
	s.now = func() time.Time { return now }

	rec := httptest.NewRecorder()
	if err := s.Create(ctx, rec, userID, "Firefox"); err != nil {
		t.Fatal(err)
	}
	cookie := rec.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Name != "auc_session" {
		t.Fatalf("cookie attributes: %+v", cookie)
	}
	var stored []byte
	_ = store.pool.QueryRow(ctx, `SELECT token_hash FROM sessions`).Scan(&stored)
	if string(stored) == cookie.Value {
		t.Fatal("the raw token is stored; only its hash may be")
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	if u, err := s.Lookup(req); err != nil || u.ID != userID {
		t.Fatalf("Lookup = %+v, %v", u, err)
	}

	// Ten minutes later a request extends the session and re-sets the cookie.
	now = now.Add(10 * time.Minute)
	rec = httptest.NewRecorder()
	s.Attach(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, req)
	if len(rec.Result().Cookies()) != 1 {
		t.Fatal("a due session was not extended")
	}

	// Expired sessions are rejected and cleaned up.
	if _, err := store.pool.Exec(ctx, `UPDATE sessions SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second) // past the cache TTL, so the lookup reaches the database
	if _, err := s.Lookup(req); err == nil {
		t.Fatal("expired session accepted")
	}
	n, err := store.DeleteExpiredSessions(ctx)
	if err != nil || n != 1 {
		t.Fatalf("DeleteExpiredSessions = %d, %v; want 1", n, err)
	}
}

func TestGrantAdmin(t *testing.T) {
	store := NewStore(dbtest.New(t))
	ctx := context.Background()
	userID, _, _ := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "9", DisplayName: "boss"})
	if err := store.ClaimHandle(ctx, userID, "boss_handle"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GrantAdmin(ctx, "@boss_handle"); err != nil || got != userID {
		t.Fatalf("GrantAdmin(@handle) = %s, %v", got, err)
	}
	a, _ := store.Account(ctx, userID)
	if a.Role != "admin" {
		t.Fatalf("role = %q", a.Role)
	}
	if _, err := store.GrantAdmin(ctx, "not-a-uuid"); err == nil {
		t.Error("GrantAdmin accepted garbage")
	}
	if _, err := store.GrantAdmin(ctx, "@nobody_here"); err != ErrNotFound {
		t.Errorf("GrantAdmin(@unknown) err = %v, want ErrNotFound", err)
	}
}
