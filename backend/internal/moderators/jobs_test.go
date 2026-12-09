package moderators

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
)

func TestCleanupJobDeletesOldInvites(t *testing.T) {
	f := newFixture(t)
	s := f.user("S", "1", "streamer_s")
	f.invite(s, auction.PresetHelper)
	f.advance(31*24*time.Hour + 24*time.Hour) // the first invite expired 31 days ago
	open, _ := f.invite(s, auction.PresetHelper)

	w := &cleanupWorker{store: f.store, logger: slog.Default()}
	if err := w.Work(context.Background(), &river.Job[CleanupArgs]{}); err != nil {
		t.Fatal(err)
	}
	_, left := f.list(s)
	if len(left) != 1 || left[0].ID != open.ID || left[0].State != InviteOpen {
		t.Fatalf("left = %+v", left)
	}
	if k := (CleanupArgs{}).Kind(); k != "moderators.cleanup" {
		t.Fatalf("kind = %q", k)
	}
	if pj := PeriodicJobs(); len(pj) != 1 {
		t.Fatalf("periodic jobs = %d", len(pj))
	}
}
