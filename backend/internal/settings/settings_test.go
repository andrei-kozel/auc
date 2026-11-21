package settings

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

func TestValidateReportsEveryProblem(t *testing.T) {
	s := Defaults()
	s.Timer.InitialMs = 0
	s.Timer.ExtendOnBid.Ms = 11 * 60_000
	s.Display.QueueSort = "random"
	s.AuctionTypes = []dto.CustomAuctionType{{ID: "board-games", Name: "  Board   games "}, {ID: "board-games", Name: "x"}, {ID: "Bad", Name: ""}}
	err := Validate(&s)
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("err = %v, want *InvalidError", err)
	}
	for _, want := range []string{"timer.initialMs", "extendOnBid", "queueSort", "used twice", "auctionTypes[2].id", "auctionTypes[2].name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("problems lack %q: %v", want, err)
		}
	}
	if s.AuctionTypes[0].Name != "Board games" {
		t.Errorf("name not normalised: %q", s.AuctionTypes[0].Name)
	}
	d := Defaults()
	if err := Validate(&d); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
}

func TestTimerRulesMapsDisabledToZero(t *testing.T) {
	s := Defaults()
	s.Timer.ExtendOnNewLot = dto.ExtendRule{Enabled: true, Ms: 30_000}
	r := TimerRules(s)
	if r.InitialMs != 600_000 || r.ExtendOnNewLotMs != 30_000 || r.ExtendOnBidMs != 0 || r.ExtendOnLeaderChangeMs != 0 || r.SkipAboveMs != 120_000 {
		t.Fatalf("rules = %+v", r)
	}
}

func TestStoreVersioning(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool)
	user := uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}

	got, err := st.Get(ctx, user)
	if err != nil || got.Version != 0 || got.Timer.InitialMs != 600_000 || got.AuctionTypes == nil {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	// No handle yet: nothing can be stored.
	if _, err := st.Put(ctx, user, got); !errors.Is(err, ErrHandleRequired) {
		t.Fatalf("put without a handle: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'settings_user')`, user); err != nil {
		t.Fatal(err)
	}

	got.Timer.InitialMs = 90_000
	got.AuctionTypes = []dto.CustomAuctionType{{ID: "board-games", Name: "Board games"}}
	v1, err := st.Put(ctx, user, got)
	if err != nil || v1.Version != 1 {
		t.Fatalf("first put = %+v, %v", v1, err)
	}
	// A second writer with the old version loses.
	var conflict *ConflictError
	if _, err := st.Put(ctx, user, got); !errors.As(err, &conflict) || conflict.Current != 1 {
		t.Fatalf("stale put: %v", err)
	}
	v1.Display.Pinning = false
	v2, err := st.Put(ctx, user, v1)
	if err != nil || v2.Version != 2 {
		t.Fatalf("second put = %+v, %v", v2, err)
	}
	read, err := st.Get(ctx, user)
	if err != nil || read.Version != 2 || read.Timer.InitialMs != 90_000 || read.Display.Pinning || len(read.AuctionTypes) != 1 {
		t.Fatalf("read back = %+v, %v", read, err)
	}
	if label, ok := CustomTypeLabel(read, "board-games"); !ok || label != "Board games" {
		t.Errorf("custom label = %q, %v", label, ok)
	}

	// A row written before a field existed reads that field's default.
	if _, err := pool.Exec(ctx, `UPDATE streamer_settings SET settings = '{"timer":{"initialMs":5000}}' WHERE streamer_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	read, err = st.Get(ctx, user)
	if err != nil || read.Timer.InitialMs != 5000 || read.Timer.StepMs != 60_000 || !read.Display.ShowChances || read.Display.LotSort != "amount" {
		t.Fatalf("partial row = %+v, %v", read, err)
	}
}
