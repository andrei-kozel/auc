package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
)

const testID = "0193a000-0000-7000-8000-000000000001"

// moderatorRoutes are the M4 routes (m4-design §7.1) and whether they are top-level
// navigations (no auth.RequireUser; the handler redirects to /login).
var moderatorRoutes = []struct {
	method, path string
	navigation   bool
}{
	{"GET", "/api/v1/moderators", false},
	{"PUT", "/api/v1/moderators/" + testID, false},
	{"DELETE", "/api/v1/moderators/" + testID, false},
	{"POST", "/api/v1/moderators/invites", false},
	{"DELETE", "/api/v1/moderators/invites/" + testID, false},
	{"GET", "/api/v1/moderators/twitch/import?returnTo=/settings", true},
	{"GET", "/api/v1/moderators/twitch/callback?code=x&state=y", true},
	{"POST", "/api/v1/invites/preview", false},
	{"POST", "/api/v1/invites/accept", false},
	{"GET", "/api/v1/moderating", false},
	{"DELETE", "/api/v1/moderating/" + testID, false},
	{"GET", "/api/v1/auctions/" + testID + "/events?before=10", false},
	{"GET", "/api/v1/auctions/" + testID + "/rollback-preview?toSeq=3", false},
	{"GET", "/api/v1/auctions/" + testID + "/state?atSeq=3", false},
}

// Without a session the routes answer as they will once implemented: 401, or a redirect to
// /login for the import navigations. The invite routes send no Referer.
func TestModeratorRoutesNeedAUser(t *testing.T) {
	f := newRouterFixture(t, nil)
	for _, c := range moderatorRoutes {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.RemoteAddr = "203.0.113.9:4444"
		r.Header.Set("Origin", "https://auc.example")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, r)
		want := http.StatusUnauthorized
		if c.navigation {
			want = http.StatusFound
		}
		if rec.Code != want {
			t.Errorf("%s %s without a user: %d, want %d", c.method, c.path, rec.Code, want)
		}
		if c.navigation && rec.Header().Get("Location") != "/login" {
			t.Errorf("%s %s redirects to %q", c.method, c.path, rec.Header().Get("Location"))
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control %q", c.method, c.path, rec.Header().Get("Cache-Control"))
		}
	}
	for _, path := range []string{"/api/v1/invites/preview", "/api/v1/invites/accept"} {
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Origin", "https://auc.example")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, r)
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy %q", path, got)
		}
	}
	// Cross-origin writes are refused before anything else (CSRF).
	r := httptest.NewRequest("POST", "/api/v1/invites/accept", nil)
	r.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin accept: %d, want 403", rec.Code)
	}
}

// With a user, the stubs answer 501 not_implemented; given handlers, the routes reach them.
func TestModeratorRoutesAnswerNotImplemented(t *testing.T) {
	serve := func(d Deps, method, path string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mountModerators(mux, d)
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(auth.WithUser(context.Background(), auth.User{ID: testID}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	for _, c := range moderatorRoutes {
		rec := serve(Deps{}, c.method, c.path)
		var body dto.ErrorBody
		if rec.Code != http.StatusNotImplemented || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Code != dto.CodeNotImplemented {
			t.Errorf("%s %s: %d %s, want 501 not_implemented", c.method, c.path, rec.Code, rec.Body)
		}
	}
	d := Deps{Moderators: fakeModerators{}, AuctionLog: fakeAuctionLog{}}
	for _, c := range []struct{ method, path, handler string }{
		{"GET", "/api/v1/moderators", "List"},
		{"PUT", "/api/v1/moderators/" + testID, "Update"},
		{"DELETE", "/api/v1/moderators/" + testID, "Remove"},
		{"POST", "/api/v1/moderators/invites", "CreateInvite"},
		{"DELETE", "/api/v1/moderators/invites/" + testID, "RevokeInvite"},
		{"GET", "/api/v1/moderators/twitch/import", "ImportStart"},
		{"GET", "/api/v1/moderators/twitch/callback", "ImportCallback"},
		{"POST", "/api/v1/invites/preview", "PreviewInvite"},
		{"POST", "/api/v1/invites/accept", "AcceptInvite"},
		{"GET", "/api/v1/moderating", "Moderating"},
		{"DELETE", "/api/v1/moderating/" + testID, "Leave"},
		{"GET", "/api/v1/auctions/" + testID + "/events", "Events"},
		{"GET", "/api/v1/auctions/" + testID + "/rollback-preview", "RollbackPreview"},
		{"GET", "/api/v1/auctions/" + testID + "/state", "StateAt"},
	} {
		if rec := serve(d, c.method, c.path); rec.Code != 299 || rec.Header().Get("X-Handler") != c.handler {
			t.Errorf("%s %s: %d %q, want %s", c.method, c.path, rec.Code, rec.Header().Get("X-Handler"), c.handler)
		}
	}
}

type fakeModerators struct{}

func (fakeModerators) List(w http.ResponseWriter, r *http.Request)   { reply("List")(w, r) }
func (fakeModerators) Update(w http.ResponseWriter, r *http.Request) { reply("Update")(w, r) }
func (fakeModerators) Remove(w http.ResponseWriter, r *http.Request) { reply("Remove")(w, r) }
func (fakeModerators) CreateInvite(w http.ResponseWriter, r *http.Request) {
	reply("CreateInvite")(w, r)
}
func (fakeModerators) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	reply("RevokeInvite")(w, r)
}
func (fakeModerators) ImportStart(w http.ResponseWriter, r *http.Request) { reply("ImportStart")(w, r) }
func (fakeModerators) ImportCallback(w http.ResponseWriter, r *http.Request) {
	reply("ImportCallback")(w, r)
}
func (fakeModerators) PreviewInvite(w http.ResponseWriter, r *http.Request) {
	reply("PreviewInvite")(w, r)
}
func (fakeModerators) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	reply("AcceptInvite")(w, r)
}
func (fakeModerators) Moderating(w http.ResponseWriter, r *http.Request) { reply("Moderating")(w, r) }
func (fakeModerators) Leave(w http.ResponseWriter, r *http.Request)      { reply("Leave")(w, r) }

type fakeAuctionLog struct{}

func (fakeAuctionLog) Events(w http.ResponseWriter, r *http.Request) { reply("Events")(w, r) }
func (fakeAuctionLog) RollbackPreview(w http.ResponseWriter, r *http.Request) {
	reply("RollbackPreview")(w, r)
}
func (fakeAuctionLog) StateAt(w http.ResponseWriter, r *http.Request) { reply("StateAt")(w, r) }

// M4 PR 1 added the domain codes rolled_back and too_many_dependents; both are 409 with the
// seq the client acts on next (m4-design §7.1).
func TestUndoRefusalCodes(t *testing.T) {
	for _, code := range []auction.Code{auction.CodeRolledBack, auction.CodeTooManyDependents} {
		status, body := engine.ErrorResponse(&auction.Error{Code: code, Msg: "m", Seq: 7})
		if status != http.StatusConflict || body.Code != string(code) || body.Seq == nil || *body.Seq != 7 || body.Message != "m" {
			t.Errorf("%s: %d %+v", code, status, body)
		}
	}
}
