package jobs

import (
	"context"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/wheel"
)

func TestMaxWorkersLeavesConnectionsForHTTP(t *testing.T) {
	for pool, want := range map[int32]int{1: 1, 2: 1, 4: 1, 10: 4, 20: 9, 100: 10} {
		if got := maxWorkers(pool); got != want {
			t.Errorf("maxWorkers(%d) = %d, want %d", pool, got, want)
		}
	}
}

// The daily wheel.expire job wipes own wheel lists past their expiry and keeps the rest.
func TestWheelExpireDeletesExpiredLists(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	var users []string
	for i, expires := range []string{"now() - interval '1 minute'", "now() + interval '1 day'"} {
		id := uuid.Must(uuid.NewV7()).String()
		users = append(users, id)
		for _, q := range []string{
			`INSERT INTO users (id) VALUES ($1)`,
			`INSERT INTO streamers (user_id, handle) VALUES ($1, 'wheel_job_` + string(rune('a'+i)) + `')`,
			`INSERT INTO wheel_lists (streamer_id, version, items, item_count, expires_at) VALUES ($1, 3, '[{"name":"viewer","amount":1}]', 1, ` + expires + `)`,
		} {
			if _, err := pool.Exec(ctx, q, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	w := &wheelExpireWorker{store: wheel.NewStore(pool, wheel.Options{}), logger: logger}
	if err := w.Work(ctx, &river.Job[WheelExpireArgs]{}); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := pool.Query(ctx, `SELECT streamer_id::text FROM wheel_lists WHERE item_count > 0`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if len(left) != 1 || left[0] != users[1] {
		t.Fatalf("lists with items = %v, want only %s", left, users[1])
	}
	var version int
	var items string
	if err := pool.QueryRow(ctx, `SELECT version, items::text FROM wheel_lists WHERE streamer_id = $1`, users[0]).Scan(&version, &items); err != nil || version != 3 || items != "[]" {
		t.Fatalf("wiped row: version %d items %s (%v); want 3 and []", version, items, err)
	}
	if (WheelExpireArgs{}).Kind() != "wheel.expire" {
		t.Fatal("job kind changed")
	}
	if _, err := NewWorkerClient(Deps{Pool: pool, Logger: logger, WheelStore: wheel.NewStore(pool, wheel.Options{})}); err != nil {
		t.Fatalf("worker client with the wheel job: %v", err)
	}
}
