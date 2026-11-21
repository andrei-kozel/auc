package saves

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func TestValidateLots(t *testing.T) {
	bp := func(v int) *int { return &v }
	for name, lots := range map[string][]auction.SavedLot{
		"empty":         {},
		"blank name":    {{Name: "  "}},
		"negative":      {{Name: "a", Amount: -1}},
		"too big":       {{Name: "a", Amount: auction.MaxBidAmount + 1}},
		"lock range":    {{Name: "a", LockedBP: bp(10_000)}},
		"lock sum":      {{Name: "a", LockedBP: bp(6000)}, {Name: "b", LockedBP: bp(4000)}},
		"bad link":      {{Name: "a", Links: []auction.Link{{Kind: "steam"}}}},
		"too many lots": make([]auction.SavedLot, 3),
	} {
		for i := range lots {
			if lots[i].Name == "" && name == "too many lots" {
				lots[i].Name = "x"
			}
		}
		var inv *InvalidError
		if err := ValidateLots(lots, 2); !errors.As(err, &inv) {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	ok := []auction.SavedLot{{Name: " Elden Ring ", Amount: 500, LockedBP: bp(2500)}, {Name: "Celeste"}}
	if err := ValidateLots(ok, 2); err != nil || ok[0].Name != "Elden Ring" {
		t.Fatalf("valid lots: %v (%q)", err, ok[0].Name)
	}
	if _, err := CleanName("  "); err == nil {
		t.Error("blank save name accepted")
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
