package catalog

import (
	"context"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db/dbtest"
)

func TestStarterTitles(t *testing.T) {
	pool, ctx := dbtest.New(t), context.Background()
	s := NewStore(pool)
	if err := s.Upsert(ctx, []NamedItem{{Item: Item{ID: "Q186572", Kind: KindAnime, TitleEN: "Ours", Source: SourceWikidata}}}); err != nil {
		t.Fatal(err)
	}
	n, err := s.AddStarter(ctx)
	if err != nil || n != 999 {
		t.Fatalf("added %d, %v", n, err)
	}
	if have, err := s.Get(ctx, []string{"Q186572"}); err != nil || len(have) != 1 || have[0].Title() != "Ours" {
		t.Errorf("a title that was there became %+v, %v", have, err)
	}
	if again, err := s.AddStarter(ctx); again != 0 || err != nil {
		t.Errorf("again: %d, %v", again, err)
	}
	for _, q := range []Query{
		{Names: []string{"Grand Theft Auto V"}, Kind: KindGames}, {Names: []string{"skyrim"}, Kind: KindGames},
		{Names: []string{"Матрица"}, Kind: KindMovies}, {Names: []string{"Breaking Bad"}, Kind: KindSeries}, {Names: []string{"Унесённые призраками"}, Kind: KindAnime},
	} {
		if items, err := s.Lookup(ctx, q); err != nil || len(items) == 0 || len(items[0].Links()) == 0 {
			t.Errorf("%v: %+v, %v", q.Names, items, err)
		}
	}
	items, err := starterItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if _, err := auction.CleanText("title", it.Title(), 500); err != nil || !it.Kind.Valid() || it.ID == "" {
			t.Errorf("%s: %q, %v", it.ID, it.Title(), err)
		}
	}
}
