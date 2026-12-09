package moderators

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/realtime"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestLoginActivator: a Twitch login activates the person's pending imports; each streamer's
// engine is told and the user gets access with the grant as stored (the streamer may have
// edited the pending row). Another provider or a login with nothing pending does nothing.
func TestLoginActivator(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s1 := f.user("S1", "1", "streamer_one")
	s2 := f.user("S2", "2", "streamer_two")
	for _, s := range []string{s1, s2} {
		if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "200", Login: "bob", Name: "Twitch Bob"}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	pending, _ := f.list(s2)
	cohost := auction.Presets[auction.PresetCohost]
	if _, err := f.store.Update(ctx, s2, pending[0].ID, pending[0].Version, auction.PresetCohost, cohost); err != nil {
		t.Fatal(err)
	}
	b := f.user("Bob", "200", "")
	notes := &recorder{}
	hook := LoginActivator(f.store, notes, notes.publish, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))

	hook(ctx, b, "kick", "200")
	if len(notes.grants) != 0 || len(notes.published) != 0 {
		t.Fatalf("another provider notified: %v %v", notes.grants, notes.published)
	}
	wantLists(t, notes)

	hook(ctx, b, ProviderTwitch, "200")
	if !slices.Equal(notes.grants, []string{s1, s2}) {
		t.Fatalf("GrantsChanged = %v, want [%s %s]", notes.grants, s1, s2)
	}
	// Each streamer's open Settings sees the pending row turn active.
	wantLists(t, notes, s1, s2)
	want := []published{
		{b, realtime.ServerMessage{Type: realtime.MsgAccess, StreamerID: s1, Role: realtime.AccessRoleModerator,
			Permissions: auction.Presets[auction.PresetHelper].Names(), Preset: string(auction.PresetHelper)}},
		{b, realtime.ServerMessage{Type: realtime.MsgAccess, StreamerID: s2, Role: realtime.AccessRoleModerator,
			Permissions: cohost.Names(), Preset: string(auction.PresetCohost)}},
	}
	if len(notes.published) != len(want) {
		t.Fatalf("published = %+v", notes.published)
	}
	for i, w := range want {
		g := notes.published[i]
		if g.userID != w.userID || g.msg.Type != w.msg.Type || g.msg.StreamerID != w.msg.StreamerID ||
			g.msg.Role != w.msg.Role || g.msg.Preset != w.msg.Preset || !slices.Equal(g.msg.Permissions, w.msg.Permissions) {
			t.Fatalf("published[%d] = %+v, want %+v", i, g, w)
		}
	}

	// The next login finds nothing pending and sends nothing.
	hook(ctx, b, ProviderTwitch, "200")
	if len(notes.grants) != 2 || len(notes.published) != 2 {
		t.Fatalf("second login notified: %v %v", notes.grants, notes.published)
	}
	wantLists(t, notes, s1, s2)
}

// TestLoginActivatorLimit: at the limit the row stays pending and nothing is sent; once a
// slot is free a later login activates it.
func TestLoginActivatorLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	_, token := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, token, m, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "300", Login: "bob", Name: "Bob"}}, 1); err != nil {
		t.Fatal(err)
	}
	b := f.user("Bob", "300", "")
	notes := &recorder{}
	hook := LoginActivator(f.store, notes, notes.publish, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	hook(ctx, b, ProviderTwitch, "300")
	if len(notes.grants) != 0 || len(notes.published) != 0 {
		t.Fatalf("notified at the limit: %v %v", notes.grants, notes.published)
	}
	// The streamer's open Settings tab learns that the pending row is now blocked by the limit.
	wantLists(t, notes, s)
	if grants, _ := f.list(s); len(grants) != 2 || grants[1].Status != StatusPending || grants[1].Blocked != BlockedLimit {
		t.Fatalf("grants = %+v", grants)
	}
	if err := f.store.Leave(ctx, m, s); err != nil {
		t.Fatal(err)
	}
	hook(ctx, b, ProviderTwitch, "300")
	if !slices.Equal(notes.grants, []string{s}) || len(notes.published) != 1 {
		t.Fatalf("after a slot freed: %v %v", notes.grants, notes.published)
	}
	wantLists(t, notes, s, s)
}

// failingNotifier closes the pool when told, so the grant lookup that follows fails.
type failingNotifier struct {
	recorder
	pool *pgxpool.Pool
}

func (n *failingNotifier) GrantsChanged(streamerID string) {
	n.pool.Close()
	n.recorder.GrantsChanged(streamerID)
}

// TestLoginActivatorErrors: a failed activation is logged with the user id, never the Twitch
// id, and returns; a failed grant lookup skips that access message, the engine is still told.
func TestLoginActivatorErrors(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbtest.NewURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &fixture{t: t, pool: pool, base: time.Now().UTC().Truncate(time.Microsecond)}
	f.store = NewStore(pool, Options{Now: f.now})
	s := f.user("S", "1", "streamer_s")
	if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "40404", Login: "bob", Name: "Bob"}}, 0); err != nil {
		t.Fatal(err)
	}
	b := f.user("Bob", "40404", "")

	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	notes := &failingNotifier{pool: pool}
	LoginActivator(f.store, notes, notes.publish, 0, logger)(ctx, b, ProviderTwitch, "40404")
	if !slices.Equal(notes.grants, []string{s}) || len(notes.published) != 0 {
		t.Fatalf("lookup failure: GrantsChanged %v, published %v", notes.grants, notes.published)
	}
	wantLists(t, &notes.recorder, s) // the streamer's list changed all the same
	if out := logs.String(); !strings.Contains(out, b) || strings.Contains(out, "40404") {
		t.Fatalf("lookup failure log = %q", out)
	}

	// The pool is closed now: activation itself fails.
	logs = &lockedBuffer{}
	logger = slog.New(slog.NewTextHandler(logs, nil))
	notes = &failingNotifier{pool: pool}
	LoginActivator(f.store, notes, notes.publish, 0, logger)(ctx, b, ProviderTwitch, "40404")
	if len(notes.grants) != 0 || len(notes.published) != 0 {
		t.Fatalf("activation failure notified: %v %v", notes.grants, notes.published)
	}
	if out := logs.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, b) || strings.Contains(out, "40404") {
		t.Fatalf("activation failure log = %q", out)
	}
}
