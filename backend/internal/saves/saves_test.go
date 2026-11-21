package saves

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

func newID() string { return uuid.Must(uuid.NewV7()).String() }

// M1 review H7: a save is checked with the rules lots.replace applies on load, so every
// accepted save loads, and NUL or control characters are a 400, not a jsonb 22P05 (503).
func TestValidateLots(t *testing.T) {
	bp := func(v int) *int { return &v }
	ent := auction.Entitlements{MaxBids: 10, MaxLots: 2}
	for name, lots := range map[string][]auction.SavedLot{
		"empty":            {},
		"blank name":       {{Name: "  "}},
		"invisible name":   {{Name: "\u200b"}},
		"NUL in name":      {{Name: "a\x00b"}},
		"C1 in name":       {{Name: "a\u0085b"}},
		"bidi in name":     {{Name: "a\u202eb"}},
		"negative":         {{Name: "a", Amount: -1}},
		"above the cap":    {{Name: "a", Amount: 10*auction.MaxBidAmount + 1}},
		"too many chunks":  {{Name: "a", Amount: 6 * auction.MaxBidAmount}, {Name: "b", Amount: 5 * auction.MaxBidAmount}},
		"lock range":       {{Name: "a", LockedBP: bp(10_000)}},
		"lock sum":         {{Name: "a", LockedBP: bp(6000)}, {Name: "b", LockedBP: bp(4000)}},
		"link without url": {{Name: "a", Links: []auction.Link{{Kind: "steam"}}}},
		"javascript link":  {{Name: "a", Links: []auction.Link{{Kind: "xss", URL: "javascript:alert(1)"}}}},
		"data link":        {{Name: "a", Links: []auction.Link{{Kind: "x", URL: "data:text/html,hi"}}}},
		"bad link kind":    {{Name: "a", Links: []auction.Link{{Kind: "Steam Store", URL: "https://store.steampowered.com"}}}},
		"NUL in link":      {{Name: "a", Links: []auction.Link{{Kind: "x", URL: "https://a.example/\x00"}}}},
		"NUL in type":      {{Name: "a", Type: "games\x00"}},
		"too many lots":    {{Name: "a"}, {Name: "b"}, {Name: "c"}},
	} {
		var (
			inv *InvalidError
			de  *auction.Error
		)
		if _, err := ValidateLots(lots, ent); !errors.As(err, &inv) && !errors.As(err, &de) {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	// H7.4: a lot above MaxBidAmount is a valid save (it loads as several bids).
	ok := []auction.SavedLot{
		{Name: " Elden Ring ", Amount: 3*auction.MaxBidAmount + 5, LockedBP: bp(2500), Links: []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1"}}},
		{Name: "Celeste", Type: "games"},
	}
	got, err := ValidateLots(ok, ent)
	if err != nil || len(got) != 2 || got[0].Name != "Elden Ring" || got[0].Amount != 3*auction.MaxBidAmount+5 || got[1].Type != "games" {
		t.Fatalf("valid lots: %+v, %v", got, err)
	}
	for _, bad := range []string{"  ", "\u200b", "a\x00", "a\u202eb", strings.Repeat("x", MaxNameLength+1)} {
		if _, err := CleanName(bad); err == nil {
			t.Errorf("save name %q accepted", bad)
		}
	}
	if name, err := CleanName("  Friday   night "); err != nil || name != "Friday night" {
		t.Errorf("CleanName = %q, %v", name, err)
	}
}

func TestStoreSlotsAndLimits(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool, newID)
	user := newID()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}
	content := Content{AuctionType: "games", Lots: []auction.SavedLot{{Name: "A", Amount: 10}, {Name: "B", Amount: 5}}}
	if _, err := st.Create(ctx, user, "Friday", content); !errors.Is(err, ErrHandleRequired) {
		t.Fatalf("create without handle: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'saves_user')`, user); err != nil {
		t.Fatal(err)
	}

	friday, err := st.Create(ctx, user, "Friday", content)
	if err != nil || friday.LotCount != 2 || friday.Total != 15 || friday.Kind != dto.SaveKindNamed {
		t.Fatalf("create = %+v, %v", friday, err)
	}
	if _, err := st.Create(ctx, user, "FRIDAY", content); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	// Overwrite keeps the old content in the safety slot.
	if _, err := st.Overwrite(ctx, user, friday.ID, "Friday", Content{AuctionType: "other", Lots: []auction.SavedLot{{Name: "C", Amount: 1}}}); err != nil {
		t.Fatal(err)
	}
	list, err := st.List(ctx, user)
	if err != nil || len(list.Items) != 2 || list.Items[1].Kind != dto.SaveKindSafety || list.Items[1].Total != 15 {
		t.Fatalf("after overwrite = %+v, %v", list, err)
	}
	safety := list.Items[1].ID
	if _, err := st.Overwrite(ctx, user, safety, "x", content); !errors.Is(err, ErrReadonly) {
		t.Fatalf("overwrite safety: %v", err)
	}
	if err := st.Delete(ctx, user, safety); !errors.Is(err, ErrReadonly) {
		t.Fatalf("delete safety: %v", err)
	}
	// Delete moves the content to the (single) safety slot.
	if err := st.Delete(ctx, user, friday.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx, user, safety)
	if err != nil || got.Name != "Friday" || len(got.Lots) != 1 || got.Lots[0].Name != "C" {
		t.Fatalf("safety after delete = %+v, %v", got, err)
	}
	// Someone else's save does not exist for this user.
	other := newID()
	if _, err := st.Get(ctx, other, safety); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign get: %v", err)
	}

	for i := range dto.MaxNamedSaves {
		if _, err := st.Create(ctx, user, fmt.Sprintf("Save %02d", i), content); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	if _, err := st.Create(ctx, user, "One too many", content); !errors.Is(err, ErrLimit) {
		t.Fatalf("51st save: %v", err)
	}
}

// Missing test of the M1 review: the 50-save limit holds under concurrent creates, and each
// create answers with what it wrote (read back in its own transaction, L16).
func TestConcurrentCreatesKeepTheLimit(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool, newID)
	user := newID()
	for _, q := range []string{`INSERT INTO users (id) VALUES ($1)`, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'many_saves')`} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	const n = dto.MaxNamedSaves + 10
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			name := fmt.Sprintf("Save %02d", i)
			s, err := st.Create(ctx, user, name, Content{AuctionType: "games", Lots: []auction.SavedLot{{Name: name, Amount: int64(i)}}})
			if err == nil && (s.Name != name || len(s.Lots) != 1 || s.Lots[0].Name != name || s.Total != int64(i)) {
				err = fmt.Errorf("create %s answered %+v", name, s)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	ok, limited := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrLimit):
			limited++
		default:
			t.Error(err)
		}
	}
	if ok != dto.MaxNamedSaves || limited != n-dto.MaxNamedSaves {
		t.Fatalf("%d created, %d refused; want %d and %d", ok, limited, dto.MaxNamedSaves, n-dto.MaxNamedSaves)
	}
}
