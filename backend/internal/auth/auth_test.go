package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
		"/./\\evil.example":      "/",
		"/a/../\\evil.example":   "/",
		"/a\\b":                  "/",
		"/\t/evil.example":       "/",
		"/x\x00":                 "/",
		"/.//evil.example":       "/.//evil.example", // harmless: cleaned to /evil.example
		"/x/..//evil.example":    "/x/..//evil.example",
	} {
		if got := SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}

// The Location header http.Redirect finally writes must stay on this site, as a browser
// (WHATWG URL rules: "\\" is "/") would read it.
func TestSafeReturnToFinalLocation(t *testing.T) {
	for _, in := range []string{
		"/./\\evil.example", "/a/../\\evil.example", "/.//evil.example", "/x/..//evil.example",
		"/x/../../evil.example", "/%2F%2Fevil.example", "/#//evil.example", "/?//evil.example",
		"//evil.example", "/\\evil.example", "/\t/evil.example", "/./.././/evil.example",
	} {
		rec := httptest.NewRecorder()
		http.Redirect(rec, httptest.NewRequest("GET", "/api/v1/auth/twitch/callback", nil), SafeReturnTo(in), http.StatusSeeOther)
		loc := rec.Header().Get("Location")
		browser := strings.ReplaceAll(loc, "\\", "/")
		if !strings.HasPrefix(browser, "/") || strings.HasPrefix(browser, "//") || strings.ContainsAny(loc, "\t\r\n") {
			t.Errorf("returnTo %q → Location %q leaves the site", in, loc)
			continue
		}
		base, _ := url.Parse("https://auc.example/")
		if u, err := base.Parse(browser); err != nil || u.Host != "auc.example" {
			t.Errorf("returnTo %q → Location %q resolves to %v (%v)", in, loc, u, err)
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
	if err := store.pool.QueryRow(ctx, `SELECT token_hash FROM sessions`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, hashToken(cookie.Value)) {
		t.Fatal("the stored value is not the SHA-256 of the token; only the hash may be stored")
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
	other, _, _ := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "10", DisplayName: "deputy"})
	if got, err := store.GrantAdmin(ctx, " "+other+" "); err != nil || got != other {
		t.Fatalf("GrantAdmin(uuid) = %s, %v", got, err)
	}
	if got, err := store.GrantAdmin(ctx, "  @Boss_Handle\n"); err != nil || got != userID {
		t.Fatalf("GrantAdmin(padded @handle) = %s, %v", got, err)
	}
	if _, err := store.GrantAdmin(ctx, "not-a-uuid"); err == nil {
		t.Error("GrantAdmin accepted garbage")
	}
	if _, err := store.GrantAdmin(ctx, "@nobody_here"); err != ErrNotFound {
		t.Errorf("GrantAdmin(@unknown) err = %v, want ErrNotFound", err)
	}
}

func TestSecureSessionCookie(t *testing.T) {
	store := NewStore(dbtest.New(t))
	ctx := context.Background()
	userID, _, err := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "s", DisplayName: "s"})
	if err != nil {
		t.Fatal(err)
	}
	s := NewSessions(store, SessionOptions{Secure: true, TTL: time.Hour})
	rec := httptest.NewRecorder()
	if err := s.Create(ctx, rec, userID, ""); err != nil {
		t.Fatal(err)
	}
	c := rec.Result().Cookies()[0]
	if c.Name != "__Host-auc_session" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
		t.Fatalf("secure cookie = %+v", c)
	}
	if c.MaxAge < 3590 || c.MaxAge > 3600 {
		t.Errorf("MaxAge = %d, want about 3600", c.MaxAge)
	}
}

