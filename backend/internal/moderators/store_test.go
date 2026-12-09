package moderators

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db/dbtest"
)

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *Store
	base  time.Time    // the store clock starts here and stands still
	clock atomic.Int64 // offset added to base
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: dbtest.New(t), base: time.Now().UTC().Truncate(time.Microsecond)}
	f.store = NewStore(f.pool, Options{Now: f.now})
	return f
}

func (f *fixture) now() time.Time { return f.base.Add(time.Duration(f.clock.Load())) }

func (f *fixture) advance(d time.Duration) { f.clock.Add(int64(d)) }

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// user creates a user with a Twitch login (twitchID "" = none) and, if handle is set, a
// streamer row.
func (f *fixture) user(name, twitchID, handle string) string {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	if twitchID != "" {
		f.login(id, twitchID, name)
	}
	if handle != "" {
		f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	}
	return id
}

func (f *fixture) login(userID, twitchID, name string) {
	f.t.Helper()
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`, twitchID, userID, name)
}

func (f *fixture) invite(streamerID string, preset auction.Preset) (Invite, string) {
	f.t.Helper()
	inv, token, err := f.store.CreateInvite(context.Background(), streamerID, preset, auction.Presets[preset])
	if err != nil {
		f.t.Fatalf("create invite: %v", err)
	}
	return inv, token
}

func (f *fixture) list(streamerID string) ([]Moderator, []Invite) {
	f.t.Helper()
	g, i, err := f.store.List(context.Background(), streamerID)
	if err != nil {
		f.t.Fatal(err)
	}
	return g, i
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

func wantLimit(t *testing.T, what string, err error, limit string) {
	t.Helper()
	var le *LimitError
	if !errors.As(err, &le) || le.Limit != limit {
		t.Fatalf("%s: err = %v, want %s limit", what, err, limit)
	}
}

func TestInviteCreatePreviewAccept(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("Streamer S", "1", "streamer_s")
	m := f.user("Mod M", "2", "")

	inv, token, err := f.store.CreateInvite(ctx, s, auction.PresetModerator, auction.Presets[auction.PresetModerator])
	if err != nil {
		t.Fatal(err)
	}
	if !tokenPattern.MatchString(token) || inv.State != InviteOpen || !inv.ExpiresAt.Equal(f.now().Add(24*time.Hour)) {
		t.Fatalf("invite %+v, token %q", inv, token)
	}
	// Only the hash is stored.
	hash := sha256.Sum256([]byte(token))
	if n := f.count(`SELECT count(*) FROM moderator_invites WHERE token_hash = $1`, hash[:]); n != 1 {
		t.Fatalf("%d invites with the token's hash", n)
	}
	if n := f.count(`SELECT count(*) FROM moderator_invites WHERE position(convert_to($1, 'UTF8') IN token_hash) > 0`, token); n != 0 {
		t.Fatal("the token itself is stored")
	}
	if got := InviteURL(&url.URL{Scheme: "https", Host: "auc.example"}, token); got != "https://auc.example/invite#t="+token {
		t.Errorf("url = %q", got)
	}

	p, err := f.store.PreviewInvite(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if p.StreamerID != s || p.StreamerHandle != "streamer_s" || p.StreamerName != "Streamer S" || p.Preset != auction.PresetModerator ||
		p.Permissions != auction.Presets[auction.PresetModerator] || !p.ExpiresAt.Equal(inv.ExpiresAt) {
		t.Fatalf("preview = %+v", p)
	}

	got, err := f.store.AcceptInvite(ctx, token, m, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.StreamerID != s || got.StreamerHandle != "streamer_s" || got.StreamerName != "Streamer S" || got.Preset != auction.PresetModerator ||
		got.Permissions != auction.Presets[auction.PresetModerator] || got.Version != 1 || got.GrantID == "" {
		t.Fatalf("accept = %+v", got)
	}
	grants, invites := f.list(s)
	if len(grants) != 1 || grants[0].ID != got.GrantID || grants[0].UserID != m || grants[0].Name != "Mod M" ||
		grants[0].Status != StatusActive || grants[0].Source != SourceInvite || grants[0].ExpiresAt != nil || grants[0].Blocked != "" {
		t.Fatalf("grants = %+v", grants)
	}
	if len(invites) != 1 || invites[0].State != InviteUsed || invites[0].UsedBy != m {
		t.Fatalf("invites = %+v", invites)
	}

	// Used: the same answer as an unknown token, for preview and accept.
	other := f.user("Other", "3", "")
	_, err = f.store.AcceptInvite(ctx, token, other, 0)
	wantErr(t, "reused invite", err, ErrInviteInvalid)
	_, err = f.store.PreviewInvite(ctx, token)
	wantErr(t, "preview of a used invite", err, ErrInviteInvalid)
}

func TestInvalidInvitesLookAlike(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	revokedInv, revoked := f.invite(s, auction.PresetHelper)
	_, expired := f.invite(s, auction.PresetHelper)
	if err := f.store.RevokeInvite(ctx, s, revokedInv.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RevokeInvite(ctx, s, revokedInv.ID); err != nil {
		t.Fatalf("revoking twice: %v", err)
	}
	f.advance(24 * time.Hour) // both expire now; the revoked one was revoked before
	_, fresh := f.invite(s, auction.PresetHelper)

	unknown, _ := newToken()
	for name, token := range map[string]string{
		"unknown":   unknown,
		"malformed": "not-a-token",
		"too long":  unknown + "A",
		"revoked":   revoked,
		"expired":   expired,
		"empty":     "",
	} {
		_, err := f.store.PreviewInvite(ctx, token)
		wantErr(t, name+" preview", err, ErrInviteInvalid)
		_, err = f.store.AcceptInvite(ctx, token, m, 0)
		wantErr(t, name+" accept", err, ErrInviteInvalid)
	}
	if _, err := f.store.AcceptInvite(ctx, fresh, m, 0); err != nil {
		t.Fatalf("fresh invite: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants`); n != 1 {
		t.Fatalf("%d grants, want 1", n)
	}
	_, invites := f.list(s)
	states := map[InviteState]int{}
	for _, inv := range invites {
		states[inv.State]++
	}
	if states[InviteUsed] != 1 || states[InviteRevoked] != 1 || states[InviteExpired] != 1 {
		t.Fatalf("states = %v", states)
	}
}

