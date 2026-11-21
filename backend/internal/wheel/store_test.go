package wheel

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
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
	clock atomic.Int64 // offset added to the real clock
	ids   atomic.Int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: dbtest.New(t)}
	f.store = NewStore(f.pool, Options{
		NewID:  func() string { return fmt.Sprintf("spin-%d", f.ids.Add(1)) },
		Random: auction.RandomFrom(rand.NewChaCha8([32]byte{'w'})),
		Now:    func() time.Time { return time.Now().Add(time.Duration(f.clock.Load())) },
	})
	return f
}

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
	if until := time.Until(*v1.ExpiresAt); until < TTL-time.Minute || until > TTL+time.Minute {
		t.Fatalf("expires in %v, want %v", until, TTL)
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
	if lead := time.UnixMilli(sp.StartAtMs).Sub(time.Now()); lead < 0 || lead > time.Second {
		t.Fatalf("spin starts in %v, want about %d ms", lead, auction.SpinLeadMs)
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

// Lists expire 30 days after their last change or spin: reads treat them as absent and
// delete them; the daily job deletes the rest (m2-design §5, §11).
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
	// A spin moves the expiry.
	if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = now() + interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Spin(ctx, alice, dto.OwnSpinRequest{Version: 1, ClientSpinID: "a"}, rules); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(expiresAt(alice)); left < TTL-time.Minute {
		t.Fatalf("a spin left %v until expiry, want %v", left, TTL)
	}

	// Alice's list expires: spins and edits see no list, a new list over a row not deleted yet
	// continues its version (other tabs refetch), and a read deletes an expired row.
	if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = now() - interval '1 second' WHERE streamer_id = $1`, alice); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Spin(ctx, alice, dto.OwnSpinRequest{Version: 1, ClientSpinID: "b"}, rules)
	wantConflict(t, "spin of an expired list", err, 0)
	if v, err := f.store.Put(ctx, alice, dto.OwnWheelWrite{Version: 0, Items: items("fresh", 1)}); err != nil || v.Version != 2 || v.Spin != nil {
		t.Fatalf("new list over an expired one = %+v, %v", v, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = now() - interval '1 second' WHERE streamer_id = $1`, alice); err != nil {
		t.Fatal(err)
	}
	_, err = f.store.Put(ctx, alice, dto.OwnWheelWrite{Version: 2, Items: items("y", 1)})
	wantConflict(t, "edit of an expired list", err, 0)
	if got, err := f.store.Get(ctx, alice); err != nil || got.Version != 0 || len(got.Items) != 0 {
		t.Fatalf("get of an expired list = %+v, %v", got, err)
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM wheel_lists WHERE streamer_id = $1`, alice).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired list still stored after a read: %d", n)
	}

	// The job deletes expired lists only.
	carol := f.streamer("carol_list")
	if _, err := f.store.Put(ctx, carol, dto.OwnWheelWrite{Items: items("z", 1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE wheel_lists SET expires_at = now() - interval '1 hour' WHERE streamer_id = $1`, carol); err != nil {
		t.Fatal(err)
	}
	deleted, err := f.store.DeleteExpired(ctx)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteExpired = %d, %v; want 1", deleted, err)
	}
	if got, _ := f.store.Get(ctx, bob); got.Version != 1 {
		t.Fatalf("bob's live list was deleted: %+v", got)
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
