package privacy

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/platform/db/dbtest"
)

type erasedCall struct {
	streamer string
	ids      []string
}

type fakeNotifier struct {
	mu    sync.Mutex
	calls []erasedCall
}

func (n *fakeNotifier) ParticipantsErased(_ context.Context, streamerID string, ids []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, erasedCall{streamerID, slices.Clone(ids)})
}

type eraseFixture struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func (f *eraseFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *eraseFixture) int(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *eraseFixture) str(q string, args ...any) string {
	f.t.Helper()
	var s string
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func (f *eraseFixture) streamer(handle string) string {
	id := newID()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	return id
}

func (f *eraseFixture) participant(streamer, source, key, nickname string) string {
	id := newID()
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, $3, $4, $5)`,
		id, streamer, source, key, nickname)
	return id
}

func (f *eraseFixture) text(streamer, participant, msg string) {
	f.exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
		VALUES ($1, $2, $3, $4, now(), now() + interval '12 months')`, newID(), streamer, participant, msg)
}

func (f *eraseFixture) inbox(streamer, participant string) {
	f.exec(`INSERT INTO inbox (id, streamer_id, source, external_id, participant_id, amount, received_at, raw)
		VALUES ($1, $2, 'twitch', $3, $4, 100, now(), '{"user_name": "Zyx_Quokka"}')`, newID(), streamer, newID(), participant)
}

func (f *eraseFixture) request(admin string, scope []string) string {
	id := newID()
	hash := sha256.Sum256([]byte(id))
	f.exec(`INSERT INTO privacy_requests (id, kind, status, status_token_hash, nicknames, scope, decided_by)
		VALUES ($1, 'erasure', 'running', $2, '{Zyx_Quokka}', $3::uuid[], $4)`, id, hash[:], scope, admin)
	return id
}