func TestRevokeInvite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	other := f.user("O", "9", "other_s")
	m := f.user("M", "2", "")
	inv, token := f.invite(s, auction.PresetHelper)

	wantErr(t, "another streamer's invite", f.store.RevokeInvite(ctx, other, inv.ID), ErrNotFound)
	wantErr(t, "unknown id", f.store.RevokeInvite(ctx, s, uuid.Must(uuid.NewV7()).String()), ErrNotFound)
	wantErr(t, "not a uuid", f.store.RevokeInvite(ctx, s, "x"), ErrNotFound)
	if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "used invite", f.store.RevokeInvite(ctx, s, inv.ID), ErrInviteUsed)
}

func TestOwnInviteStaysUsable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	_, token := f.invite(s, auction.PresetHelper)
	_, err := f.store.AcceptInvite(ctx, token, s, 0)
	wantErr(t, "own invite", err, ErrOwnInvite)
	if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
		t.Fatalf("after the streamer's own try: %v", err)
	}
}

// A streamer's own invite that is no longer usable is invalid like anyone else's: the
// own-invite answer is only for a link that still works for someone else.
func TestOwnEndedInviteIsInvalid(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")

	_, used := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, used, m, 0); err != nil {
		t.Fatal(err)
	}
	revokedInv, revoked := f.invite(s, auction.PresetHelper)
	if err := f.store.RevokeInvite(ctx, s, revokedInv.ID); err != nil {
		t.Fatal(err)
	}
	_, expired := f.invite(s, auction.PresetHelper)
	f.advance(24 * time.Hour)

	for name, token := range map[string]string{"used": used, "revoked": revoked, "expired": expired} {
		_, err := f.store.AcceptInvite(ctx, token, s, 0)
		wantErr(t, "own "+name+" invite", err, ErrInviteInvalid)
	}
}

