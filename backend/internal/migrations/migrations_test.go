package migrations_test

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/db/dbtest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestMigrationsApplyRollBackAndReapply(t *testing.T) {
	pool := dbtest.New(t) // already migrated up
	ctx := context.Background()

	st, err := migrations.List(ctx, pool, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) < 2 {
		t.Fatalf("got %d migrations, want at least 2", len(st))
	}
	for _, s := range st {
		if !s.Applied {
			t.Errorf("migration %d (%s) not applied", s.Version, s.Name)
		}
	}

	if err := migrations.DownTo(ctx, pool, quiet, 0); err != nil {
		t.Fatalf("roll back everything: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('users','sessions','participants')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d application tables left after rolling back", n)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	// Idempotent: a second Up is a no-op.
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("second Up: %v", err)
	}
}

func TestSchemaConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"Upper", "ab", "has-dash", "waytoolonghandle_abcdefghijk"} {
		if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, user, bad); err == nil {
			t.Errorf("handle %q accepted", bad)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'good_handle')`, user); err != nil {
		t.Fatalf("valid handle rejected: %v", err)
	}
	other := uuid.Must(uuid.NewV7())
	_, _ = pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, other)
	_, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'good_handle')`, other)
	if !db.IsUniqueViolation(err, "streamers_handle_key") {
		t.Errorf("duplicate handle: err = %v, want unique violation on streamers_handle_key", err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role) VALUES ($1, 'root')`, uuid.Must(uuid.NewV7())); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('\x00', $1, now())`, user); err == nil {
		t.Error("session hash of the wrong length accepted")
	}

	var emailColumns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND column_name ILIKE '%mail%'`).Scan(&emailColumns); err != nil {
		t.Fatal(err)
	}
	if emailColumns != 0 {
		t.Errorf("schema has %d email-like columns; no emails may be stored (ADR-0011)", emailColumns)
	}
}

func TestAuctionSchemaConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'streamer_one')`, user); err != nil {
		t.Fatal(err)
	}
	insert := func(name, typ string) error {
		_, err := pool.Exec(ctx, `INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, $3, $4, now())`,
			uuid.Must(uuid.NewV7()), user, name, typ)
		return err
	}
	for _, bad := range [][2]string{{"", "games"}, {"x", "boardgames"}, {"x", "custom:Upper"}, {"x", "custom:"}} {
		if err := insert(bad[0], bad[1]); err == nil {
			t.Errorf("auction name=%q type=%q accepted", bad[0], bad[1])
		}
	}
	if err := insert("Friday", "custom:board-games"); err != nil {
		t.Fatalf("valid auction rejected: %v", err)
	}
	// One live auction per streamer (M1-12).
	if err := insert("Second", "games"); !db.IsUniqueViolation(err, "auctions_one_live_per_streamer") {
		t.Fatalf("second live auction: err = %v, want unique violation", err)
	}
	// Ending needs ended_at, end_method and final_seq together.
	if _, err := pool.Exec(ctx, `UPDATE auctions SET status = 'ended' WHERE streamer_id = $1`, user); err == nil {
		t.Error("ended auction without ended_at accepted")
	}
	if _, err := pool.Exec(ctx, `UPDATE auctions SET status = 'ended', ended_at = now(), end_method = 'none', final_seq = 1 WHERE streamer_id = $1`, user); err != nil {
		t.Fatalf("end auction: %v", err)
	}
	if err := insert("Next", "games"); err != nil {
		t.Fatalf("live auction after the first ended: %v", err)
	}

	// Saves: named names unique per streamer, case-insensitive; one autosave slot.
	save := func(kind, name string) error {
		_, err := pool.Exec(ctx, `INSERT INTO saves (id, streamer_id, kind, name, lots, lot_count, total) VALUES ($1, $2, $3, $4, '[]', 0, 0)`,
			uuid.Must(uuid.NewV7()), user, kind, name)
		return err
	}
	if err := save("named", "Friday"); err != nil {
		t.Fatal(err)
	}
	if err := save("named", "FRIDAY"); !db.IsUniqueViolation(err, "saves_named_name_key") {
		t.Errorf("duplicate save name: err = %v", err)
	}
	if err := save("autosave", "Autosave"); err != nil {
		t.Fatal(err)
	}
	if err := save("autosave", "Autosave 2"); !db.IsUniqueViolation(err, "saves_slot_key") {
		t.Errorf("second autosave slot: err = %v", err)
	}
	if err := save("other", "x"); err == nil {
		t.Error("unknown save kind accepted")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO auction_leases (auction_id, owner_instance, epoch, acquired_at, expires_at)
		SELECT id, 'i', 0, now(), now() FROM auctions LIMIT 1`); err == nil {
		t.Error("lease epoch 0 accepted")
	}
}

// Concurrent starts (several api instances with MIGRATE_ON_START) apply goose and River
// migrations one at a time under the advisory lock, and all succeed.
func TestConcurrentUp(t *testing.T) {
	url := dbtest.NewEmptyURL(t)
	ctx := context.Background()
	const n = 4
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = migrations.UpWithOwnPool(ctx, url, "auc-test-concurrent", quiet) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("Up %d: %v", i, err)
		}
	}

	pool, err := db.Open(ctx, url, db.Options{MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st, err := migrations.List(ctx, pool, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st {
		if !s.Applied {
			t.Errorf("migration %d not applied", s.Version)
		}
	}
	var riverTables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'river_job'`).Scan(&riverTables); err != nil || riverTables != 1 {
		t.Fatalf("river_job tables = %d (err %v), want 1", riverTables, err)
	}
	var locks int
	// pg_locks is cluster-wide: count only this test database, other packages run in parallel.
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&locks); err != nil || locks != 0 {
		t.Errorf("%d advisory locks still held (err %v)", locks, err)
	}
}

func TestIntegrityConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }

	userA, userB := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, u := range []uuid.UUID{userA, userB} {
		if err := exec(`INSERT INTO users (id) VALUES ($1)`, u); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range [][2]string{{"twitch", ""}, {"", "123"}} {
		if err := exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ($1, $2, $3, 'x')`, bad[0], bad[1], userA); err == nil {
			t.Errorf("login %q/%q accepted", bad[0], bad[1])
		}
	}

	if err := exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'streamer_a'), ($2, 'streamer_b')`, userA, userB); err != nil {
		t.Fatal(err)
	}
	partA := uuid.Must(uuid.NewV7())
	if err := exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'manual', 'name:x', 'x')`, partA, userA); err != nil {
		t.Fatal(err)
	}
	bid := `INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at) VALUES ($1, $2, $3, 'hi', now(), now() + interval '1 day')`
	if err := exec(bid, uuid.Must(uuid.NewV7()), userA, partA); err != nil {
		t.Fatalf("same-streamer bid text rejected: %v", err)
	}
	if err := exec(bid, uuid.Must(uuid.NewV7()), userB, partA); err == nil {
		t.Error("a bid text of streamer B referencing streamer A's participant was accepted")
	}
}

// TestAuctionsMigrationRunsAfterIntegrity: a database migrated on main has 00004 but not
// 00003; Up must still apply 00003, and 00004's participant FK must not block it.
func TestAuctionsMigrationRunsAfterIntegrity(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	if err := migrations.DownTo(ctx, pool, quiet, 2); err != nil {
		t.Fatal(err)
	}
	if err := migrations.ApplyVersionForTest(ctx, pool, 4, true); err != nil {
		t.Fatalf("apply 00004 alone: %v", err)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("Up with 00003 missing below 00004: %v", err)
	}
	st, err := migrations.List(ctx, pool, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st {
		if !s.Applied {
			t.Errorf("migration %d not applied", s.Version)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'bid_texts' AND column_name = 'auction_id'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("bid_texts.auction_id missing after the out-of-order Up (%v)", err)
	}
}

// TestWheelSchema (m2-design §3): auctions may end by the wheel with the chance columns, the
// own wheel list is one row per streamer with a bounded item count, and rolling 00005 back
// is refused while a wheel ending exists (it would lose the method).
func TestWheelSchema(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	user := uuid.Must(uuid.NewV7())
	if err := exec(`INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'wheel_streamer')`, user); err != nil {
		t.Fatal(err)
	}

	list := `INSERT INTO wheel_lists (streamer_id, version, items, item_count, expires_at) VALUES ($1, $2, '[]', $3, now() + interval '30 days')`
	if err := exec(list, user, 0, 0); err == nil {
		t.Error("wheel list version 0 accepted")
	}
	if err := exec(list, user, 1, 2001); err == nil {
		t.Error("wheel list with 2001 items accepted")
	}
	if err := exec(list, user, 1, 2000); err != nil {
		t.Fatalf("valid wheel list rejected: %v", err)
	}
	if err := exec(list, user, 1, 0); !db.IsUniqueViolation(err, "wheel_lists_pkey") {
		t.Errorf("second wheel list: err = %v, want unique violation", err)
	}

	id := uuid.Must(uuid.NewV7())
	if err := exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Spin', 'games', now())`, id, user); err != nil {
		t.Fatal(err)
	}
	if err := exec(`UPDATE auctions SET status = 'ended', ended_at = now(), end_method = 'dice', final_seq = 1 WHERE id = $1`, id); err == nil {
		t.Error("unknown end method accepted")
	}
	if err := exec(`UPDATE auctions SET status = 'ended', ended_at = now(), end_method = 'wheel', final_seq = 3,
		winner_lot_id = $2, winner_effective = 300, winner_pool = 1000, winner_at_or_below = 400, winner_spin_seq = 2 WHERE id = $1`,
		id, uuid.Must(uuid.NewV7())); err != nil {
		t.Fatalf("wheel ending rejected: %v", err)
	}
	if err := migrations.DownTo(ctx, pool, quiet, 4); err == nil {
		t.Fatal("rolling back 00005 with a wheel ending succeeded")
	}
	// 00006 was rolled back on the way; 00005's down failed and is still applied.
	if err := exec(`UPDATE auctions SET end_method = 'none', winner_lot_id = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := migrations.DownTo(ctx, pool, quiet, 4); err != nil {
		t.Fatalf("roll back 00005: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'wheel_lists'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("wheel_lists after rollback: %d (err %v)", n, err)
	}
}

// M1 review L9, L10 (00006): bid messages stay within the streamer's auctions; live rows
// carry no result; a winner method names its lot; saves counts are not negative.
func TestReviewIntegrityConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	alice, bob := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for i, u := range []uuid.UUID{alice, bob} {
		if err := exec(`INSERT INTO users (id) VALUES ($1)`, u); err != nil {
			t.Fatal(err)
		}
		if err := exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, u, []string{"alice_s", "bob_s"}[i]); err != nil {
			t.Fatal(err)
		}
	}
	bobsAuction, part := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if err := exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Bob', 'games', now())`, bobsAuction, bob); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'manual', 'name:x', 'x')`, part, alice); err != nil {
		t.Fatal(err)
	}
	text := `INSERT INTO bid_texts (bid_id, streamer_id, auction_id, participant_id, message, received_at, expires_at)
		VALUES ($1, $2, $3, $4, 'hi', now(), now() + interval '1 day')`
	if err := exec(text, uuid.Must(uuid.NewV7()), alice, bobsAuction, part); err == nil {
		t.Error("a message of alice's participant was filed under bob's auction")
	}
	if err := exec(text, uuid.Must(uuid.NewV7()), alice, nil, part); err != nil {
		t.Errorf("a message without an auction (M3 inbox) was refused: %v", err)
	}

	// Live rows carry no result.
	if err := exec(`UPDATE auctions SET lot_count = 3 WHERE id = $1`, bobsAuction); err == nil {
		t.Error("a live auction with a lot count accepted")
	}
	if err := exec(`UPDATE auctions SET winner_lot_id = $2 WHERE id = $1`, bobsAuction, uuid.Must(uuid.NewV7())); err == nil {
		t.Error("a live auction with a winner accepted")
	}
	// A winner method names its lot; 'none' names none.
	end := `UPDATE auctions SET status = 'ended', ended_at = now(), final_seq = 2, end_method = $2, winner_lot_id = $3 WHERE id = $1`
	if err := exec(end, bobsAuction, "topBid", nil); err == nil {
		t.Error("topBid ending without a winner lot accepted")
	}
	if err := exec(end, bobsAuction, "none", uuid.Must(uuid.NewV7())); err == nil {
		t.Error("'none' ending with a winner lot accepted")
	}
	if err := exec(end, bobsAuction, "topBid", uuid.Must(uuid.NewV7())); err != nil {
		t.Errorf("valid topBid ending refused: %v", err)
	}
	// Deleting the auction deletes its messages (composite key, still cascading).
	bobsPart := uuid.Must(uuid.NewV7())
	if err := exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'manual', 'name:y', 'y')`, bobsPart, bob); err != nil {
		t.Fatal(err)
	}
	if err := exec(text, uuid.Must(uuid.NewV7()), bob, bobsAuction, bobsPart); err != nil {
		t.Fatal(err)
	}
	if err := exec(`DELETE FROM auctions WHERE id = $1`, bobsAuction); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM bid_texts WHERE streamer_id = $1`, bob).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d messages left after the auction was deleted (err %v)", n, err)
	}

	save := `INSERT INTO saves (id, streamer_id, kind, name, lots, lot_count, total) VALUES ($1, $2, 'named', $3, '[]', $4, $5)`
	if err := exec(save, uuid.Must(uuid.NewV7()), alice, "neg count", -1, 0); err == nil {
		t.Error("negative lot_count accepted")
	}
	if err := exec(save, uuid.Must(uuid.NewV7()), alice, "neg total", 0, -5); err == nil {
		t.Error("negative total accepted")
	}
}

// M1 review fix-review: 00006 adds its constraints NOT VALID (short locks) and 00008
// validates them, so after Up every one of them is validated.
func TestReviewConstraintsAreValidated(t *testing.T) {
	pool := dbtest.New(t)
	rows, err := pool.Query(context.Background(), `SELECT conname, convalidated FROM pg_constraint WHERE conname = ANY($1)`,
		[]string{"bid_texts_auction_same_streamer_fkey", "auctions_live_no_result", "auctions_winner_lot", "saves_counts_nonnegative", "auctions_streamer_id_id_key"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		var ok bool
		if err := rows.Scan(&name, &ok); err != nil {
			t.Fatal(err)
		}
		got[name] = ok
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("constraints found: %v", got)
	}
	for name, ok := range got {
		if !ok {
			t.Errorf("%s is not validated", name)
		}
	}
}

// M3 review test gap and L8: the inbox constraints of 00009, with the duplicate single-column
// connection key dropped by 00010.
func TestInboxSchema(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	alice, bob := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	conns := map[uuid.UUID]uuid.UUID{}
	parts := map[uuid.UUID]uuid.UUID{}
	for i, u := range []uuid.UUID{alice, bob} {
		name := []string{"alice_inbox", "bob_inbox"}[i]
		conns[u], parts[u] = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO users (id) VALUES ($1)`, []any{u}},
			{`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, []any{u, name}},
			{`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
				VALUES ($1, $2, 'twitch', $3, $3, 'active', '{}')`, []any{conns[u], u, name}},
			{`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', 'tw:1', 'v')`, []any{parts[u], u}},
		} {
			if err := exec(q.sql, q.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert := func(streamer, conn uuid.UUID, ext string, amount int64) error {
		return exec(`INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount, received_at)
			VALUES ($1, $2, $3, 'twitch', $4, $5, $6, now())`, uuid.Must(uuid.NewV7()), streamer, conn, ext, parts[streamer], amount)
	}
	if err := insert(alice, conns[alice], strings.Repeat("é", 128), 1); err != nil {
		t.Errorf("128-character external id refused: %v", err)
	}
	for name, err := range map[string]error{
		"129-character external id": insert(alice, conns[alice], strings.Repeat("x", 129), 1),
		"empty external id":         insert(alice, conns[alice], "", 1),
		"amount 0":                  insert(alice, conns[alice], "a0", 0),
		"amount over 1e9":           insert(alice, conns[alice], "a1", 1_000_000_001),
		"another streamer's conn":   insert(alice, conns[bob], "a2", 1),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := insert(alice, conns[alice], "dup", 1); err != nil {
		t.Fatal(err)
	}
	if err := insert(alice, conns[alice], "dup", 1); !db.IsUniqueViolation(err, "inbox_external_key") {
		t.Errorf("duplicate external id: %v", err)
	}
	if err := exec(`UPDATE inbox SET state = 'delivered' WHERE external_id = 'dup'`); err == nil {
		t.Error("delivered without a consumed seq accepted")
	}
	if err := exec(`UPDATE inbox SET state = 'dropped' WHERE external_id = 'dup'`); err == nil {
		t.Error("dropped without a reason accepted")
	}
	if err := exec(`UPDATE inbox SET status_wanted = 'unfulfilled' WHERE external_id = 'dup'`); err == nil {
		t.Error("status_wanted unfulfilled accepted")
	}
	// Deleting the connection keeps the payments and forgets the connection (one key now).
	if err := exec(`DELETE FROM integration_connections WHERE id = $1`, conns[alice]); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM inbox WHERE streamer_id = $1 AND connection_id IS NULL`, alice).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d of alice's rows without a connection after the disconnect (err %v), want 2", n, err)
	}
	var fkeys []string
	rows, err := pool.Query(ctx, `SELECT conname FROM pg_constraint WHERE conrelid = 'inbox'::regclass AND contype = 'f' ORDER BY conname`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		fkeys = append(fkeys, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fkeys, "inbox_connection_id_fkey") || !slices.Contains(fkeys, "inbox_connection_same_streamer_fkey") {
		t.Fatalf("inbox foreign keys = %v", fkeys)
	}
}

// M4 (00011, m4-design §5): grants are streamer ↔ user or a pending Twitch import, never of
// oneself; invites hold a 32-byte hash and end once; auction_events gains cmd_seq.
func TestModeratorSchema(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	streamer, mod := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, u := range []uuid.UUID{streamer, mod} {
		if err := exec(`INSERT INTO users (id) VALUES ($1)`, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'mod_schema')`, streamer); err != nil {
		t.Fatal(err)
	}
	grant := func(user any, twitch any, name any, status string, expires any) error {
		return exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, twitch_user_id, pending_name, source, preset, permissions, status, expires_at)
			VALUES ($1, $2, $3, $4, $5, 'twitch', 'helper', 7, $6, $7)`, uuid.Must(uuid.NewV7()), streamer, user, twitch, name, status, expires)
	}
	in := time.Now().Add(time.Hour)
	for name, err := range map[string]error{
		"a grant of oneself":        grant(streamer, nil, nil, "active", nil),
		"pending with a user":       grant(mod, "100", "x", "pending", in),
		"active without a user":     grant(nil, "100", "x", "active", nil),
		"pending without twitch id": grant(nil, nil, "x", "pending", in),
		"pending without expiry":    grant(nil, "100", "x", "pending", nil),
		"non-numeric twitch id":     grant(nil, "abc", "x", "pending", in),
		"65-character pending name": grant(nil, "100", strings.Repeat("я", 65), "pending", in),
		"unknown status":            grant(mod, nil, nil, "suspended", nil),
		"negative permissions":      exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status) VALUES ($1, $2, $3, 'invite', 'helper', -1, 'active')`, uuid.Must(uuid.NewV7()), streamer, mod),
		"unknown preset":            exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status) VALUES ($1, $2, $3, 'invite', 'owner', 1, 'active')`, uuid.Must(uuid.NewV7()), streamer, mod),
		"unknown source":            exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status) VALUES ($1, $2, $3, 'email', 'helper', 1, 'active')`, uuid.Must(uuid.NewV7()), streamer, mod),
		"grant of a non-streamer":   exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status) VALUES ($1, $2, $3, 'invite', 'helper', 1, 'active')`, uuid.Must(uuid.NewV7()), mod, streamer),
		"version 0":                 exec(`INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status, version) VALUES ($1, $2, $3, 'invite', 'helper', 1, 'active', 0)`, uuid.Must(uuid.NewV7()), streamer, mod),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := grant(mod, "100", nil, "active", nil); err != nil {
		t.Fatalf("active grant refused: %v", err)
	}
	if err := grant(mod, "101", nil, "active", nil); !db.IsUniqueViolation(err, "moderator_grants_user_key") {
		t.Errorf("second grant of the same user: %v", err)
	}
	if err := grant(nil, "200", strings.Repeat("я", 64), "pending", in); err != nil {
		t.Fatalf("pending grant refused: %v", err)
	}
	if err := grant(nil, "200", "x", "pending", in); !db.IsUniqueViolation(err, "moderator_grants_twitch_key") {
		t.Errorf("second pending grant of the same Twitch id: %v", err)
	}

	invite := func(hash []byte, used, revoked any) error {
		return exec(`INSERT INTO moderator_invites (id, streamer_id, token_hash, preset, permissions, expires_at, used_at, used_by, revoked_at)
			VALUES ($1, $2, $3, 'cohost', 1, now() + interval '1 day', $4, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE $5::uuid END, $6)`,
			uuid.Must(uuid.NewV7()), streamer, hash, used, mod, revoked)
	}
	hash := make([]byte, 32)
	if err := invite(hash[:31], nil, nil); err == nil {
		t.Error("31-byte token hash accepted")
	}
	if err := invite(hash, time.Now(), time.Now()); err == nil {
		t.Error("invite both used and revoked accepted")
	}
	if err := invite(hash, time.Now(), nil); err != nil {
		t.Fatalf("used invite refused: %v", err)
	}
	if err := invite(hash, nil, nil); !db.IsUniqueViolation(err, "moderator_invites_token_key") {
		t.Errorf("duplicate token hash: %v", err)
	}

	// Deleting the moderator's account deletes the grant and keeps the used invite.
	if err := exec(`DELETE FROM users WHERE id = $1`, mod); err != nil {
		t.Fatal(err)
	}
	var grants, invites int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM moderator_grants WHERE user_id IS NOT NULL), (SELECT count(*) FROM moderator_invites WHERE used_by IS NULL)`).Scan(&grants, &invites); err != nil {
		t.Fatal(err)
	}
	if grants != 0 || invites != 1 {
		t.Errorf("after deleting the moderator: %d active grants, %d invites without used_by; want 0, 1", grants, invites)
	}

	var cmdSeq int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'auction_events' AND column_name = 'cmd_seq' AND is_nullable = 'YES'`).Scan(&cmdSeq); err != nil || cmdSeq != 1 {
		t.Fatalf("auction_events.cmd_seq: %d (err %v)", cmdSeq, err)
	}
	// 00011 rolls back alone and re-applies.
	if err := migrations.DownTo(ctx, pool, quiet, 10); err != nil {
		t.Fatalf("roll back 00011: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'moderator_%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("moderator tables after rollback: %d (err %v)", n, err)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("re-apply 00011: %v", err)
	}
}
