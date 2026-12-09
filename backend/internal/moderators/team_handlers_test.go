package moderators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// moderate makes a moderator of the streamer and returns their user and grant id.
func (f *hfix) moderate(streamerID, name, twitchID string) (userID, grantID string) {
	f.t.Helper()
	userID = f.user(name, twitchID, "")
	_, token := f.invite(streamerID, auction.PresetHelper)
	m, err := f.store.AcceptInvite(context.Background(), token, userID, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return userID, m.GrantID
}

func (f *hfix) lastPublished() published {
	f.t.Helper()
	if len(f.notes.published) == 0 {
		f.t.Fatal("nothing published")
	}
	return f.notes.published[len(f.notes.published)-1]
}

// quiet checks the number of GrantsChanged calls and published messages so far.
func (f *hfix) quiet(grants, published int) {
	f.t.Helper()
	if len(f.notes.grants) != grants || len(f.notes.published) != published {
		f.t.Fatalf("grants %v, published %v, want %d and %d", f.notes.grants, f.notes.published, grants, published)
	}
}

func TestUpdateModerator(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	mod, id := f.moderate(s, "M", "2")
	path := "/api/v1/moderators/" + id
	put := func(version int, preset string, perms []string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(dto.ModeratorUpdate{Version: version, Preset: preset, Permissions: perms})
		return f.do(s, "PUT", path, string(b))
	}
	version := func() int {
		return decode[dto.ModeratorList](t, f.do(s, "GET", "/api/v1/moderators", "")).Items[0].Version
	}

	// A named preset without permissions grants the preset's set.
	rec := put(version(), "moderator", []string{})
	wantStatus(t, rec, 200, "")
	m := decode[dto.Moderator](t, rec)
	if m.Preset != "moderator" || !slices.Equal(m.Permissions, auction.Presets[auction.PresetModerator].Names()) {
		t.Fatalf("moderator = %+v", m)
	}
	f.quiet(1, 1)
	wantLists(t, f.notes, s)
	if got := f.notes.grants[0]; got != s {
		t.Fatalf("GrantsChanged(%s), want %s", got, s)
	}
	p := f.lastPublished()
	if p.userID != mod || p.msg.Type != realtime.MsgAccess || p.msg.StreamerID != s || p.msg.Role != realtime.AccessRoleModerator ||
		p.msg.Preset != "moderator" || !slices.Equal(p.msg.Permissions, m.Permissions) {
		t.Fatalf("access = %+v", p)
	}

	// The Helper set sent as custom is stored as helper; a set matching no preset sent as
	// custom stays custom; a named preset with other bits keeps the name ("Helper (changed)").
	helper := auction.Presets[auction.PresetHelper].Names()
	rec = put(version(), "custom", helper)
	wantStatus(t, rec, 200, "")
	if got := decode[dto.Moderator](t, rec).Preset; got != "helper" {
		t.Fatalf("preset = %q, want helper", got)
	}
	rec = put(version(), "custom", []string{"placeBids"})
	wantStatus(t, rec, 200, "")
	if got := decode[dto.Moderator](t, rec).Preset; got != "custom" {
		t.Fatalf("preset = %q, want custom", got)
	}
	rec = put(version(), "helper", []string{"placeBids"})
	wantStatus(t, rec, 200, "")
	if got := decode[dto.Moderator](t, rec); got.Preset != "helper" || !slices.Equal(got.Permissions, []string{"placeBids"}) {
		t.Fatalf("moderator = %+v, want helper with placeBids", got)
	}
	f.quiet(4, 4)

	// Failures notify nobody.
	cur := version()
	rec = put(cur-1, "helper", []string{})
	wantStatus(t, rec, 409, dto.CodeConflict)
	if seq := decode[dto.ErrorBody](t, rec).Seq; seq == nil || *seq != int64(cur) {
		t.Fatalf("seq = %v, want %d", seq, cur)
	}
	wantStatus(t, put(cur, "custom", []string{}), 400, dto.CodeInvalid)
	wantStatus(t, put(cur, "nope", []string{}), 400, dto.CodeInvalid)
	wantStatus(t, put(cur, "custom", []string{"fly"}), 400, dto.CodeInvalid)
	versioned := `{"version":1,"preset":"moderator","permissions":[]}`
	wantStatus(t, f.do(s, "PUT", "/api/v1/moderators/00000000-0000-0000-0000-000000000000", versioned), 404, dto.CodeNotFound)
	wantStatus(t, f.do(s, "PUT", "/api/v1/moderators/x", versioned), 404, dto.CodeNotFound)
	wantStatus(t, f.do(mod, "PUT", path, moderatorBody), 403, dto.CodeHandleRequired)
	f.quiet(4, 4)
	wantLists(t, f.notes, s, s, s, s)
}

func TestRemoveModerator(t *testing.T) {
	f := newHFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	mod, id := f.moderate(s, "M", "2")

	wantStatus(t, f.do(mod, "DELETE", "/api/v1/moderators/"+id, ""), 403, dto.CodeHandleRequired)
	f.quiet(0, 0)
	wantLists(t, f.notes)
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/"+id, ""), 204, "")
	f.quiet(1, 1)
	wantLists(t, f.notes, s)
	p := f.lastPublished()
	if p.userID != mod || p.msg.Type != realtime.MsgAccess || p.msg.StreamerID != s || p.msg.Role != realtime.AccessRoleNone {
		t.Fatalf("access = %+v", p)
	}
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/"+id, ""), 404, dto.CodeNotFound)
	f.quiet(1, 1)

	// A pending import has no user to tell.
	if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "100", Login: "alice", Name: "Alice"}}, 0); err != nil {
		t.Fatal(err)
	}
	grants, _ := f.list(s)
	if len(grants) != 1 || grants[0].Status != StatusPending {
		t.Fatalf("grants = %+v", grants)
	}
	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderators/"+grants[0].ID, ""), 204, "")
	f.quiet(2, 1)
	wantLists(t, f.notes, s, s)
}

