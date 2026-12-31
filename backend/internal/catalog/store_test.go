package catalog

import (
	"context"
	"slices"
	"testing"

	"auc/backend/internal/platform/db/dbtest"
)

func newStore(t *testing.T, items ...NamedItem) *Store {
	t.Helper()
	s := NewStore(dbtest.New(t))
	if err := s.Upsert(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	return s
}

func lookup(t *testing.T, s *Store, q Query) []string {
	t.Helper()
	items, err := s.Lookup(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return itemIDs(items)
}

func itemIDs(items []Item) []string {
	ids := []string{}
	for _, i := range items {
		ids = append(ids, i.ID)
	}
	return ids
}

func want(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

var (
	re4Old = NamedItem{Item: Item{ID: "Q275950", Kind: KindGames, TitleEN: "Resident Evil 4", Popularity: 50,
		Source: SourceWikidata, Facts: Facts{Year: 2005}, IDs: IDs{Steam: "254700"}}}
	re4New = NamedItem{Item: Item{ID: "Q112231148", Kind: KindGames, TitleEN: "Resident Evil 4", Popularity: 28,
		Source: SourceWikidata, Facts: Facts{Year: 2023}, IDs: IDs{Steam: "2050650"}}}
	breakingBad = NamedItem{Item: Item{ID: "Q1079", Kind: KindSeries, TitleEN: "Breaking Bad", TitleRU: "Во все тяжкие",
		TitleOrig: "Breaking Bad", Popularity: 104, Source: SourceWikidata,
		Facts: Facts{Genres: []string{"crime"}, Year: 2008, RuntimeMin: 47, Episodes: 62, Seasons: 5},
		IDs:   IDs{IMDb: "tt0903747", Kinopoisk: "404900"}}, Names: []string{"BrBa", "Пацан к успеху шёл"}}
)

func TestLookupFindsRussianAndAlias(t *testing.T) {
	s := newStore(t, breakingBad, re4Old)
	for _, name := range []string{"Breaking Bad", "во все  ТЯЖКИЕ!", "brba", "пацан к успеху шел", "Breaking Bad™"} {
		want(t, name, lookup(t, s, Query{Names: []string{name}}), "Q1079")
	}
	want(t, "second name", lookup(t, s, Query{Names: []string{"nothing", "", "BrBa"}}), "Q1079")
	want(t, "unknown name", lookup(t, s, Query{Names: []string{"Breaking"}}))
	want(t, "no letters", lookup(t, s, Query{Names: []string{"!!!", ""}}))

	items, err := s.Lookup(context.Background(), Query{Names: []string{"brba"}})
	if err != nil || len(items) != 1 {
		t.Fatalf("lookup: %v, %v", items, err)
	}
	got := items[0]
	if got.UpdatedAt.IsZero() {
		t.Error("no update time")
	}
	if got.Title() != "Breaking Bad" || got.TitleRU != "Во все тяжкие" || got.Kind != KindSeries || got.Popularity != 104 ||
		got.Source != SourceWikidata || got.IDs != breakingBad.IDs || got.Facts.Episodes != 62 || got.Facts.Year != 2008 ||
		!slices.Equal(got.Facts.Genres, []string{"crime"}) {
		t.Errorf("stored item = %+v", got)
	}
}

func TestLookupSameNameReturnsBothByPopularity(t *testing.T) {
	s := newStore(t, re4New, re4Old)
	want(t, "both", lookup(t, s, Query{Names: []string{"resident evil 4"}, Kind: KindGames}), "Q275950", "Q112231148")
}

func TestLookupYearComesFirst(t *testing.T) {
	s := newStore(t, re4New, re4Old)
	for year, first := range map[int]string{2023: "Q112231148", 2022: "Q112231148", 2005: "Q275950", 2010: "Q275950"} {
		got := lookup(t, s, Query{Names: []string{"Resident Evil 4"}, Year: year})
		if len(got) != 2 || got[0] != first {
			t.Errorf("year %d: %v, want %s first", year, got, first)
		}
	}
}

func TestLookupKindFilters(t *testing.T) {
	film := NamedItem{Item: Item{ID: "Q1", Kind: KindMovies, TitleEN: "Resident Evil 4", Popularity: 1, Source: SourceWikidata}}
	s := newStore(t, re4Old, film)
	want(t, "movies", lookup(t, s, Query{Names: []string{"Resident Evil 4"}, Kind: KindMovies}), "Q1")
	want(t, "games", lookup(t, s, Query{Names: []string{"Resident Evil 4"}, Kind: KindGames}), "Q275950")
	want(t, "any", lookup(t, s, Query{Names: []string{"Resident Evil 4"}}), "Q275950", "Q1")
	want(t, "anime", lookup(t, s, Query{Names: []string{"Resident Evil 4"}, Kind: KindAnime}))
}

func TestLookupReturnsAtMostFive(t *testing.T) {
	var items []NamedItem
	for _, id := range []string{"Q7", "Q6", "Q5", "Q4", "Q3", "Q2", "Q1"} {
		items = append(items, NamedItem{Item: Item{ID: id, Kind: KindMovies, TitleEN: "Hamlet", Source: SourceWikidata}})
	}
	want(t, "seven of a name", lookup(t, newStore(t, items...), Query{Names: []string{"Hamlet"}}), "Q1", "Q2", "Q3", "Q4", "Q5")
}

func TestByLinkSteamURL(t *testing.T) {
	ctx := context.Background()
	witcher := NamedItem{Item: Item{ID: "Q4267401", Kind: KindGames, TitleEN: "The Witcher 3: Wild Hunt", Source: SourceWikidata,
		IDs: IDs{Steam: "292030"}}, MoreIDs: []IDs{{Steam: "499450"}}}
	s := newStore(t, breakingBad, witcher)
	for url, id := range map[string]string{
		"https://store.steampowered.com/app/292030/The_Witcher_3_Wild_Hunt/?l=russian": "Q4267401",
		"https://store.steampowered.com/app/499450":                                    "Q4267401", // another edition of the same item
		"https://www.kinopoisk.ru/series/404900/":                                      "Q1079",
	} {
		if item, ok, err := s.ByLink(ctx, url); err != nil || !ok || item.ID != id {
			t.Errorf("ByLink(%s) = %s, %v, %v, want %s", url, item.ID, ok, err, id)
		}
	}
	for _, url := range []string{"https://store.steampowered.com/app/1", "https://evil.example/app/292030", "nonsense"} {
		if item, ok, err := s.ByLink(ctx, url); err != nil || ok {
			t.Errorf("ByLink(%s) = %s, %v, %v, want none", url, item.ID, ok, err)
		}
	}
}

func TestGetKeepsTheAskedOrder(t *testing.T) {
	s := newStore(t, re4Old, re4New, breakingBad)
	items, err := s.Get(context.Background(), []string{"Q112231148", "Q404", "Q1079", "Q275950"})
	if err != nil {
		t.Fatal(err)
	}
	want(t, "Get", itemIDs(items), "Q112231148", "Q1079", "Q275950")
}

func TestUpsertReplacesNames(t *testing.T) {
	s := newStore(t, breakingBad)
	ctx := context.Background()
	before, _ := s.Get(ctx, []string{"Q1079"})

	changed := breakingBad
	changed.Names = []string{"Metastasis"}
	changed.IDs.Kinopoisk = "1"
	if err := s.Upsert(ctx, []NamedItem{changed}); err != nil {
		t.Fatal(err)
	}
	want(t, "removed alias", lookup(t, s, Query{Names: []string{"BrBa"}}))
	want(t, "new alias", lookup(t, s, Query{Names: []string{"metastasis"}}), "Q1079")
	want(t, "title", lookup(t, s, Query{Names: []string{"Breaking Bad"}}), "Q1079")
	if _, ok, _ := s.ByLink(ctx, "https://www.kinopoisk.ru/film/404900/"); ok {
		t.Error("the removed Kinopoisk id still leads to the item")
	}
	after, _ := s.Get(ctx, []string{"Q1079"})
	if !after[0].UpdatedAt.After(before[0].UpdatedAt) {
		t.Error("a changed item kept its update time")
	}
	// Judged rules are cached by item and update time: an unchanged item must keep it.
	if err := s.Upsert(ctx, []NamedItem{changed}); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Get(ctx, []string{"Q1079"}); !again[0].UpdatedAt.Equal(after[0].UpdatedAt) {
		t.Error("an unchanged item got a new update time")
	}
}

// Wikidata may learn about a game after Steam's list did: the richer entry takes its place.
func TestUpsertWikidataReplacesSteamEntry(t *testing.T) {
	steam := NamedItem{Item: Item{ID: "steam:254700", Kind: KindGames, TitleEN: "resident evil 4 / biohazard 4",
		Source: SourceSteam, IDs: IDs{Steam: "254700"}}}
	s := newStore(t, steam)
	if err := s.Upsert(context.Background(), []NamedItem{re4Old}); err != nil {
		t.Fatal(err)
	}
	item, ok, err := s.ByLink(context.Background(), "https://store.steampowered.com/app/254700")
	if err != nil || !ok || item.ID != "Q275950" {
		t.Errorf("ByLink = %s, %v, %v", item.ID, ok, err)
	}
	if left, _ := s.Get(context.Background(), []string{"steam:254700"}); len(left) != 0 {
		t.Error("the Steam entry is still there")
	}
}

// Titles come from outside: characters PostgreSQL refuses and names too long for the index
// must not stop an import.
func TestUpsertSurvivesOddText(t *testing.T) {
	long := ""
	for range 200 {
		long += "длинно "
	}
	s := newStore(t, NamedItem{Item: Item{ID: "Q1", Kind: KindGames, TitleEN: "Odd\x00 \xffName", Source: SourceWikidata,
		Facts: Facts{Genres: []string{"a\x00b"}}}, Names: []string{long, "", "?!", "Second\x00"}})
	want(t, "odd name", lookup(t, s, Query{Names: []string{"odd name"}}), "Q1")
	want(t, "second", lookup(t, s, Query{Names: []string{"second"}}), "Q1")
	want(t, "too long", lookup(t, s, Query{Names: []string{long}}))
	if got := cleanTitle(" a\n\u202eb\tc "); got != "a b c" {
		t.Errorf("cleanTitle = %q", got)
	}
}
