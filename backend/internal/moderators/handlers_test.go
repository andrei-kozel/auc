package moderators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi"
	"auc/backend/internal/httpapi/dto"
)

var _ httpapi.ModeratorHandlers = (*Handler)(nil)

const testBase = "https://auc.example"

type hfix struct {
	*fixture
	h   *Handler
	mux *http.ServeMux
}

func newHFixture(t *testing.T) *hfix {
	t.Helper()
	f := newFixture(t)
	base, _ := url.Parse(testBase)
	h := NewHandler(HandlerOptions{Store: f.store, PublicBaseURL: base, MaxModerators: 3})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/moderators", h.List)
	mux.HandleFunc("PUT /api/v1/moderators/{id}", h.Update)
	mux.HandleFunc("DELETE /api/v1/moderators/{id}", h.Remove)
	mux.HandleFunc("POST /api/v1/moderators/invites", h.CreateInvite)
	mux.HandleFunc("DELETE /api/v1/moderators/invites/{id}", h.RevokeInvite)
	mux.HandleFunc("GET /api/v1/moderators/twitch/import", h.ImportStart)
	mux.HandleFunc("GET /api/v1/moderating", h.Moderating)
	mux.HandleFunc("DELETE /api/v1/moderating/{streamerId}", h.Leave)
	return &hfix{fixture: f, h: h, mux: mux}
}

// do sends a request as userID ("" = no user).
func (f *hfix) do(userID, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if userID != "" {
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: userID}))
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d (%s), want %d", rec.Code, rec.Body.String(), status)
	}
	if code != "" {
		if got := decode[dto.ErrorBody](t, rec).Code; got != code {
			t.Fatalf("code = %q, want %q", got, code)
		}
	}
}

const moderatorBody = `{"preset":"moderator","permissions":[]}`

func TestListEmpty(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	rec := f.do(s, "GET", "/api/v1/moderators", "")
	wantStatus(t, rec, 200, "")
	if body := rec.Body.String(); !strings.Contains(body, `"items":[]`) || !strings.Contains(body, `"invites":[]`) {
		t.Fatalf("body = %s, want empty arrays", body)
	}
	if got := decode[dto.ModeratorList](t, rec).Limit; got != 3 {
		t.Fatalf("limit = %d, want 3", got)
	}
}

func TestCreateInviteReturnsURLOnce(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	rec := f.do(s, "POST", "/api/v1/moderators/invites", moderatorBody)
	wantStatus(t, rec, 201, "")
	got := decode[dto.InviteCreated](t, rec)
	prefix := testBase + "/invite#t="
	if !strings.HasPrefix(got.URL, prefix) || len(got.URL)-len(prefix) != 43 {
		t.Fatalf("url = %q", got.URL)
	}
	if got.Invite.State != dto.InviteOpen {
		t.Fatalf("state = %q", got.Invite.State)
	}
	if want := auction.Presets[auction.PresetModerator].Names(); !slices.Equal(got.Invite.Permissions, want) {
		t.Fatalf("permissions = %v, want %v", got.Invite.Permissions, want)
	}
	list := f.do(s, "GET", "/api/v1/moderators", "")
	wantStatus(t, list, 200, "")
	l := decode[dto.ModeratorList](t, list)
	if len(l.Invites) != 1 || l.Invites[0].ID != got.Invite.ID {
		t.Fatalf("invites = %+v", l.Invites)
	}
	if strings.Contains(list.Body.String(), "#t=") || strings.Contains(list.Body.String(), strings.TrimPrefix(got.URL, prefix)) {
		t.Fatal("the list leaks the token")
	}
}

func TestCreateInviteCustomPermissions(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	rec := f.do(s, "POST", "/api/v1/moderators/invites", `{"preset":"custom","permissions":["timer","editLots"]}`)
	wantStatus(t, rec, 201, "")
	got := decode[dto.InviteCreated](t, rec).Invite
	want := (auction.PermTimer | auction.PermEditLots).Names()
	if got.Preset != "custom" || !slices.Equal(got.Permissions, want) {
		t.Fatalf("invite = %+v, want permissions %v", got, want)
	}
}

