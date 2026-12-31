package wheel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *Store
	base  time.Time    // the store clock starts here (the real time at setup) and stands still
	clock atomic.Int64 // offset added to base
	ids   atomic.Int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: dbtest.New(t), base: time.Now().UTC().Truncate(time.Microsecond)}
	var mu sync.Mutex
	random := auction.RandomFrom(rand.NewChaCha8([32]byte{'w'}))
	f.store = NewStore(f.pool, Options{
		NewID: func() string { return fmt.Sprintf("spin-%d", f.ids.Add(1)) },
		Random: func(n int64) (int64, error) {
			mu.Lock()
			defer mu.Unlock()
			return random(n)
		},
		Now: f.now,
	})
	return f
}

func (f *fixture) now() time.Time { return f.base.Add(time.Duration(f.clock.Load())) }

// streamer creates a user, with a handle unless handle is "".
func (f *fixture) streamer(handle string) string {
	f.t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := f.pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, id); err != nil {
		f.t.Fatal(err)
	}
	if handle != "" {
		if _, err := f.pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

var rules = auction.WheelRules{MinMs: 5000, MaxMs: 5000, Dividing: 1}

func items(pairs ...any) []auction.WheelItem {
	var out []auction.WheelItem
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, auction.WheelItem{Name: pairs[i].(string), Amount: int64(pairs[i+1].(int))})
	}
	return out
}

func wantConflict(t *testing.T, what string, err error, current int) {
	t.Helper()
	var c *ConflictError
	if !errors.As(err, &c) || c.Current != current {
		t.Fatalf("%s: err = %v, want conflict at %d", what, err, current)
	}
}

func wantDomain(t *testing.T, what string, err error, code auction.Code) {
	t.Helper()
	if auction.CodeOf(err) != code {
		t.Fatalf("%s: err = %v, want %s", what, err, code)
	}
}

func TestOwnListVersioning(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	noHandle := f.streamer("")
	if got, err := f.store.Get(ctx, noHandle); err != nil || got.Version != 0 || got.Items == nil || len(got.Items) != 0 || got.Spin != nil {
		t.Fatalf("get without a list = %+v, %v", got, err)
	}
	if _, err := f.store.Put(ctx, noHandle, dto.OwnWheelWrite{Items: items("a", 1)}); !errors.Is(err, ErrHandleRequired) {
		t.Fatalf("put without a handle: %v", err)
	}

	user := f.streamer("own_list")
	v1, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 0, Items: items("  Alice ", 5, "Bob", 1)})
	if err != nil || v1.Version != 1 || len(v1.Items) != 2 || v1.Items[0].Name != "Alice" || v1.ExpiresAt == nil {
		t.Fatalf("first put = %+v, %v", v1, err)
	}
	if !v1.ExpiresAt.Equal(f.now().Add(TTL)) {
		t.Fatalf("expires at %v, want %v", v1.ExpiresAt, f.now().Add(TTL))
	}
	_, err = f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 0, Items: items("x", 1)})
	wantConflict(t, "second create", err, 1)
	v2, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: items("Carol", 10)})
	if err != nil || v2.Version != 2 || len(v2.Items) != 1 {
		t.Fatalf("second put = %+v, %v", v2, err)
	}
	_, err = f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: items("stale", 1)})
	wantConflict(t, "stale put", err, 2)
	if got, err := f.store.Get(ctx, user); err != nil || got.Version != 2 || got.Items[0].Name != "Carol" {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	// An empty list is a valid list (the editor's "clear").
	if v3, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 2, Items: []auction.WheelItem{}}); err != nil || v3.Version != 3 || v3.Items == nil {
		t.Fatalf("clear = %+v, %v", v3, err)
	}
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: -1}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("negative version: %v", err)
	}
}

// Size and content limits are the domain's (ValidateWheelItems); the store refuses before
// writing anything.
func TestOwnListLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("limits")
	full := make([]auction.WheelItem, auction.MaxWheelItems)
	for i := range full {
		full[i] = auction.WheelItem{Name: fmt.Sprintf("item %d", i), Amount: auction.MaxBidAmount}
	}
	if got, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: full}); err != nil || len(got.Items) != auction.MaxWheelItems {
		t.Fatalf("2,000 items: %v", err)
	}
	for name, bad := range map[string][]auction.WheelItem{
		"2,001 items": append(full, auction.WheelItem{Name: "one more", Amount: 1}),
		"amount 0":    items("zero", 0),
		"too much":    {{Name: "big", Amount: auction.MaxBidAmount + 1}},
		"empty name":  items("   ", 1),
		"long name":   {{Name: strings.Repeat("x", auction.MaxLotNameLength+1), Amount: 1}},
	} {
		_, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: bad})
		wantDomain(t, name, err, auction.CodeInvalid)
	}
	if got, _ := f.store.Get(ctx, user); got.Version != 1 {
		t.Fatalf("a refused put changed the list: version %d", got.Version)
	}
}