// PD-19: accepting a second invite of the same streamer is refused and leaves it usable.
func TestAlreadyModerator(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	n := f.user("N", "3", "")
	_, first := f.invite(s, auction.PresetHelper)
	_, second := f.invite(s, auction.PresetCohost)
	if _, err := f.store.AcceptInvite(ctx, first, m, 0); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.AcceptInvite(ctx, second, m, 0)
	wantErr(t, "second invite", err, ErrAlreadyModerator)
	got, err := f.store.AcceptInvite(ctx, second, n, 0)
	if err != nil || got.Preset != auction.PresetCohost {
		t.Fatalf("second invite by someone else: %+v, %v", got, err)
	}
	grants, _ := f.list(s)
	if len(grants) != 2 || grants[0].Preset != auction.PresetHelper {
		t.Fatalf("grants = %+v", grants)
	}
}

func TestInviteLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	nobody := f.user("N", "2", "")

	_, _, err := f.store.CreateInvite(ctx, nobody, auction.PresetHelper, auction.Presets[auction.PresetHelper])
	wantErr(t, "user without a handle", err, ErrNotStreamer)
	_, _, err = f.store.CreateInvite(ctx, s, "owner", auction.PermPlaceBids)
	wantErr(t, "unknown preset", err, ErrBadRequest)
	_, _, err = f.store.CreateInvite(ctx, s, auction.PresetCustom, auction.AllPermissions+1)
	wantErr(t, "unknown permission bit", err, ErrBadRequest)

	var ids []string
	for range MaxOpenInvites {
		inv, _ := f.invite(s, auction.PresetHelper)
		ids = append(ids, inv.ID)
	}
	_, _, err = f.store.CreateInvite(ctx, s, auction.PresetHelper, auction.Presets[auction.PresetHelper])
	wantLimit(t, "11th open invite", err, LimitInvites)
	// Revoked invites are not open, but count toward the daily cap.
	for _, id := range ids {
		if err := f.store.RevokeInvite(ctx, s, id); err != nil {
			t.Fatal(err)
		}
	}
	for range MaxInvitesPerDay - MaxOpenInvites {
		inv, _ := f.invite(s, auction.PresetHelper)
		if err := f.store.RevokeInvite(ctx, s, inv.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err = f.store.CreateInvite(ctx, s, auction.PresetHelper, auction.Presets[auction.PresetHelper])
	wantErr(t, "21st invite in a day", err, ErrTooManyInvites)
	f.advance(24*time.Hour + time.Second)
	f.invite(s, auction.PresetHelper)
}

// §10.2: single use under 20 concurrent accepts — one grant.
func TestAcceptIsSingleUseUnderConcurrency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	_, token := f.invite(s, auction.PresetHelper)
	const n = 20
	users := make([]string, n)
	for i := range users {
		users[i] = f.user("U", fmt.Sprint(1000+i), "")
	}
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { _, errs[i] = f.store.AcceptInvite(ctx, token, users[i], 0) })
	}
	wg.Wait()
	ok := 0
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrInviteInvalid):
			t.Errorf("accept %d: %v", i, err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d acceptances succeeded, want 1", ok)
	}
	if c := f.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1`, s); c != 1 {
		t.Fatalf("%d grants, want 1", c)
	}
}

// §10.2: limit 1 with two concurrent accepts of two invites — one 409 limit, and the refused
// invite stays usable.
func TestAcceptLimitUnderConcurrency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	a, b := f.user("A", "2", ""), f.user("B", "3", "")
	_, ta := f.invite(s, auction.PresetHelper)
	_, tb := f.invite(s, auction.PresetHelper)
	var errA, errB error
	var wg sync.WaitGroup
	wg.Go(func() { _, errA = f.store.AcceptInvite(ctx, ta, a, 1) })
	wg.Go(func() { _, errB = f.store.AcceptInvite(ctx, tb, b, 1) })
	wg.Wait()
	refused := errA
	if errA == nil {
		refused = errB
	} else if errB != nil {
		t.Fatalf("both refused: %v, %v", errA, errB)
	}
	wantLimit(t, "second acceptance", refused, LimitModerators)
	if c := f.count(`SELECT count(*) FROM moderator_grants WHERE status = 'active'`); c != 1 {
		t.Fatalf("%d active grants, want 1", c)
	}
	_, invites := f.list(s)
	open := 0
	for _, inv := range invites {
		if inv.State == InviteOpen {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("%d open invites after the refusal, want 1", open)
	}
	// Unlimited: the refused one can now be accepted.
	token, user := tb, b
	if errA != nil {
		token, user = ta, a
	}
	if _, err := f.store.AcceptInvite(ctx, token, user, 0); err != nil {
		t.Fatalf("refused invite later: %v", err)
	}
}

func TestAcceptReplacesPendingImport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "200", Login: "mod_m", Name: "Mod M"}}, 0); err != nil {
		t.Fatal(err)
	}
	m := f.user("Mod M", "200", "") // logs in later; the login hook has not run
	_, token := f.invite(s, auction.PresetModerator)
	if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
		t.Fatal(err)
	}
	grants, _ := f.list(s)
	if len(grants) != 1 || grants[0].Status != StatusActive || grants[0].Source != SourceInvite || grants[0].UserID != m {
		t.Fatalf("grants = %+v", grants)
	}
}

func TestImport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "999", "streamer_s")
	a := f.user("Alice", "100", "")
	c := f.user("Carol", "300", "")
	_, token := f.invite(s, auction.PresetCohost)
	if _, err := f.store.AcceptInvite(ctx, token, c, 0); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("ж", 70) + "​"
	mods := []TwitchModerator{
		{UserID: "100", Login: "alice", Name: "Alice"},
		{UserID: "200", Login: "bob", Name: "  Bob​  "},
		{UserID: "300", Login: "carol", Name: "Carol"}, // already a moderator (invite)
		{UserID: "999", Login: "s", Name: "S"},         // the streamer
		{UserID: "x1", Login: "bad", Name: "Bad"},      // not a Twitch id
		{UserID: "200", Login: "bob", Name: "Bob"},     // duplicate
		{UserID: "400", Login: "dan_login", Name: long},
	}
	res, err := f.store.Import(ctx, s, mods, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Active != 1 || res.Pending != 2 || res.Skipped != 4 || !slices.Equal(res.Activated, []string{a}) || len(res.NotModerators) != 0 {
		t.Fatalf("result = %+v", res)
	}
	grants, _ := f.list(s)
	byName := map[string]Moderator{}
	for _, g := range grants {
		byName[g.Name] = g
	}
	alice, bob := byName["Alice"], byName["Bob"]
	if alice.Status != StatusActive || alice.UserID != a || alice.Source != SourceTwitch || alice.Preset != auction.PresetHelper ||
		alice.Permissions != auction.Presets[auction.PresetHelper] {
		t.Errorf("alice = %+v", alice)
	}
	if bob.Status != StatusPending || bob.UserID != "" || bob.ExpiresAt == nil || !bob.ExpiresAt.Equal(f.now().Add(PendingTTL)) ||
		bob.Preset != auction.PresetHelper || bob.Blocked != "" {
		t.Errorf("bob = %+v", bob)
	}
	var dan Moderator
	for _, g := range grants {
		if strings.HasPrefix(g.Name, "жжж") {
			dan = g
		}
	}
	if len([]rune(dan.Name)) != 64 || strings.Contains(dan.Name, "​") {
		t.Errorf("long name stored as %q", dan.Name)
	}
	if byName["Carol"].Preset != auction.PresetCohost {
		t.Errorf("carol's invite grant changed: %+v", byName["Carol"])
	}

	// Re-import: nothing is overwritten; people no longer moderators on Twitch are listed.
	res, err = f.store.Import(ctx, s, mods[:1], 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Active != 0 || res.Pending != 0 || res.Skipped != 1 || len(res.NotModerators) != 2 ||
		!slices.Contains(res.NotModerators, bob.ID) || !slices.Contains(res.NotModerators, dan.ID) {
		t.Fatalf("re-import = %+v", res)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1`, s); n != 4 {
		t.Fatalf("%d grants after the re-import, want 4", n)
	}

	_, err = f.store.Import(ctx, s, make([]TwitchModerator, MaxImport+1), 0)
	wantErr(t, "too many", err, ErrBadRequest)
	nobody := f.user("N", "", "")
	_, err = f.store.Import(ctx, nobody, mods, 0)
	wantErr(t, "user without a handle", err, ErrNotStreamer)
}

