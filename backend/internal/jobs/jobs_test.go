package jobs

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"auc/backend/internal/auth"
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

// M3 review M4: the inbox and twitch queues are sized from the pool too.
func TestM3QueuesFollowThePool(t *testing.T) {
	for pool, want := range map[int32][2]int{1: {2, 1}, 10: {5, 2}, 20: {10, 4}, 40: {20, 4}, 200: {20, 4}} {
		if got := [2]int{inboxWorkers(pool), twitchWorkers(pool)}; got != want {
			t.Errorf("pool %d: inbox, twitch = %v, want %v", pool, got, want)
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

// M1 review L8: the periodic jobs are unique per period, so a restart (RunOnStart) or a
// second replica does not queue a duplicate.
func TestPeriodicJobsAreUnique(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	c, err := NewWorkerClient(Deps{Pool: pool, Logger: logger, WheelStore: wheel.NewStore(pool, wheel.Options{})})
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []river.JobArgs{SessionCleanupArgs{}, WheelExpireArgs{}} {
		first, err := c.Insert(ctx, args, nil)
		if err != nil || first.UniqueSkippedAsDuplicate {
			t.Fatalf("%s first insert: %+v, %v", args.Kind(), first, err)
		}
		second, err := c.Insert(ctx, args, nil)
		if err != nil || !second.UniqueSkippedAsDuplicate || second.Job.ID != first.Job.ID {
			t.Fatalf("%s second insert was not deduplicated: %+v, %v", args.Kind(), second, err)
		}
	}
}

// Missing test of the M1 review: the worker client really runs the session cleanup.
func TestWorkerRunsSessionCleanup(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{
		`INSERT INTO users (id) VALUES ($1)`,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (sha256($1::text::bytea), $1::uuid, now() - interval '1 hour')`,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (sha256(('live' || $1::text)::bytea), $1::uuid, now() + interval '1 hour')`,
	} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	c, err := NewWorkerClient(Deps{Pool: pool, Logger: logger, AuthStore: auth.NewStore(pool), WheelStore: wheel.NewStore(pool, wheel.Options{})})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := c.Start(runCtx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := c.Stop(stopCtx); err != nil {
			t.Errorf("stop: %v", err)
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			return // the expired one is gone, the live one stays
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions left; the cleanup (RunOnStart) did not run", n)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type probeArgs struct{ N int }

func (probeArgs) Kind() string { return "test.probe" }

type probeWorker struct {
	river.WorkerDefaults[probeArgs]
	done chan int
}

func (w *probeWorker) Work(_ context.Context, j *river.Job[probeArgs]) error {
	w.done <- j.Args.N
	return nil
}

// M3: a process without the worker role inserts jobs in its own transaction with the
// insert-only client; a worker process runs them, on the M3 queues too, with workers added
// by Register (m3-design §6.3).
func TestInsertOnlyClientAndRegisteredQueues(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	ins, err := NewInsertClient(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, q := range []string{river.QueueDefault, QueueInbox, QueueTwitch, QueueCatalog} {
		if _, err := ins.InsertTx(ctx, tx, probeArgs{N: i}, &river.InsertOpts{Queue: q}); err != nil {
			t.Fatalf("insert into %s: %v", q, err)
		}
	}
	// A rolled-back transaction leaves no job.
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	tx, _ = pool.Begin(ctx)
	if _, err := ins.InsertTx(ctx, tx, probeArgs{N: 99}, nil); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)

	w := &probeWorker{done: make(chan int, 10)}
	c, err := NewWorkerClient(Deps{Pool: pool, Logger: logger, AuthStore: auth.NewStore(pool),
		WheelStore: wheel.NewStore(pool, wheel.Options{}), Inbox: true,
		Register: []func(*river.Workers){func(ws *river.Workers) { river.AddWorker(ws, w) }}})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := c.Start(runCtx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = c.Stop(stopCtx)
	}()
	got := map[int]bool{}
	timeout := time.After(15 * time.Second)
	for len(got) < 4 {
		select {
		case n := <-w.done:
			if n == 99 {
				t.Fatal("the job of a rolled-back transaction ran")
			}
			got[n] = true
		case <-timeout:
			t.Fatalf("ran %v of 4 jobs", got)
		}
	}
}
