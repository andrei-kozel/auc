package moderators

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/realtime"
)

// *Handler implementing httpapi.ModeratorHandlers is checked where internal/app wires it: this
// package cannot import httpapi in tests, since httpapi imports the engine, which imports
// this package for Grant.

const testBase = "https://auc.example"

type hfix struct {
	*fixture
	h       *Handler
	mux     *http.ServeMux
	handler http.Handler // mux behind RealIP, so requests can carry a client address
	notes   *recorder
}

// recorder records the Notifier and PublishUser calls: moderators messages (to the streamer,
// about their own list) in lists, every other message in published.
type recorder struct {
	mu        sync.Mutex
	grants    []string
	published []published
	lists     []string // the streamer of each moderators message
}

type published struct {
	userID string
	msg    realtime.ServerMessage
}

func (r *recorder) GrantsChanged(streamerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.grants = append(r.grants, streamerID)
}

func (r *recorder) publish(userID string, msg realtime.ServerMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if msg.Type == realtime.MsgModerators {
		if msg.StreamerID != userID || !reflect.DeepEqual(msg, realtime.ServerMessage{Type: msg.Type, StreamerID: userID}) {
			panic(fmt.Sprintf("moderators message %+v sent to %s", msg, userID))
		}
		r.lists = append(r.lists, userID)
		return
	}
	r.published = append(r.published, published{userID, msg})
}

// wantLists checks the streamers sent a moderators message so far, in order.
func wantLists(t *testing.T, r *recorder, want ...string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Equal(r.lists, want) {
		t.Fatalf("moderators messages to %v, want %v", r.lists, want)
	}
}

func newHFixture(t *testing.T) *hfix {
	t.Helper()
	f := newFixture(t)
	base, _ := url.Parse(testBase)
	notes := &recorder{}
	h := NewHandler(HandlerOptions{
		Store: f.store, PublicBaseURL: base, MaxModerators: 3, Notifier: notes, PublishUser: notes.publish, Now: f.now,
		Display: func(context.Context, string) (dto.DisplayView, error) { return dto.DisplayView{}, nil },
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/moderators", h.List)
	mux.HandleFunc("PUT /api/v1/moderators/{id}", h.Update)
	mux.HandleFunc("DELETE /api/v1/moderators/{id}", h.Remove)
	mux.HandleFunc("POST /api/v1/moderators/invites", h.CreateInvite)
	mux.HandleFunc("DELETE /api/v1/moderators/invites/{id}", h.RevokeInvite)
	mux.HandleFunc("POST /api/v1/invites/preview", h.PreviewInvite)
	mux.HandleFunc("POST /api/v1/invites/accept", h.AcceptInvite)
	mux.HandleFunc("GET /api/v1/moderators/twitch/import", h.ImportStart)
	mux.HandleFunc("GET /api/v1/moderating", h.Moderating)
	mux.HandleFunc("DELETE /api/v1/moderating/{streamerId}", h.Leave)
	return &hfix{fixture: f, h: h, mux: mux, handler: httpx.RealIP(nil, nil, "")(mux), notes: notes}
}

// do sends a request as userID ("" = no user).
func (f *hfix) do(userID, method, path, body string) *httptest.ResponseRecorder {
	return f.doFrom("192.0.2.1:1234", userID, method, path, body)
}

// doFrom is do from the given peer address.
func (f *hfix) doFrom(remote, userID, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	if userID != "" {
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: userID}))
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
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
	wantLists(t, f.notes, s) // the streamer's other tabs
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
	wantLists(t, f.notes)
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
	wantLists(t, f.notes)
	wantStatus(t, f.do(s, "DELETE", path, ""), 204, "")
	wantLists(t, f.notes, s)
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
	wantLists(t, f.notes, s, s) // the repeated revoke answers 204 too; the refusals send nothing
}

// Without Twitch credentials the import start sends the streamer back with
// twitch_unavailable; without a user it still goes to /login.
func TestImportWithoutTwitch(t *testing.T) {
	f := newHFixture(t)
	rec := f.do("", "GET", "/api/v1/moderators/twitch/import", "")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("import without user = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	s := f.user("S", "1", "streamer_s")
	rec = f.do(s, "GET", "/api/v1/moderators/twitch/import", "")
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/settings?import_error=twitch_unavailable#moderators" {
		t.Fatalf("import without Twitch = %d %q", rec.Code, loc)
	}
}

func tokenBody(token string) string { return `{"token":"` + token + `"}` }