func TestModeratingAndLeave(t *testing.T) {
	f := newHFixture(t)
	s := f.user("S", "1", "streamer_s")
	mod, _ := f.moderate(s, "M", "2")
	f.h.o.Live = func(_ context.Context, id string) (*dto.AuctionSummary, error) {
		return &dto.AuctionSummary{ID: "live-" + id}, nil
	}

	rec := f.do(mod, "GET", "/api/v1/moderating", "")
	wantStatus(t, rec, 200, "")
	l := decode[dto.ModeratingList](t, rec)
	if len(l.Items) != 1 || l.Items[0].StreamerID != s || l.Items[0].StreamerHandle != "streamer_s" ||
		l.Items[0].Preset != "helper" || l.Items[0].LiveAuction == nil || l.Items[0].LiveAuction.ID != "live-"+s {
		t.Fatalf("items = %+v", l.Items)
	}

	// A failing live lookup leaves liveAuction null and the list intact.
	f.h.o.Live = func(context.Context, string) (*dto.AuctionSummary, error) { return nil, errors.New("down") }
	rec = f.do(mod, "GET", "/api/v1/moderating", "")
	wantStatus(t, rec, 200, "")
	if l = decode[dto.ModeratingList](t, rec); len(l.Items) != 1 || l.Items[0].LiveAuction != nil {
		t.Fatalf("items = %+v", l.Items)
	}

	rec = f.do(s, "GET", "/api/v1/moderating", "")
	wantStatus(t, rec, 200, "")
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("body = %s", rec.Body.String())
	}

	wantStatus(t, f.do(s, "DELETE", "/api/v1/moderating/"+s, ""), 404, dto.CodeNotFound)
	f.quiet(0, 0)
	wantLists(t, f.notes)
	wantStatus(t, f.do(mod, "DELETE", "/api/v1/moderating/"+s, ""), 204, "")
	f.quiet(1, 1)
	// The streamer's open Settings drops the moderator who left.
	wantLists(t, f.notes, s)
	p := f.lastPublished()
	if p.userID != mod || p.msg.Type != realtime.MsgAccess || p.msg.StreamerID != s || p.msg.Role != realtime.AccessRoleNone {
		t.Fatalf("access = %+v", p)
	}
	wantStatus(t, f.do(mod, "DELETE", "/api/v1/moderating/"+s, ""), 404, dto.CodeNotFound)
}