func TestOwnSpin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("spinner")
	spin := func(version int, id string) (SpinResult, error) {
		return f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: version, ClientSpinID: id}, rules)
	}
	_, err := spin(0, "s0")
	wantDomain(t, "spin without a list", err, auction.CodeWheelEmpty)
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: items("Alice", 5, "Bob", 1, "Carol", 10)}); err != nil {
		t.Fatal(err)
	}
	_, err = spin(0, "s0")
	wantConflict(t, "spin of a stale version", err, 1)
	if _, err := spin(1, "not valid!"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad clientSpinId: %v", err)
	}

	first, err := spin(1, "s1")
	if err != nil || !first.Fresh || first.Version != 1 {
		t.Fatalf("first spin = %+v, %v", first, err)
	}
	sp := first.Spin
	if sp.Total != 16 || len(sp.Slots) != 3 || sp.Slots[2].Name != "Carol" || sp.Slots[2].Key != "" || !sp.Current ||
		sp.DurationMs != 5000 || sp.Seq != 0 || sp.PrevTotal != 0 || len(sp.Segments) == 0 {
		t.Fatalf("own spin = %+v", sp)
	}
	if want := f.now().Truncate(time.Millisecond).Add(auction.SpinLeadMs * time.Millisecond).UnixMilli(); sp.StartAtMs != want {
		t.Fatalf("spin starts at %d, want %d (the store clock + %d ms)", sp.StartAtMs, want, auction.SpinLeadMs)
	}
	// The same clientSpinId returns the same spin (a retry), even after the list changed.
	again, err := spin(1, "s1")
	if err != nil || again.Fresh || again.Spin.ID != sp.ID || again.Spin.StopPos != sp.StopPos {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	_, err = spin(1, "s2")
	wantDomain(t, "spin during a spin", err, auction.CodeSpinInProgress)

	// A later tab reads the spin from GET, with its start, so it joins mid-spin.
	got, err := f.store.Get(ctx, user)
	if err != nil || got.Spin == nil || got.Spin.ID != sp.ID || got.Spin.StartAtMs != sp.StartAtMs || !got.Spin.Current {
		t.Fatalf("get after the spin = %+v, %v", got.Spin, err)
	}
	// Editing the list keeps the spin but it is no longer current.
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: items("Alice", 5, "Bob", 1)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.store.Get(ctx, user); got.Spin == nil || got.Spin.ID != sp.ID || got.Spin.Current {
		t.Fatalf("spin after an edit = %+v", got.Spin)
	}
	if again, err := spin(1, "s1"); err != nil || again.Spin.ID != sp.ID || again.Spin.Current {
		t.Fatalf("retry after an edit = %+v, %v", again, err)
	}

	// After the spin stopped, the next one starts from where it rests.
	f.clock.Add(int64(6 * time.Second))
	second, err := spin(2, "s3")
	if err != nil || !second.Fresh || second.Spin.PrevStopPos != sp.StopPos || second.Spin.PrevTotal != 16 || second.Spin.Total != 6 {
		t.Fatalf("second spin = %+v, %v (first stopped at %d)", second.Spin, err, sp.StopPos)
	}
	// Spins never write auction events.
	var events int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM auction_events`).Scan(&events); err != nil || events != 0 {
		t.Fatalf("auction events after own spins: %d (%v)", events, err)
	}
}

func TestOwnSpinOfAnEmptyList(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("empty_list")
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: []auction.WheelItem{}}); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: "x"}, rules)
	wantDomain(t, "spin of an empty list", err, auction.CodeWheelEmpty)
}

// Lists expire 30 days after their last change or spin: reads and spins treat them as
// empty, the daily job wipes their content, and the version keeps counting (m2-design §5,
// §11; review minor 4).
func TestOwnListExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.streamer("alice_list"), f.streamer("bob_list")
	for _, u := range []string{alice, bob} {
		if _, err := f.store.Put(ctx, u, dto.OwnWheelWrite{Items: items("x", 1)}); err != nil {
			t.Fatal(err)
		}
	}
	expiresAt := func(u string) time.Time {
		var at time.Time
		if err := f.pool.QueryRow(ctx, `SELECT expires_at FROM wheel_lists WHERE streamer_id = $1`, u).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	expire := func(u string) {
		if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = $2 WHERE streamer_id = $1`, u, f.now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	// A spin moves the expiry.
	f.clock.Add(int64(24 * time.Hour))
	if _, err := f.store.Spin(ctx, alice, dto.OwnSpinRequest{Version: 1, ClientSpinID: "a"}, rules); err != nil {
		t.Fatal(err)
	}
	if got := expiresAt(alice); !got.Equal(f.now().Add(TTL)) {
		t.Fatalf("expiry after a spin = %v, want %v", got, f.now().Add(TTL))
	}
	f.clock.Add(int64(6 * time.Second))

	// Expired: empty with its version, no spin; a spin finds nothing (and its old id is gone).
	expire(alice)
	got, err := f.store.Get(ctx, alice)
	if err != nil || got.Version != 1 || len(got.Items) != 0 || got.Spin != nil || got.ExpiresAt != nil {
		t.Fatalf("get of an expired list = %+v, %v", got, err)
	}
	_, err = f.store.Spin(ctx, alice, dto.OwnSpinRequest{Version: 1, ClientSpinID: "a"}, rules)
	wantDomain(t, "spin of an expired list", err, auction.CodeWheelEmpty)
	_, err = f.store.Put(ctx, alice, dto.OwnWheelWrite{Version: 0, Items: items("y", 1)})
	wantConflict(t, "create over an expired list", err, 1)
	// Editing it continues the version, and the old spin is gone with the old content.
	v2, err := f.store.Put(ctx, alice, dto.OwnWheelWrite{Version: 1, Items: items("fresh", 1)})
	if err != nil || v2.Version != 2 || v2.Spin != nil || len(v2.Items) != 1 {
		t.Fatalf("edit of an expired list = %+v, %v", v2, err)
	}

	// The job wipes expired lists only, and keeps their versions.
	carol := f.streamer("carol_list")
	if _, err := f.store.Put(ctx, carol, dto.OwnWheelWrite{Items: items("z", 1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Spin(ctx, carol, dto.OwnSpinRequest{Version: 1, ClientSpinID: "c"}, rules); err != nil {
		t.Fatal(err)
	}
	expire(carol)
	wiped, err := f.store.WipeExpired(ctx)
	if err != nil || wiped != 1 {
		t.Fatalf("WipeExpired = %d, %v; want 1", wiped, err)
	}
	var (
		count int
		raw   []byte
		spin  *string
	)
	if err := f.pool.QueryRow(ctx, `SELECT item_count, items, last_spin::text FROM wheel_lists WHERE streamer_id = $1`, carol).Scan(&count, &raw, &spin); err != nil ||
		count != 0 || string(raw) != "[]" || spin != nil {
		t.Fatalf("carol's row after the job: %d %s %v (%v)", count, raw, spin, err)
	}
	if again, _ := f.store.WipeExpired(ctx); again != 0 {
		t.Fatalf("second wipe = %d", again)
	}
	// In batches: five expired lists with a batch of two take three statements, all wiped.
	old := wipeBatch
	wipeBatch = 2
	defer func() { wipeBatch = old }()
	for i := range 5 {
		u := f.streamer(fmt.Sprintf("batch_%d", i))
		if _, err := f.store.Put(ctx, u, dto.OwnWheelWrite{Items: items("b", 1)}); err != nil {
			t.Fatal(err)
		}
		expire(u)
	}
	if n, err := f.store.WipeExpired(ctx); err != nil || n != 5 {
		t.Fatalf("batched WipeExpired = %d, %v; want 5", n, err)
	}
	if got, _ := f.store.Get(ctx, carol); got.Version != 1 {
		t.Fatalf("wiped list version = %d, want 1", got.Version)
	}
	if v, err := f.store.Put(ctx, carol, dto.OwnWheelWrite{Version: 1, Items: items("back", 2)}); err != nil || v.Version != 2 {
		t.Fatalf("edit after the wipe = %+v, %v", v, err)
	}
	if got, _ := f.store.Get(ctx, bob); got.Version != 1 || len(got.Items) != 1 {
		t.Fatalf("bob's live list was touched: %+v", got)
	}
}

// A late retry of an older spin is refused, never drawn again (review minor 3).
func TestOwnSpinOlderClientSpinIDIsStale(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("stale_ids")
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: items("a", 1, "b", 2)}); err != nil {
		t.Fatal(err)
	}
	for i := range recentSpinIDs + 3 {
		res, err := f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: fmt.Sprintf("id%d", i)}, rules)
		if err != nil || !res.Fresh {
			t.Fatalf("spin %d = %+v, %v", i, res, err)
		}
		f.clock.Add(int64(6 * time.Second))
	}
	for _, old := range []string{"id0", fmt.Sprintf("id%d", recentSpinIDs+1)} {
		_, err := f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: old}, rules)
		if old == "id0" {
			// Beyond the remembered ids: an unknown id, which draws (bounded memory).
			if err != nil {
				t.Fatalf("forgotten id: %v", err)
			}
			continue
		}
		wantDomain(t, "retry of an older spin", err, auction.CodeSpinStale)
	}
	got, _ := f.store.Get(ctx, user)
	var stored lastSpin
	var raw []byte
	if err := f.pool.QueryRow(ctx, `SELECT last_spin FROM wheel_lists WHERE streamer_id = $1`, user).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &stored); err != nil || len(stored.Earlier) != recentSpinIDs {
		t.Fatalf("remembered ids = %d (%v), want %d", len(stored.Earlier), err, recentSpinIDs)
	}
	if got.Spin == nil || got.Spin.ID != stored.Spin.ID {
		t.Fatalf("latest spin = %+v", got.Spin)
	}
}