func TestPreviewAndAccept(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	inv, token := f.invite(s, auction.PresetHelper)

	rec := f.do(b, "POST", "/api/v1/invites/preview", tokenBody(token))
	wantStatus(t, rec, 200, "")
	p := decode[dto.InvitePreview](t, rec)
	if p.StreamerHandle != "streamer_s" || p.Preset != "helper" || p.ExpiresAt.IsZero() ||
		!slices.Equal(p.Permissions, auction.Presets[auction.PresetHelper].Names()) {
		t.Fatalf("preview = %+v", p)
	}
	if len(f.notes.grants) != 0 {
		t.Fatal("preview notified")
	}
	wantLists(t, f.notes)

	rec = f.do(b, "POST", "/api/v1/invites/accept", tokenBody(token))
	wantStatus(t, rec, 200, "")
	m := decode[dto.Moderating](t, rec)
	if m.StreamerID != s || m.StreamerHandle != "streamer_s" || m.Preset != "helper" || m.LiveAuction != nil {
		t.Fatalf("moderating = %+v", m)
	}
	if !strings.Contains(rec.Body.String(), `"liveAuction":null`) {
		t.Fatalf("body = %s, want liveAuction null", rec.Body.String())
	}
	if len(f.notes.grants) != 1 || f.notes.grants[0] != s {
		t.Fatalf("GrantsChanged = %v, want [%s]", f.notes.grants, s)
	}
	if len(f.notes.published) != 1 {
		t.Fatalf("published = %+v", f.notes.published)
	}
	got := f.notes.published[0]
	want := realtime.ServerMessage{
		Type: realtime.MsgAccess, StreamerID: s, Role: realtime.AccessRoleModerator,
		Permissions: auction.Presets[auction.PresetHelper].Names(), Preset: "helper",
	}
	if got.userID != b || !reflect.DeepEqual(got.msg, want) {
		t.Fatalf("published = %+v, want to %s %+v", got, b, want)
	}
	// The streamer's open Settings learns of the new moderator (QA: it showed none until reload).
	wantLists(t, f.notes, s)

	l := decode[dto.ModeratorList](t, f.do(s, "GET", "/api/v1/moderators", ""))
	if len(l.Items) != 1 || l.Items[0].UserID != b || l.Items[0].Status != "active" {
		t.Fatalf("items = %+v", l.Items)
	}
	if len(l.Invites) != 1 || l.Invites[0].ID != inv.ID || l.Invites[0].State != dto.InviteUsed {
		t.Fatalf("invites = %+v", l.Invites)
	}
}

func TestAcceptFillsLiveAndSurvivesLookupFailure(t *testing.T) {
	f := newHFixture(t)
	f.h.o.Live = func(context.Context, string) (*dto.AuctionSummary, error) { return &dto.AuctionSummary{ID: "A1"}, nil }
	f.h.o.Display = func(context.Context, string) (dto.DisplayView, error) { return dto.DisplayView{}, errors.New("boom") }
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	_, token := f.invite(s, auction.PresetHelper)
	rec := f.do(b, "POST", "/api/v1/invites/accept", tokenBody(token))
	wantStatus(t, rec, 200, "")
	if m := decode[dto.Moderating](t, rec); m.LiveAuction == nil || m.LiveAuction.ID != "A1" {
		t.Fatalf("moderating = %+v", m)
	}

	// A failing Live lookup after the commit is not an error either: the grant is in force.
	f.h.o.Live = func(context.Context, string) (*dto.AuctionSummary, error) { return nil, errors.New("boom") }
	c := f.user("C", "3", "")
	_, token = f.invite(s, auction.PresetHelper)
	rec = f.do(c, "POST", "/api/v1/invites/accept", tokenBody(token))
	wantStatus(t, rec, 200, "")
	if m := decode[dto.Moderating](t, rec); m.LiveAuction != nil {
		t.Fatalf("moderating = %+v", m)
	}
	if len(f.notes.published) != 2 {
		t.Fatalf("published = %+v", f.notes.published)
	}
}

