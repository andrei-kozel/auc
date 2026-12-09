package auth

import (
	"context"
	"net/http/httptest"
	"testing"
)

// m5-design §7.5: a blocked user gets no new session and loses the cached one.
func TestBlockedUserLogin(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	b := f.browser()
	if resp := f.login(b, "/x"); resp.Header.Get("Location") != "/x" {
		t.Fatalf("first login → %q", resp.Header.Get("Location"))
	}
	var userID string
	if err := f.store.pool.QueryRow(ctx, `SELECT user_id::text FROM user_logins`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if resp := f.do(b, "GET", "/api/v1/me", ""); resp.StatusCode != 200 {
		t.Fatalf("me: %d", resp.StatusCode)
	}
	if _, err := f.store.pool.Exec(ctx, `UPDATE users SET blocked_at = now() WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	// Cached for up to 30 s on other instances; ForgetUser drops it here, and the lookup
	// refuses the blocked user even though the session row still exists.
	f.sessions.ForgetUser(userID)
	if resp := f.do(b, "GET", "/api/v1/me", ""); resp.StatusCode != 401 {
		t.Fatalf("me while blocked: %d", resp.StatusCode)
	}
	if resp := f.login(f.browser(), "/x"); resp.Header.Get("Location") != "/login?error=blocked" {
		t.Fatalf("blocked login → %q", resp.Header.Get("Location"))
	}
	if blocked, err := f.store.Blocked(ctx, userID); err != nil || !blocked {
		t.Fatalf("Blocked: %v %v", blocked, err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	if _, err := f.sessions.Lookup(r); err != ErrNotFound {
		t.Fatalf("no cookie: %v", err)
	}
}
