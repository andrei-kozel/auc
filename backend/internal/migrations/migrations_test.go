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

// 00015 brings rows from before it in line: ended auctions count a split bid once, and nothing
// personal is left of viewers erased earlier.
func TestErasedLeftoversMigration(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	if err := migrations.DownTo(ctx, pool, quiet, 14); err != nil {
		t.Fatal(err)
	}
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	s, erased, kept, projected, waiting, group := id(), id(), id(), id(), id(), id()
	must(`INSERT INTO users (id) VALUES ($1)`, s)
	must(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'leftovers')`, s)
	must(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname, erased_at) VALUES
		($1, $3, 'twitch', '1', 'Anonymous', now()), ($2, $3, 'twitch', '2', 'Kept', NULL)`, erased, kept, s)
	for _, p := range []string{erased, kept} {
		must(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
			VALUES ($1, $2, $3, 'hello', now(), now() + interval '12 months')`, id(), s, p)
		must(`INSERT INTO inbox (id, streamer_id, source, external_id, participant_id, amount, received_at, raw)
			VALUES ($1, $2, 'twitch', $3, $4, 100, now(), '{"user_name": "x"}')`, id(), s, id(), p)
	}
	for auctionID, version := range map[string]any{projected: 1, waiting: nil} {
		must(`INSERT INTO auctions (id, streamer_id, name, type, status, created_at, ended_at, end_method, final_seq, lot_count, bid_count, total, history_version)
			VALUES ($1, $2, 'Old', 'games', 'ended', now(), now(), 'none', 9, 1, 3, 30, $3)`, auctionID, s, version)
	}
	for _, key := range []string{group, group, id()} {
		must(`INSERT INTO history_bids (auction_id, bid_id, streamer_id, lot_id, participant_id, text_key, source, amount, staff, created_at, ended_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'twitch', 10, false, now(), now())`, projected, id(), s, id(), kept, key)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		`SELECT bid_count FROM auctions WHERE history_version IS NOT NULL`:                                              2,
		`SELECT bid_count FROM auctions WHERE history_version IS NULL`:                                                  3,
		`SELECT count(*) FROM bid_texts t JOIN participants p ON p.id = t.participant_id WHERE p.erased_at IS NOT NULL`: 0,
		`SELECT count(*) FROM bid_texts`:                                                                                1,
		`SELECT count(*) FROM inbox WHERE raw IS NOT NULL`:                                                              1,
	} {
		var n int
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d (%v), want %d", q, n, err, want)
		}
	}
}

// M5 (00013, m5-design §2.4): read models cascade with their auction, redactions and reports
// have one shape each, privacy status tokens are SHA-256 hashes, overrides end after they
// start, and admin_audit is append-only except for rows older than two years.
func TestPublicAdminSchema(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error { _, err := pool.Exec(ctx, q, args...); return err }
	must := func(q string, args ...any) {
		t.Helper()
		if err := exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	streamer, admin := id(), id()
	must(`INSERT INTO users (id) VALUES ($1), ($2)`, streamer, admin)
	must(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'm5_schema')`, streamer)
	auctionID, lotID, bidID, pid := id(), id(), id(), id()
	must(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'A', 'games', now())`, auctionID, streamer)
	must(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '42', 'viewer')`, pid, streamer)

	// New columns and their defaults.
	var kind string
	var hidden bool
	must(`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, make([]byte, 32), streamer)
	if err := pool.QueryRow(ctx, `SELECT kind FROM sessions WHERE user_id = $1`, streamer).Scan(&kind); err != nil || kind != "app" {
		t.Fatalf("sessions.kind default = %q (err %v), want app", kind, err)
	}
	if err := pool.QueryRow(ctx, `SELECT public_hidden FROM auctions WHERE id = $1`, auctionID).Scan(&hidden); err != nil || hidden {
		t.Fatalf("auctions.public_hidden default = %v (err %v), want false", hidden, err)
	}
	historyLot := `INSERT INTO history_lots (auction_id, lot_id, streamer_id, ended_at, number, name, type, lot_key, total, effective, place, won, bid_count, bidder_count)
		VALUES ($1, $2, $3, now(), 1, 'x', 'games', $4, 10, 10, $5, true, 1, 1)`
	bad := map[string]error{
		"unknown session kind":           exec(`INSERT INTO sessions (token_hash, user_id, expires_at, kind) VALUES ($1, $2, now(), 'root')`, append(make([]byte, 31), 1), streamer),
		"501-character block reason":     exec(`UPDATE users SET blocked_at = now(), blocked_reason = $2 WHERE id = $1`, admin, strings.Repeat("x", 501)),
		"public settings version 0":      exec(`INSERT INTO public_settings (streamer_id, version) VALUES ($1, 0)`, streamer),
		"participant redaction, no id":   exec(`INSERT INTO public_redactions (id, streamer_id, kind) VALUES ($1, $2, 'participant')`, id(), streamer),
		"lot redaction without a lot":    exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id) VALUES ($1, $2, 'lot', $3)`, id(), streamer, auctionID),
		"redaction, unknown participant": exec(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`, id(), streamer, id()),
		"history lot place 0":            exec(historyLot, auctionID, lotID, streamer, "name:x", 0),
		"history lot key of 301 bytes":   exec(historyLot, auctionID, lotID, streamer, strings.Repeat("k", 301), 1),
		"history of another's auction":   exec(historyLot, auctionID, lotID, admin, "name:x", 1),
		"empty purge tag":                exec(`INSERT INTO cdn_purges (tag) VALUES ('')`),
		"unknown override plan":          exec(`INSERT INTO plan_overrides (id, user_id, kind, plan, reason) VALUES ($1, $2, 'grant', 'enterprise', 'r')`, id(), streamer),
		"override without a reason":      exec(`INSERT INTO plan_overrides (id, user_id, kind, plan, reason) VALUES ($1, $2, 'grant', 'pro', '')`, id(), streamer),
		"override ending before start":   exec(`INSERT INTO plan_overrides (id, user_id, kind, plan, reason, starts_at, expires_at) VALUES ($1, $2, 'trial', 'pro', 'r', now(), now() - interval '1 day')`, id(), streamer),
		"personal-data report category":  exec(`INSERT INTO reports (id, streamer_id, target_kind, category) VALUES ($1, $2, 'lot', 'personal_data')`, id(), streamer),
		"open report with resolved_at":   exec(`INSERT INTO reports (id, streamer_id, target_kind, category, resolved_at) VALUES ($1, $2, 'lot', 'other', now())`, id(), streamer),
		"closed report without time":     exec(`INSERT INTO reports (id, streamer_id, target_kind, category, status) VALUES ($1, $2, 'lot', 'other', 'dismissed')`, id(), streamer),
		"report locale de":               exec(`INSERT INTO reports (id, streamer_id, target_kind, category, locale) VALUES ($1, $2, 'page', 'other', 'de')`, id(), streamer),
		"31-byte privacy token hash":     exec(`INSERT INTO privacy_requests (id, kind, status_token_hash) VALUES ($1, 'erasure', $2)`, id(), make([]byte, 31)),
		"unknown privacy request kind":   exec(`INSERT INTO privacy_requests (id, kind, status_token_hash) VALUES ($1, 'rectify', $2)`, id(), make([]byte, 32)),
	}
	for name, err := range bad {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	// Valid rows, and the public_settings defaults (ADR-0013 §6, PD5-2).
	must(`INSERT INTO public_settings (streamer_id, version) VALUES ($1, 1)`, streamer)
	var private, nicknames, liveTotals, historyTotals, profanity bool
	if err := pool.QueryRow(ctx, `SELECT private, show_nicknames, show_live_totals, show_history_totals, profanity_filter FROM public_settings WHERE streamer_id = $1`, streamer).
		Scan(&private, &nicknames, &liveTotals, &historyTotals, &profanity); err != nil || private || nicknames || !liveTotals || historyTotals || !profanity {
		t.Fatalf("public_settings defaults: private %v, nicknames %v, live totals %v, history totals %v, profanity %v (err %v)",
			private, nicknames, liveTotals, historyTotals, profanity, err)
	}
	must(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`, id(), streamer, pid)
	if err := exec(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`, id(), streamer, pid); !db.IsUniqueViolation(err, "public_redactions_participant_key") {
		t.Errorf("second redaction of a participant: %v", err)
	}
	must(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id, by_admin) VALUES ($1, $2, 'lot', $3, $4, true)`, id(), streamer, auctionID, lotID)
	must(historyLot, auctionID, lotID, streamer, "steam:1030300", 1)
	// Amounts may be negative (manual set-amount correction).
	must(`INSERT INTO history_bids (auction_id, bid_id, streamer_id, lot_id, participant_id, text_key, source, amount, staff, created_at, ended_at)
		VALUES ($1, $2, $3, $4, $5, $2, 'manual', -5, false, now(), now())`, auctionID, bidID, streamer, lotID, pid)
	must(`INSERT INTO history_participants (auction_id, participant_id, streamer_id, ended_at, auction_type, bids, amount, lots, won, staff)
		VALUES ($1, $2, $3, now(), 'games', 1, -5, 1, true, false)`, auctionID, pid, streamer)
	must(`INSERT INTO cdn_purges (tag) VALUES ('s:m5_schema') ON CONFLICT DO NOTHING`)
	must(`INSERT INTO cdn_purges (tag) VALUES ('s:m5_schema') ON CONFLICT DO NOTHING`)
	must(`INSERT INTO plan_overrides (id, user_id, kind, plan, reason, expires_at, created_by) VALUES ($1, $2, 'trial', 'pro', 'QA', now() + interval '14 days', $3)`, id(), streamer, admin)
	must(`INSERT INTO reports (id, streamer_id, target_kind, auction_id, lot_number, category, status, resolution, resolved_at)
		VALUES ($1, $2, 'lot', $3, 1, 'offensive', 'actioned', 'hide_lot_name', now())`, id(), streamer, auctionID)
	reqID := id()
	must(`INSERT INTO privacy_requests (id, kind, status_token_hash, handles, nicknames) VALUES ($1, 'erasure', $2, '{m5_schema}', '{viewer}')`, reqID, make([]byte, 32))
	must(`INSERT INTO erasure_log (id, request_id, participant_id, streamer_id, messages_deleted) VALUES ($1, $2, $3, $4, 0)`, id(), reqID, pid, streamer)

	// admin_audit: inserts only; the retention job may delete rows older than two years.
	var recent, old int64
	if err := pool.QueryRow(ctx, `INSERT INTO admin_audit (admin_id, action, target_kind, target_id) VALUES ($1, 'user.view', 'user', $2) RETURNING id`, admin, streamer.String()).Scan(&recent); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO admin_audit (action, target_kind, at) VALUES ('admin.grant', 'user', now() - interval '2 years 1 day') RETURNING id`).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if err := exec(`UPDATE admin_audit SET reason = 'edited' WHERE id = $1`, recent); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("update of an audit row: %v", err)
	}
	if err := exec(`UPDATE admin_audit SET reason = 'edited' WHERE id = $1`, old); err == nil {
		t.Error("update of an old audit row accepted")
	}
	if err := exec(`DELETE FROM admin_audit WHERE id = $1`, recent); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("delete of a recent audit row: %v", err)
	}
	if err := exec(`DELETE FROM admin_audit WHERE at < now() - interval '2 years'`); err != nil {
		t.Errorf("retention delete: %v", err)
	}
	var auditRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit`).Scan(&auditRows); err != nil || auditRows != 1 {
		t.Errorf("audit rows after retention: %d (err %v), want 1", auditRows, err)
	}

	// Deleting the auction removes its read models and lot redaction; the report and the
	// erasure log stay. Deleting the participant removes its redaction.
	must(`DELETE FROM auctions WHERE id = $1`, auctionID)
	var lots, bids, parts, redactions, reports, erasures int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM history_lots), (SELECT count(*) FROM history_bids), (SELECT count(*) FROM history_participants),
		(SELECT count(*) FROM public_redactions WHERE kind = 'lot'), (SELECT count(*) FROM reports), (SELECT count(*) FROM erasure_log)`).
		Scan(&lots, &bids, &parts, &redactions, &reports, &erasures); err != nil {
		t.Fatal(err)
	}
	if lots+bids+parts+redactions != 0 || reports != 1 || erasures != 1 {
		t.Errorf("after deleting the auction: %d lots, %d bids, %d participants, %d lot redactions, %d reports, %d erasures; want 0 0 0 0 1 1",
			lots, bids, parts, redactions, reports, erasures)
	}
	must(`DELETE FROM participants WHERE id = $1`, pid)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public_redactions`).Scan(&redactions); err != nil || redactions != 0 {
		t.Errorf("redactions after deleting the participant: %d (err %v)", redactions, err)
	}

	// 00013 rolls back alone and re-applies.
	if err := migrations.DownTo(ctx, pool, quiet, 12); err != nil {
		t.Fatalf("roll back 00013: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('public_settings', 'public_redactions',
		'history_lots', 'history_bids', 'history_participants', 'cdn_purges', 'plan_overrides', 'reports', 'privacy_requests', 'erasure_log', 'admin_audit')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("M5 tables after rollback: %d (err %v)", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND (table_name, column_name) IN
		(('users', 'blocked_at'), ('users', 'blocked_reason'), ('sessions', 'kind'), ('auctions', 'public_hidden'), ('auctions', 'history_version'), ('auctions', 'participant_count'))`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("M5 columns after rollback: %d (err %v)", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_proc WHERE proname = 'admin_audit_append_only'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("audit trigger function after rollback: %d (err %v)", n, err)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("re-apply 00013: %v", err)
	}
}

func TestCatalogSchemaConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	insert := func(id, kind, title, source string) error {
		_, err := pool.Exec(ctx, `INSERT INTO catalog_items (id, kind, title_en, source) VALUES ($1, $2, $3, $4)`, id, kind, title, source)
		return err
	}
	for _, bad := range [][4]string{
		{"P31", "games", "x", "wikidata"}, {"Q1x", "games", "x", "wikidata"}, {"Q1", "videos", "x", "wikidata"},
		{"Q1", "games", "", "wikidata"}, {"Q1", "games", "x", "imdb"},
	} {
		if err := insert(bad[0], bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("catalogue item %v accepted", bad)
		}
	}
	for _, good := range [][4]string{{"Q1", "anime", "x", "wikidata"}, {"steam:10", "games", "y", "steam"}} {
		if err := insert(good[0], good[1], good[2], good[3]); err != nil {
			t.Fatalf("catalogue item %v refused: %v", good, err)
		}
	}
	for _, q := range []string{`INSERT INTO catalog_names (kind, norm, item_id) VALUES ('anime', 'x', 'Q1')`,
		`INSERT INTO catalog_ids (store, store_id, item_id) VALUES ('mal', '1', 'Q1')`, `DELETE FROM catalog_items WHERE id = 'Q1'`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM catalog_names) + (SELECT count(*) FROM catalog_ids)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d names and ids left after deleting the item (err %v)", n, err)
	}

	// 00016 rolls back alone and re-applies.
	if err := migrations.DownTo(ctx, pool, quiet, 15); err != nil {
		t.Fatalf("roll back 00016: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'catalog\_%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("catalogue tables after rollback: %d (err %v)", n, err)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("re-apply 00016: %v", err)
	}
}
