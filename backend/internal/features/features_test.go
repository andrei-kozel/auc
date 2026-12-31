package features

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/db/dbtest"
)

func TestSwitches(t *testing.T) {
	pool, ctx := dbtest.New(t), context.Background()
	s := NewStore(pool)
	set := func(name string, on bool) (changed bool, err error) {
		err = db.InTx(ctx, pool, func(tx pgx.Tx) (err error) {
			changed, err = Set(ctx, tx, name, on, "")
			return err
		})
		return changed, err
	}
	for _, n := range Names {
		if on, err := s.On(ctx, n); on || err != nil {
			t.Fatalf("%s at first: %v, %v", n, on, err)
		}
	}
	if changed, err := set(AI, true); !changed || err != nil {
		t.Fatalf("set: %v, %v", changed, err)
	}
	if on, _ := s.On(ctx, AI); on {
		t.Error("the cache was not used")
	}
	s.Forget()
	if on, err := s.On(ctx, AI); !on || err != nil {
		t.Errorf("after Forget: %v, %v", on, err)
	}
	if on, _ := s.On(ctx, AIAutoRefund); on {
		t.Error("the other switch changed too")
	}
	if changed, err := set(AI, true); changed || err != nil {
		t.Errorf("the same again: %v, %v", changed, err)
	}
	if _, err := set("nope", true); !errors.Is(err, ErrUnknown) {
		t.Errorf("an unknown switch: %v", err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 2 || !list[0].On || list[0].ChangedAt == nil || list[1].On || list[1].ChangedAt != nil {
		t.Errorf("list = %+v, %v", list, err)
	}
	// A broken database never turns something on.
	s.Forget()
	pool.Close()
	if on, err := s.On(ctx, AI); on || err == nil {
		t.Errorf("without a database: %v, %v", on, err)
	}
}