func TestCreateInviteRejectsBadInput(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	for name, body := range map[string]string{
		"unknown preset":     `{"preset":"admin","permissions":[]}`,
		"unknown permission": `{"preset":"custom","permissions":["fly"]}`,
		"not json":           `nope`,
	} {
		rec := f.do(s, "POST", "/api/v1/moderators/invites", body)
		if rec.Code != 400 {
			t.Fatalf("%s: status = %d (%s), want 400", name, rec.Code, rec.Body.String())
		}
	}
	if n := f.count(`SELECT count(*) FROM moderator_invites`); n != 0 {
		t.Fatalf("%d invites created by bad requests", n)
	}
}

func TestCreateInviteLimits(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	for i := 0; i < MaxOpenInvites; i++ {
		wantStatus(t, f.do(s, "POST", "/api/v1/moderators/invites", moderatorBody), 201, "")
	}
	rec := f.do(s, "POST", "/api/v1/moderators/invites", moderatorBody)
	wantStatus(t, rec, 409, dto.CodeLimit)
	if got := decode[dto.ErrorBody](t, rec).Limit; got != dto.LimitInvites {
		t.Fatalf("limit = %q", got)
	}

	// 20 created and revoked within a day: none open, but too many for today.
	g := newHFixture(t)
	s2 := g.user("S2", "2", "streamer_t")
	for i := 0; i < MaxInvitesPerDay; i++ {
		rec := g.do(s2, "POST", "/api/v1/moderators/invites", moderatorBody)
		wantStatus(t, rec, 201, "")
		id := decode[dto.InviteCreated](t, rec).Invite.ID
		wantStatus(t, g.do(s2, "DELETE", "/api/v1/moderators/invites/"+id, ""), 204, "")
	}
	rec = g.do(s2, "POST", "/api/v1/moderators/invites", moderatorBody)
	wantStatus(t, rec, 429, dto.CodeRateLimited)
	if rec.Header().Get("Retry-After") != "3600" {
		t.Fatalf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	g.advance(25 * time.Hour)
	wantStatus(t, g.do(s2, "POST", "/api/v1/moderators/invites", moderatorBody), 201, "")
}

func TestCreateWithoutHandle(t *testing.T) {
	f := newHFixture(t)
	u := f.user("U", "1", "")
	wantStatus(t, f.do(u, "POST", "/api/v1/moderators/invites", moderatorBody), 403, dto.CodeHandleRequired)
	wantStatus(t, f.do(u, "GET", "/api/v1/moderators", ""), 403, dto.CodeHandleRequired)
	wantStatus(t, f.do(u, "DELETE", "/api/v1/moderators/invites/"+u, ""), 403, dto.CodeHandleRequired)
}

func TestRevokeInviteRoute(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	other := f.user("O", "2", "streamer_o")
	m := f.user("M", "3", "")
	inv, _ := f.invite(s, auction.PresetHelper)
	path := "/api/v1/moderators/invites/" + inv.ID

	wantStatus(t, f.do(other, "DELETE", path, ""), 404, dto.CodeNotFound)
	wantStatus(t, f.do(s, "DELETE", path, ""), 204, "")
	l := decode[dto.ModeratorList](t, f.do(s, "GET", "/api/v1/moderators", ""))
	if len(l.Invites) != 1 || l.Invites[0].State != dto.InviteRevoked {
		t.Fatalf("invites = %+v", l.Invites)
	}
	wantStatus(t, f.do(s, "DELETE", path, ""), 204, "")

	used, token := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(context.Background(), token, m, 0); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/invites/"+used.ID, ""), 409, dto.CodeInviteUsed)
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/invites/not-a-uuid", ""), 404, dto.CodeNotFound)
}

func TestLaterRoutesStill501(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	for _, c := range []struct{ method, path string }{
		{"PUT", "/api/v1/moderators/x"}, {"DELETE", "/api/v1/moderators/x"},
		{"GET", "/api/v1/moderating"}, {"DELETE", "/api/v1/moderating/x"},
	} {
		wantStatus(t, f.do(s, c.method, c.path, "{}"), 501, dto.CodeNotImplemented)
	}
	rec := f.do("", "GET", "/api/v1/moderators/twitch/import", "")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("import without user = %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