// An existing user over the limit gets a pending grant shown as blocked; it activates at
// their next login once a slot is free.
func TestImportOverTheLimitActivatesLater(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	first := f.user("First", "2", "")
	a := f.user("Alice", "100", "")
	_, token := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, token, first, 1); err != nil {
		t.Fatal(err)
	}
	res, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "100", Login: "alice", Name: "Alice"}}, 1)
	if err != nil || res.Active != 0 || res.Pending != 0 || res.Limited != 1 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	grants, _ := f.list(s)
	if len(grants) != 2 || grants[1].Status != StatusPending || grants[1].Blocked != BlockedLimit {
		t.Fatalf("grants = %+v", grants)
	}
	if got, err := f.store.ActivatePending(ctx, a, ProviderTwitch, "100", 1); err != nil || len(got) != 0 {
		t.Fatalf("activation at the limit: %v, %v", got, err)
	}
	if _, err := f.store.Remove(ctx, s, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.store.ActivatePending(ctx, a, ProviderTwitch, "100", 1); err != nil || !slices.Equal(got, []string{s}) {
		t.Fatalf("activation with a free slot: %v, %v", got, err)
	}
}

// A re-import activates the pending grant of an existing user the limit blocked once a slot
// is free (m4-design §2.3 step 5), keeping what the streamer set on the row; while the limit
// still blocks it, the row counts as limited (not skipped) and its expiry restarts (PD-9).
func TestReimportActivatesABlockedPendingGrant(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	first := f.user("First", "2", "")
	a := f.user("Alice", "100", "")
	_, token := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, token, first, 1); err != nil {
		t.Fatal(err)
	}
	alice := []TwitchModerator{{UserID: "100", Login: "alice", Name: "Alice"}}
	if res, err := f.store.Import(ctx, s, alice, 1); err != nil || res.Limited != 1 || res.Pending != 0 || res.Skipped != 0 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	f.advance(time.Hour)
	res, err := f.store.Import(ctx, s, alice, 1)
	if err != nil || res.Active != 0 || res.Limited != 1 || res.Pending != 0 || res.Skipped != 0 || len(res.Activated) != 0 {
		t.Fatalf("re-import at the limit = %+v, %v", res, err)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND twitch_user_id = '100' AND status = 'pending' AND expires_at = $2`,
		s, f.now().Add(PendingTTL)); n != 1 {
		t.Fatalf("%d pending rows of Alice with a restarted expiry", n)
	}
	// The streamer made the row a Moderator meanwhile.
	f.exec(`UPDATE moderator_grants SET preset = 'moderator', permissions = $2 WHERE streamer_id = $1 AND twitch_user_id = '100'`,
		s, int64(auction.Presets[auction.PresetModerator]))
	grants, _ := f.list(s)
	for _, g := range grants {
		if g.UserID == first {
			if _, err := f.store.Remove(ctx, s, g.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	res, err = f.store.Import(ctx, s, alice, 1)
	if err != nil || res.Active != 1 || res.Limited != 0 || res.Pending != 0 || res.Skipped != 0 || !slices.Equal(res.Activated, []string{a}) {
		t.Fatalf("re-import with a free slot = %+v, %v", res, err)
	}
	grants, _ = f.list(s)
	if len(grants) != 1 || grants[0].Status != StatusActive || grants[0].UserID != a || grants[0].Name != "Alice" ||
		grants[0].ExpiresAt != nil || grants[0].Preset != auction.PresetModerator || grants[0].Source != SourceTwitch {
		t.Fatalf("grants = %+v", grants)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE pending_name IS NOT NULL`); n != 0 {
		t.Errorf("%d active grants keep the pending name", n)
	}
	// Active now: a further re-import skips it.
	if res, err := f.store.Import(ctx, s, alice, 1); err != nil || res.Skipped != 1 || res.Active != 0 || res.Limited != 0 {
		t.Fatalf("third import = %+v, %v", res, err)
	}
}