// Versions beyond the integer column are a bad request, not a database error (minor 5).
func TestOwnListVersionBounds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("big_version")
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: math.MaxInt32 + 1, Items: items("a", 1)}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("put with version 2^31: %v", err)
	}
	if _, err := f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: math.MaxInt32 + 1, ClientSpinID: "x"}, rules); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("spin with version 2^31: %v", err)
	}
	// A save of version 2^31-1 would store 2^31 (M3 review nit).
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: math.MaxInt32, Items: items("a", 1)}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("put with version 2^31-1: %v", err)
	}
}

// concurrently runs f n times at once and returns the errors.
func concurrently(n int, f func(i int) error) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() { <-start; errs[i] = f(i) })
	}
	close(start)
	wg.Wait()
	return errs
}

// Review minor 6: concurrent requests on one list.
func TestOwnListConcurrency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("concurrent")
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: items("a", 1, "b", 2)}); err != nil {
		t.Fatal(err)
	}

	// 20 spins with the same clientSpinId: one draws, all return that spin.
	results := make([]SpinResult, 20)
	errs := concurrently(20, func(i int) error {
		var err error
		results[i], err = f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: "same"}, rules)
		return err
	})
	fresh, ids := 0, map[string]bool{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("spin %d: %v", i, err)
		}
		if results[i].Fresh {
			fresh++
		}
		ids[results[i].Spin.ID] = true
	}
	if fresh != 1 || len(ids) != 1 {
		t.Fatalf("20 concurrent spins: %d fresh, %d distinct spins; want 1 and 1", fresh, len(ids))
	}

	// 20 writes at version 1: exactly one wins, the rest conflict at version 2.
	errs = concurrently(20, func(i int) error {
		_, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: items(fmt.Sprintf("writer %d", i), 1)})
		return err
	})
	won := 0
	for _, err := range errs {
		var c *ConflictError
		switch {
		case err == nil:
			won++
		case errors.As(err, &c) && c.Current == 2:
		default:
			t.Fatalf("concurrent put: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d of 20 concurrent puts at version 1 won", won)
	}

	// The job racing an edit that revives an expired list never wipes the new content.
	for round := range 10 {
		cur, _ := f.store.Get(ctx, user)
		if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = $2 WHERE streamer_id = $1`, user, f.now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("revived %d", round)
		errs := concurrently(2, func(i int) error {
			if i == 0 {
				_, err := f.store.WipeExpired(ctx)
				return err
			}
			_, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: cur.Version, Items: items(name, 3)})
			return err
		})
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("round %d: %v", round, errs)
		}
		if got, _ := f.store.Get(ctx, user); got.Version != cur.Version+1 || len(got.Items) != 1 || got.Items[0].Name != name {
			t.Fatalf("round %d: list after the race = %+v", round, got)
		}
	}
}

// Every query is scoped to the streamer: another streamer's version or spin id never
// touches someone else's list.
func TestOwnListIsPerStreamer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.streamer("alice_wheel"), f.streamer("bob_wheel")
	if _, err := f.store.Put(ctx, alice, dto.OwnWheelWrite{Items: items("secret", 3)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Spin(ctx, alice, dto.OwnSpinRequest{Version: 1, ClientSpinID: "shared-id"}, rules); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.store.Get(ctx, bob); got.Version != 0 || len(got.Items) != 0 || got.Spin != nil {
		t.Fatalf("bob sees %+v", got)
	}
	_, err := f.store.Put(ctx, bob, dto.OwnWheelWrite{Version: 1, Items: items("bob", 1)})
	wantConflict(t, "bob writes alice's version", err, 0)
	_, err = f.store.Spin(ctx, bob, dto.OwnSpinRequest{Version: 1, ClientSpinID: "shared-id"}, rules)
	wantConflict(t, "bob spins with alice's spin id", err, 0)
	if got, _ := f.store.Get(ctx, alice); got.Version != 1 || got.Items[0].Name != "secret" || got.Spin == nil {
		t.Fatalf("alice's list changed: %+v", got)
	}
}

func TestOwnGame(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	user := f.streamer("player")
	n := 0
	spin := func(start *dto.OwnGameStart) (SpinResult, error) {
		n++
		f.clock.Add(int64(10 * time.Second))
		return f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: fmt.Sprint("g", n), Start: start}, rules)
	}
	// Names may repeat: keys are the item numbers.
	if _, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Items: items("Alice", 5, "Alice", 1, "Bob", 10, "Carol", 3)}); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"dropout", "dropoutClassic", "battle"} {
		res, err := spin(&dto.OwnGameStart{Format: format})
		if err != nil || res.Game == nil || res.Game.Round != 1 || res.Game.Rounds != 3 || res.Spin.Game != res.Game.ID || res.Game.Slots[1] != (dto.WheelSlot{Key: "2", Name: "Alice", Weight: 1}) {
			t.Fatalf("%s: %+v, %v", format, res, err)
		}
		_, err = spin(&dto.OwnGameStart{Format: format})
		wantDomain(t, "start during a game", err, auction.CodeGameRunning)
		if got, err := f.store.Get(ctx, user); err != nil || got.Game == nil || got.Game.Round != 1 || !got.Game.Current || !got.Spin.Current {
			t.Fatalf("%s: get %+v, %v", format, got.Game, err)
		}
		for len(res.Game.Left) > 1 {
			if res, err = spin(nil); err != nil {
				t.Fatal(err)
			}
		}
		if res.Game.Round != 3 || len(res.Game.Out) != 3 {
			t.Fatalf("%s: end %+v", format, res.Game)
		}
	}
	res, err := spin(nil) // after the end: a normal spin
	if err != nil || res.Game != nil || res.Spin.Game != "" || len(res.Spin.Slots) != 4 {
		t.Fatalf("normal spin %+v, %v", res, err)
	}

	if _, err := spin(&dto.OwnGameStart{Format: "battle"}); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprint("g", n)
	got, err := f.store.CancelGame(ctx, user)
	if err != nil || got.Game != nil || got.Spin == nil || got.Spin.Current {
		t.Fatalf("given up: %+v %+v, %v", got.Game, got.Spin, err)
	}
	// A retry of the start is not a result, and a late round draws nothing.
	if again, err := f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: id}, rules); err != nil || again.Fresh || again.Spin.Current || again.Game != nil {
		t.Fatalf("retry after giving up: %+v, %v", again, err)
	}
	f.clock.Add(int64(10 * time.Second))
	_, err = f.store.Spin(ctx, user, dto.OwnSpinRequest{Version: 1, ClientSpinID: "late", Game: got.Spin.Game}, rules)
	wantDomain(t, "late round", err, auction.CodeSpinStale)
	if _, err := spin(&dto.OwnGameStart{Format: "battle"}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.store.Put(ctx, user, dto.OwnWheelWrite{Version: 1, Items: items("Alice", 5, "Bob", 1)}); err != nil || got.Game != nil || got.Spin == nil || got.Spin.Current {
		t.Fatalf("an edit during a game: %+v, %v", got, err)
	}
	if _, err := f.store.CancelGame(ctx, f.streamer("nolist")); err != nil {
		t.Fatal(err)
	}
}