// A session deleted elsewhere (another instance, logout-all) is not extended back to life
// by the sliding touch, even while this instance still has it cached.
func TestTouchDoesNotResurrectDeletedSession(t *testing.T) {
	store := NewStore(dbtest.New(t))
	ctx := context.Background()
	userID, _, _ := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "t", DisplayName: "t"})
	s := NewSessions(store, SessionOptions{TTL: time.Hour, TouchEvery: time.Minute, CacheTTL: time.Hour})
	now := time.Now()
	s.now = func() time.Time { return now }
	rec := httptest.NewRecorder()
	if err := s.Create(ctx, rec, userID, ""); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	if _, err := s.Lookup(req); err != nil { // cached now
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM sessions`); err != nil {
		t.Fatal(err)
	}

	now = now.Add(10 * time.Minute) // due for a touch, still inside the cache TTL
	rec = httptest.NewRecorder()
	var attached bool
	s.Attach(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _, attached = UserFrom(r.Context()) })).ServeHTTP(rec, req)
	if attached || rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("deleted session: attached=%v status=%d cookies=%v", attached, rec.Code, rec.Result().Cookies())
	}
	if _, err := s.Lookup(req); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup after the failed touch = %v, want ErrNotFound (cache entry forgotten)", err)
	}
}

// A store failure is not a logout: a cached session keeps working, an unknown one gets 503.
func TestAttachOnStoreFailure(t *testing.T) {
	pool := dbtest.New(t)
	store := NewStore(pool)
	ctx := context.Background()
	userID, _, _ := store.UpsertLogin(ctx, Identity{Provider: ProviderTwitch, Subject: "f", DisplayName: "f"})
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewSessions(store, SessionOptions{TTL: time.Hour, CacheTTL: time.Second, Logger: quiet})
	now := time.Now()
	s.now = func() time.Time { return now }
	rec := httptest.NewRecorder()
	if err := s.Create(ctx, rec, userID, ""); err != nil {
		t.Fatal(err)
	}
	cookie := rec.Result().Cookies()[0]
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	if _, err := s.Lookup(req); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	now = now.Add(time.Minute) // the cache entry is stale, so the store is asked and fails

	var got User
	rec = httptest.NewRecorder()
	s.Attach(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = UserFrom(r.Context()) })).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || got.ID != userID {
		t.Fatalf("cached session during an outage: status %d, user %q; want 200 and %s", rec.Code, got.ID, userID)
	}

	fresh := NewSessions(store, SessionOptions{Logger: quiet}) // nothing cached
	rec = httptest.NewRecorder()
	called := false
	fresh.Attach(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
	if called || rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("uncached session during an outage: called=%v status=%d Retry-After=%q; want 503 with Retry-After",
			called, rec.Code, rec.Header().Get("Retry-After"))
	}
	if _, err := fresh.Lookup(req); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup during an outage = %v, want a non-ErrNotFound error", err)
	}
}

// A lookup that started before a revocation does not write its result into the cache.
func TestRevocationBlocksStaleCacheWrite(t *testing.T) {
	s := NewSessions(nil, SessionOptions{})
	s.mu.Lock()
	gen := s.revocations
	s.mu.Unlock()
	s.mu.Lock()
	s.revocations++ // what Revoke/DestroyAll do
	s.mu.Unlock()
	s.put("k", cacheEntry{user: User{ID: "u"}}, gen)
	if _, ok := s.cache["k"]; ok {
		t.Fatal("a lookup that raced a revocation was cached")
	}
	s.put("k", cacheEntry{user: User{ID: "u"}}, s.revocations)
	if _, ok := s.cache["k"]; !ok {
		t.Fatal("a current lookup was not cached")
	}
}

func TestUpsertLoginRejectsEmptySubjectInSchema(t *testing.T) {
	store := NewStore(dbtest.New(t))
	if _, _, err := store.UpsertLogin(context.Background(), Identity{Provider: ProviderTwitch, Subject: "", DisplayName: "x"}); err == nil {
		t.Fatal("a login with an empty subject was stored")
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes(strings.Repeat("я", 70), maxDisplayNameRunes); got != strings.Repeat("я", 64) {
		t.Errorf("truncateRunes kept %d runes", len([]rune(got)))
	}
	if got := truncateRunes("short", 64); got != "short" {
		t.Errorf("truncateRunes(short) = %q", got)
	}
}