func TestPreviewMalformedTokenLooksInvalid(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	_, expiredToken := f.invite(s, auction.PresetHelper)
	f.advance(40 * 24 * time.Hour)
	// Made after the clock moved, so only their own state can make them invalid.
	revoked, revokedToken := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/invites/"+revoked.ID, ""), 204, "")
	_, usedToken := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(f.user("C", "3", ""), "POST", "/api/v1/invites/accept", tokenBody(usedToken)), 200, "")

	var first []byte
	for name, tok := range map[string]string{
		"empty": "", "short": "abcdefghij", "bang": strings.Repeat("!", 43),
		"unknown": strings.Repeat("A", 43), "revoked": revokedToken, "used": usedToken,
		"expired": expiredToken,
	} {
		rec := f.do(b, "POST", "/api/v1/invites/preview", tokenBody(tok))
		wantStatus(t, rec, 404, dto.CodeInviteInvalid)
		if first == nil {
			first = rec.Body.Bytes()
		} else if !bytes.Equal(first, rec.Body.Bytes()) {
			t.Fatalf("%s: body %s differs from %s", name, rec.Body.String(), first)
		}
	}
	wantStatus(t, f.do(b, "POST", "/api/v1/invites/preview", `nope`), 400, "")
}

func TestAcceptErrors(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	c := f.user("C", "3", "")

	_, own := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(s, "POST", "/api/v1/invites/accept", tokenBody(own)), 409, dto.CodeOwnInvite)
	wantStatus(t, f.do(s, "POST", "/api/v1/invites/preview", tokenBody(own)), 200, "")

	_, t1 := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(b, "POST", "/api/v1/invites/accept", tokenBody(t1)), 200, "")
	_, t2 := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(b, "POST", "/api/v1/invites/accept", tokenBody(t2)), 409, dto.CodeAlreadyModerator)

	f.h.o.MaxModerators = 1
	rec := f.do(c, "POST", "/api/v1/invites/accept", tokenBody(t2))
	wantStatus(t, rec, 409, dto.CodeLimit)
	if got := decode[dto.ErrorBody](t, rec).Limit; got != dto.LimitModerators {
		t.Fatalf("limit = %q", got)
	}
	// Only the one successful accept notified.
	if len(f.notes.grants) != 1 || len(f.notes.published) != 1 {
		t.Fatalf("refused accepts notified: %v %+v", f.notes.grants, f.notes.published)
	}
	wantLists(t, f.notes, s)
}

func TestAcceptTwiceIsNot500(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	c := f.user("C", "3", "")
	_, token := f.invite(s, auction.PresetHelper)
	wantStatus(t, f.do(b, "POST", "/api/v1/invites/accept", tokenBody(token)), 200, "")
	wantStatus(t, f.do(b, "POST", "/api/v1/invites/accept", tokenBody(token)), 404, dto.CodeInviteInvalid)
	wantStatus(t, f.do(c, "POST", "/api/v1/invites/accept", tokenBody(token)), 404, dto.CodeInviteInvalid)
}

func TestInviteRoutesRateLimited(t *testing.T) {
	f := newHFixture(t)
	b := f.user("B", "2", "")
	c := f.user("C", "3", "")
	d := f.user("D", "4", "")
	body := tokenBody(strings.Repeat("A", 43))
	const ipA, ipB, ipC = "198.51.100.1:1", "198.51.100.2:1", "198.51.100.3:1"
	for i := 0; i < 10; i++ {
		wantStatus(t, f.doFrom(ipA, b, "POST", "/api/v1/invites/preview", body), 404, dto.CodeInviteInvalid)
	}
	rec := f.doFrom(ipA, b, "POST", "/api/v1/invites/preview", body)
	wantStatus(t, rec, 429, dto.CodeRateLimited)
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Accept shares the budget.
	wantStatus(t, f.doFrom(ipA, b, "POST", "/api/v1/invites/accept", body), 429, dto.CodeRateLimited)
	// Another user on the same address: the IP bucket is empty.
	wantStatus(t, f.doFrom(ipA, c, "POST", "/api/v1/invites/preview", body), 429, dto.CodeRateLimited)
	// The same user from a new address: the user bucket is empty.
	wantStatus(t, f.doFrom(ipB, b, "POST", "/api/v1/invites/preview", body), 429, dto.CodeRateLimited)
	// A new user on a new address is fine.
	wantStatus(t, f.doFrom(ipC, d, "POST", "/api/v1/invites/preview", body), 404, dto.CodeInviteInvalid)
}

func TestInviteResponsesNoStore(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	b := f.user("B", "2", "")
	_, token := f.invite(s, auction.PresetHelper)
	for _, path := range []string{"preview", "accept"} {
		rec := f.do(b, "POST", "/api/v1/invites/"+path, tokenBody(token))
		wantStatus(t, rec, 200, "")
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: Cache-Control = %q", path, got)
		}
	}
	rec := f.do(b, "POST", "/api/v1/invites/preview", tokenBody(token))
	wantStatus(t, rec, 404, dto.CodeInviteInvalid)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("error response: Cache-Control = %q", got)
	}
}