// The erasure job (m5-design §8.2, V7): names become "Anonymous", typed-name keys are
// rewritten, texts go, inbox raw is nulled, erasure_log gets a row per participant, the
// streamers' pages are queued for a purge, running actors are told, and the request is done.
// Re-running is safe.
func TestErase(t *testing.T) {
	f := &eraseFixture{t: t, pool: dbtest.New(t)}
	ctx := context.Background()
	s1, s2 := f.streamer("erase_one"), f.streamer("erase_two")
	admin := newID()
	f.exec(`INSERT INTO users (id, role) VALUES ($1, 'admin')`, admin)

	tw1 := f.participant(s1, "twitch", "tw-77", "Zyx_Quokka")
	typed := f.participant(s1, "manual", "name:zyx_quokka", "Zyx_Quokka")
	tw2 := f.participant(s2, "twitch", "tw-77", "zyx_quokka")
	other := f.participant(s1, "twitch", "tw-88", "Someone")
	for _, p := range []string{tw1, tw1, typed, tw2, other} {
		f.text(map[string]string{tw1: s1, typed: s1, tw2: s2, other: s1}[p], p, "hello there")
	}
	f.inbox(s1, tw1)
	f.inbox(s1, other)
	// A nickname report naming the erased name at s1, and one at a streamer out of scope.
	s3 := f.streamer("erase_three")
	f.exec(`INSERT INTO reports (id, streamer_id, target_kind, target_text, category) VALUES ($1, $2, 'nickname', 'ZYX_QUOKKA', 'offensive')`, newID(), s1)
	f.exec(`INSERT INTO reports (id, streamer_id, target_kind, target_text, category) VALUES ($1, $2, 'nickname', 'Zyx_Quokka', 'offensive')`, newID(), s3)

	n := &fakeNotifier{}
	e := NewEraser(EraserOptions{Pool: f.pool, Logger: slog.New(slog.DiscardHandler), Notify: n, Batch: 2})
	req := f.request(admin, []string{tw1, typed, tw2})
	res, err := e.Erase(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res != (EraseResult{Participants: 3, Renamed: 3, Messages: 4}) {
		t.Errorf("result %+v", res)
	}
	if got := f.int(`SELECT count(*) FROM participants WHERE nickname = 'Anonymous' AND erased_at IS NOT NULL`); got != 3 {
		t.Errorf("anonymous participants = %d", got)
	}
	if got := f.str(`SELECT source_user_key FROM participants WHERE id = $1`, typed); got != "erased:"+typed {
		t.Errorf("typed key = %q", got)
	}
	if got := f.str(`SELECT source_user_key FROM participants WHERE id = $1`, tw1); got != "tw-77" {
		t.Errorf("twitch key = %q (kept: later bids stay Anonymous)", got)
	}
	if got := f.int(`SELECT count(*) FROM bid_texts`); got != 1 {
		t.Errorf("texts left = %d, want only the other participant's", got)
	}
	if got := f.int(`SELECT count(*) FROM inbox WHERE raw IS NULL`); got != 1 {
		t.Errorf("raw nulled = %d", got)
	}
	if got := f.int(`SELECT count(*) FROM reports WHERE target_text = 'Anonymous'`); got != 1 {
		t.Errorf("reports renamed = %d, want the in-scope one only", got)
	}
	if got := f.int(`SELECT count(*) FROM erasure_log WHERE request_id = $1 AND executed_by = $2`, req, admin); got != 3 {
		t.Errorf("erasure_log rows = %d", got)
	}
	if got := f.int(`SELECT messages_deleted FROM erasure_log WHERE participant_id = $1`, tw1); got != 2 {
		t.Errorf("tw1 messages_deleted = %d", got)
	}
	if got := f.int(`SELECT count(*) FROM cdn_purges WHERE tag IN ('s:erase_one', 's:erase_two')`); got != 2 {
		t.Errorf("purge tags = %d", got)
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req); got != "done" {
		t.Errorf("status %q", got)
	}
	// Batch 2: [tw1 typed] then [tw2]; one call per streamer per batch.
	want := []erasedCall{{s1, []string{tw1, typed}}, {s2, []string{tw2}}}
	if len(n.calls) != len(want) {
		t.Fatalf("notifier calls %+v", n.calls)
	}
	for i, c := range n.calls {
		slices.Sort(c.ids)
		w := want[i]
		slices.Sort(w.ids)
		if c.streamer != w.streamer || !slices.Equal(c.ids, w.ids) {
			t.Errorf("call %d = %+v, want %+v", i, c, w)
		}
	}

	// A done request is left alone; set running again it re-runs without renaming.
	if res, err := e.Erase(ctx, req); err != nil || res != (EraseResult{}) {
		t.Errorf("done request: %+v %v", res, err)
	}
	f.text(s1, tw1, "late text")
	f.exec(`UPDATE privacy_requests SET status = 'running', closed_at = NULL WHERE id = $1`, req)
	res, err = e.Erase(ctx, req)
	if err != nil || res != (EraseResult{Participants: 3, Renamed: 0, Messages: 1}) {
		t.Errorf("re-run: %+v %v", res, err)
	}
	if got := f.int(`SELECT count(*) FROM erasure_log WHERE request_id = $1`, req); got != 6 {
		t.Errorf("erasure_log rows after re-run = %d", got)
	}

	// Unknown and missing requests are no-ops.
	if res, err := e.Erase(ctx, newID()); err != nil || res != (EraseResult{}) {
		t.Errorf("unknown request: %+v %v", res, err)
	}
	gone := f.participant(s1, "twitch", "tw-99", "Gone")
	f.exec(`DELETE FROM participants WHERE id = $1`, gone)
	req2 := f.request(admin, []string{gone})
	if res, err := e.Erase(ctx, req2); err != nil || res != (EraseResult{}) {
		t.Errorf("gone participant: %+v %v", res, err)
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req2); got != "done" {
		t.Errorf("gone participant request status %q", got)
	}
}

// The worker turns the request failed after its last attempt, not before.
func TestEraseWorkerFailure(t *testing.T) {
	f := &eraseFixture{t: t, pool: dbtest.New(t)}
	s := f.streamer("erase_fail")
	p := f.participant(s, "twitch", "1", "x")
	req := f.request(s, []string{p})
	w := &eraseWorker{eraser: NewEraser(EraserOptions{Pool: f.pool, Logger: slog.New(slog.DiscardHandler)})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // every query fails
	job := func(attempt int) *river.Job[EraseArgs] {
		return &river.Job[EraseArgs]{JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: EraseMaxAttempts},
			Args: EraseArgs{RequestID: req}}
	}
	if err := w.Work(ctx, job(1)); err == nil {
		t.Fatal("want an error")
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req); got != "running" {
		t.Errorf("after attempt 1: %q", got)
	}
	if err := w.Work(ctx, job(EraseMaxAttempts)); err == nil {
		t.Fatal("want an error")
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req); got != "failed" {
		t.Errorf("after the last attempt: %q", got)
	}
}

type failingExporter struct{ err error }

func (f failingExporter) Export(context.Context, ErasureRecord) error { return f.err }

// Completed erasures are exported to an independent NDJSON log (participant IDs + timestamps
// only, never nicknames) so a database restore can replay them before serving traffic.
func TestEraseExportAndRestoreReplay(t *testing.T) {
	f := &eraseFixture{t: t, pool: dbtest.New(t)}
	ctx := context.Background()
	s1 := f.streamer("replay_one")
	admin := newID()
	f.exec(`INSERT INTO users (id, role) VALUES ($1, 'admin')`, admin)

	p1 := f.participant(s1, "twitch", "tw-77", "Secret_Viewer_Name")
	p2 := f.participant(s1, "manual", "name:secret_viewer_name", "Secret_Viewer_Name")
	f.text(s1, p1, "private text")
	req := f.request(admin, []string{p1, p2})

	// If durable export fails, Erase returns an error and leaves the request running for retry.
	failEraser := NewEraser(EraserOptions{
		Pool: f.pool, Logger: slog.New(slog.DiscardHandler),
		Exporter: failingExporter{err: errors.New("disk full")},
	})
	if _, err := failEraser.Erase(ctx, req); err == nil {
		t.Fatal("expected error when exporter fails")
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req); got != "running" {
		t.Fatalf("status after failed export = %q, want running", got)
	}

	// Succeeding export writes participant IDs and timestamps only (never nicknames).
	logPath := filepath.Join(t.TempDir(), "erasures.ndjson")
	e := NewEraser(EraserOptions{
		Pool: f.pool, Logger: slog.New(slog.DiscardHandler),
		Exporter: NewFileErasureExporter(logPath),
	})
	if _, err := e.Erase(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := f.str(`SELECT status FROM privacy_requests WHERE id = $1`, req); got != "done" {
		t.Fatalf("status = %q, want done", got)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, p1) || !strings.Contains(content, p2) {
		t.Fatalf("erasure log missing participant ids: %s", content)
	}
	if strings.Contains(strings.ToLower(content), "secret_viewer") {
		t.Fatalf("erasure log must never contain nicknames: %s", content)
	}

	// Simulate a PITR/backup restore to before the erasure: old nicknames and texts reappear
	// and erasure_log / privacy_requests no longer have the erasure.
	f.exec(`UPDATE participants SET nickname = 'Secret_Viewer_Name', erased_at = NULL WHERE id = ANY($1::uuid[])`, []string{p1, p2})
	f.exec(`UPDATE participants SET source_user_key = 'name:secret_viewer_name' WHERE id = $1`, p2)
	f.text(s1, p1, "restored text")
	f.exec(`DELETE FROM erasure_log`)

	replayed, err := e.ReplayFile(ctx, logPath)
	if err != nil {
		t.Fatal(err)
	}
	if replayed != (EraseResult{Participants: 2, Renamed: 2, Messages: 1}) {
		t.Fatalf("replay result = %+v", replayed)
	}
	if got := f.int(`SELECT count(*) FROM participants WHERE nickname = 'Anonymous' AND erased_at IS NOT NULL`); got != 2 {
		t.Fatalf("re-erased participants = %d, want 2", got)
	}
	if got := f.int(`SELECT count(*) FROM bid_texts`); got != 0 {
		t.Fatalf("bid_texts after replay = %d, want 0", got)
	}
	if got := f.int(`SELECT count(*) FROM erasure_log WHERE request_id IS NULL`); got != 2 {
		t.Fatalf("erasure_log replay rows = %d, want 2", got)
	}
}

// A requester who proved who they are with Twitch has a login row with their name. It goes too,
// unless the account is in use as a streamer, moderator or admin.
func TestEraseLoginName(t *testing.T) {
	f := &eraseFixture{t: t, pool: dbtest.New(t)}
	ctx := context.Background()
	s := f.streamer("login_names")
	admin := newID()
	f.exec(`INSERT INTO users (id, role) VALUES ($1, 'admin')`, admin)
	viewer, mod := newID(), newID()
	f.exec(`INSERT INTO users (id) VALUES ($1), ($2)`, viewer, mod)
	f.exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status)
		VALUES ($1, $2, $3, 'invite', 'helper', 1, 'active')`, newID(), s, mod)
	logPath := filepath.Join(t.TempDir(), "erasures.ndjson")
	e := NewEraser(EraserOptions{Pool: f.pool, Logger: slog.New(slog.DiscardHandler), Exporter: NewFileErasureExporter(logPath)})
	login := func(user string) string {
		return f.str(`SELECT display_name FROM user_logins WHERE user_id = $1`, user)
	}
	for _, c := range []struct{ user, twitch, want string }{
		{viewer, "tw-1", "Anonymous"}, {s, "tw-2", "Name_tw-2"}, {mod, "tw-3", "Name_tw-3"}, {admin, "tw-4", "Name_tw-4"},
	} {
		f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`,
			c.twitch, c.user, "Name_"+c.twitch)
		req := f.request(admin, []string{f.participant(s, "twitch", c.twitch, "Name_"+c.twitch)})
		f.exec(`UPDATE privacy_requests SET twitch_user_id = $2 WHERE id = $1`, req, c.twitch)
		if _, err := e.Erase(ctx, req); err != nil {
			t.Fatal(err)
		}
		if got := login(c.user); got != c.want {
			t.Errorf("%s: login name %q, want %q", c.twitch, got, c.want)
		}
	}

	// The record outside the database names the account by id only, and a replay after a
	// restore removes the name again.
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), viewer) || strings.Contains(string(raw), "Name_") {
		t.Fatalf("erasure record: %s", raw)
	}
	f.exec(`UPDATE user_logins SET display_name = 'Name_' || provider_user_id`)
	if _, err := e.ReplayFile(ctx, logPath); err != nil {
		t.Fatal(err)
	}
	if got := login(viewer); got != "Anonymous" {
		t.Errorf("after the replay: %q", got)
	}
	if got := login(s); got != "Name_tw-2" {
		t.Errorf("streamer after the replay: %q", got)
	}
}