// A re-import restarts the expiry of a still-pending row it skips (PD-9).
func TestReimportRestartsPendingExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	bob := []TwitchModerator{{UserID: "200", Login: "bob", Name: "Bob"}}
	if res, err := f.store.Import(ctx, s, bob, 0); err != nil || res.Pending != 1 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	f.advance(PendingTTL - time.Hour)
	res, err := f.store.Import(ctx, s, bob, 0)
	if err != nil || res.Skipped != 1 || res.Pending != 0 || res.Limited != 0 {
		t.Fatalf("re-import = %+v, %v", res, err)
	}
	grants, _ := f.list(s)
	if len(grants) != 1 || grants[0].Status != StatusPending || grants[0].ExpiresAt == nil || !grants[0].ExpiresAt.Equal(f.now().Add(PendingTTL)) {
		t.Fatalf("grants = %+v", grants)
	}
	f.advance(2 * time.Hour) // past the first expiry
	if grants, _ := f.list(s); len(grants) != 1 || grants[0].Status != StatusPending {
		t.Fatalf("after the first expiry = %+v", grants)
	}
}

func TestActivatePending(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s1 := f.user("S1", "1", "streamer_one")
	s2 := f.user("S2", "2", "streamer_two")
	for _, s := range []string{s1, s2} {
		if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "200", Login: "bob", Name: "Twitch Bob"}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	b := f.user("Bob", "200", "")
	if got, err := f.store.ActivatePending(ctx, b, "kick", "200", 0); err != nil || got != nil {
		t.Fatalf("another provider: %v, %v", got, err)
	}
	got, err := f.store.ActivatePending(ctx, b, ProviderTwitch, "200", 0)
	if err != nil || !slices.Equal(got, []string{s1, s2}) {
		t.Fatalf("activate = %v, %v", got, err)
	}
	grants, _ := f.list(s1)
	if len(grants) != 1 || grants[0].Status != StatusActive || grants[0].UserID != b || grants[0].Name != "Bob" ||
		grants[0].Version != 2 || grants[0].ExpiresAt != nil || grants[0].Source != SourceTwitch {
		t.Fatalf("grants = %+v", grants)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE pending_name IS NOT NULL`); n != 0 {
		t.Errorf("%d active grants keep the pending name", n)
	}
	if got, err := f.store.ActivatePending(ctx, b, ProviderTwitch, "200", 0); err != nil || len(got) != 0 {
		t.Fatalf("second login: %v, %v", got, err)
	}

	// An expired pending import neither activates nor shows; the cleanup deletes it.
	s3 := f.user("S3", "3", "streamer_three")
	if _, err := f.store.Import(ctx, s3, []TwitchModerator{{UserID: "500", Login: "eve", Name: "Eve"}}, 0); err != nil {
		t.Fatal(err)
	}
	f.advance(PendingTTL)
	e := f.user("Eve", "500", "")
	if got, err := f.store.ActivatePending(ctx, e, ProviderTwitch, "500", 0); err != nil || len(got) != 0 {
		t.Fatalf("expired import: %v, %v", got, err)
	}
	if grants, _ := f.list(s3); len(grants) != 0 {
		t.Fatalf("expired import listed: %+v", grants)
	}
	if _, pending, err := f.store.Cleanup(ctx); err != nil || pending != 1 {
		t.Fatalf("cleanup: %d pending, %v", pending, err)
	}
}

// One login activates at most MaxActivationsPerLogin pending imports, oldest first; the rest
// activate at later logins.
func TestActivatePendingIsBounded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var streamers []string
	for i := range MaxActivationsPerLogin + 1 {
		s := f.user(fmt.Sprintf("S%d", i), fmt.Sprintf("%d", 1000+i), fmt.Sprintf("streamer_%d", i))
		if _, err := f.store.Import(ctx, s, []TwitchModerator{{UserID: "200", Login: "bob", Name: "Bob"}}, 0); err != nil {
			t.Fatal(err)
		}
		streamers = append(streamers, s)
		f.advance(time.Second) // created_at orders the rows
	}
	b := f.user("Bob", "200", "")
	got, err := f.store.ActivatePending(ctx, b, ProviderTwitch, "200", 0)
	if err != nil || !slices.Equal(got, streamers[:MaxActivationsPerLogin]) {
		t.Fatalf("first login = %v, %v", got, err)
	}
	got, err = f.store.ActivatePending(ctx, b, ProviderTwitch, "200", 0)
	if err != nil || !slices.Equal(got, streamers[MaxActivationsPerLogin:]) {
		t.Fatalf("second login = %v, %v", got, err)
	}
}

// A person whose first login (and its ActivatePending) runs while an import is still open
// does not see the import's uncommitted pending row; the import activates them after its
// commit instead, or counts them Limited when the limit blocks them.
func TestImportActivatesWhoLoggedInMeanwhile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	var bob string
	firstLogin := func() {
		bob = f.user("Bob", "200", "") // own connection, committed at once
		if got, err := f.store.ActivatePending(ctx, bob, ProviderTwitch, "200", 0); err != nil || len(got) != 0 {
			t.Errorf("activation during the import: %v, %v", got, err)
		}
	}
	f.store.beforeImportCommit = firstLogin
	mods := []TwitchModerator{{UserID: "200", Login: "bob", Name: "Bob"}, {UserID: "300", Login: "carol", Name: "Carol"}}
	res, err := f.store.Import(ctx, s, mods, 0)
	if err != nil || res.Active != 1 || res.Pending != 1 || res.Limited != 0 || !slices.Equal(res.Activated, []string{bob}) {
		t.Fatalf("import = %+v, %v", res, err)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2 AND status = 'active'`, s, bob); n != 1 {
		t.Fatalf("%d active grants of Bob", n)
	}

	// At the limit: the reconcile leaves the row pending and counts it Limited.
	s2 := f.user("S2", "2", "streamer_two")
	first := f.user("First", "3", "")
	_, token := f.invite(s2, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, token, first, 1); err != nil {
		t.Fatal(err)
	}
	var dan string
	f.store.beforeImportCommit = func() {
		dan = f.user("Dan", "400", "")
		if got, err := f.store.ActivatePending(ctx, dan, ProviderTwitch, "400", 1); err != nil || len(got) != 0 {
			t.Errorf("activation during the import: %v, %v", got, err)
		}
	}
	res, err = f.store.Import(ctx, s2, []TwitchModerator{{UserID: "400", Login: "dan", Name: "Dan"}}, 1)
	if err != nil || res.Active != 0 || res.Pending != 0 || res.Limited != 1 || len(res.Activated) != 0 {
		t.Fatalf("import at the limit = %+v, %v", res, err)
	}
	if n := f.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND twitch_user_id = '400' AND status = 'pending'`, s2); n != 1 {
		t.Fatalf("%d pending rows of Dan", n)
	}
}

func TestUpdateRemoveLeave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	other := f.user("O", "9", "other_s")
	m := f.user("M", "2", "")
	_, token := f.invite(s, auction.PresetHelper)
	acc, err := f.store.AcceptInvite(ctx, token, m, 0)
	if err != nil {
		t.Fatal(err)
	}
	perms := auction.Presets[auction.PresetCohost] &^ auction.PermTimer

	_, err = f.store.Update(ctx, other, acc.GrantID, 1, auction.PresetCohost, perms)
	wantErr(t, "another streamer's grant", err, ErrNotFound)
	_, err = f.store.Update(ctx, s, acc.GrantID, 0, auction.PresetCohost, perms)
	wantErr(t, "version 0", err, ErrBadRequest)
	_, err = f.store.Update(ctx, s, acc.GrantID, 1, "boss", perms)
	wantErr(t, "unknown preset", err, ErrBadRequest)
	got, err := f.store.Update(ctx, s, acc.GrantID, 1, auction.PresetCohost, perms)
	if err != nil || got.Version != 2 || got.Permissions != perms || got.Preset != auction.PresetCohost || got.Name != "M" {
		t.Fatalf("update = %+v, %v", got, err)
	}
	_, err = f.store.Update(ctx, s, acc.GrantID, 1, auction.PresetHelper, auction.Presets[auction.PresetHelper])
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Current != 2 {
		t.Fatalf("stale version: %v", err)
	}

	_, err = f.store.Remove(ctx, other, acc.GrantID)
	wantErr(t, "remove another streamer's grant", err, ErrNotFound)
	if uid, err := f.store.Remove(ctx, s, acc.GrantID); err != nil || uid != m {
		t.Fatalf("remove = %q, %v", uid, err)
	}
	_, err = f.store.Remove(ctx, s, acc.GrantID)
	wantErr(t, "remove twice", err, ErrNotFound)

	_, token = f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "leave a streamer one does not moderate", f.store.Leave(ctx, m, other), ErrNotFound)
	if err := f.store.Leave(ctx, m, s); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "leave twice", f.store.Leave(ctx, m, s), ErrNotFound)
}

func TestModeratingAndActive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s1 := f.user("Zed", "1", "zed_streams")
	s2 := f.user("Amy", "2", "amy_streams")
	m := f.user("Mod", "3", "")
	for i, s := range []string{s1, s2} {
		_, token := f.invite(s, []auction.Preset{auction.PresetHelper, auction.PresetCohost}[i])
		if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.store.Moderating(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].StreamerHandle != "amy_streams" || list[0].StreamerName != "Amy" || list[0].Preset != auction.PresetCohost ||
		list[1].StreamerID != s1 || list[1].Permissions != auction.Presets[auction.PresetHelper] {
		t.Fatalf("moderating = %+v", list)
	}
	if list, _ := f.store.Moderating(ctx, s1); len(list) != 0 {
		t.Fatalf("a streamer without grants moderates %+v", list)
	}

	active, err := f.store.Active(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[m].Name != "Mod" || active[m].Permissions != auction.Presets[auction.PresetHelper] || active[m].Version != 1 ||
		active[s1].Name != "Zed" || active[s1].Permissions != auction.AllPermissions {
		t.Fatalf("active = %+v", active)
	}
	if active, err := f.store.Active(ctx, m); err != nil || len(active) != 0 {
		t.Fatalf("active grants of a user without a handle: %+v, %v", active, err)
	}
}

func TestCleanup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	_, used := f.invite(s, auction.PresetHelper)
	if _, err := f.store.AcceptInvite(ctx, used, m, 0); err != nil {
		t.Fatal(err)
	}
	revoked, _ := f.invite(s, auction.PresetHelper)
	if err := f.store.RevokeInvite(ctx, s, revoked.ID); err != nil {
		t.Fatal(err)
	}
	f.invite(s, auction.PresetHelper) // expires after 24 h
	f.advance(EndedInviteRetention)
	recent, _ := f.invite(s, auction.PresetHelper)
	f.advance(24*time.Hour + time.Second) // the first three ended more than 30 days ago; recent just expired
	invites, pending, err := f.store.Cleanup(ctx)
	if err != nil || invites != 3 || pending != 0 {
		t.Fatalf("cleanup = %d invites, %d pending, %v", invites, pending, err)
	}
	_, left := f.list(s)
	if len(left) != 1 || left[0].ID != recent.ID || left[0].State != InviteExpired {
		t.Fatalf("left = %+v", left)
	}
	if grants, _ := f.list(s); len(grants) != 1 {
		t.Fatalf("the grant of a deleted invite went too: %+v", grants)
	}
}
