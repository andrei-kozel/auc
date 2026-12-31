package catalog

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"auc/backend/internal/platform/db/dbtest"
)

// useRealAnswer serves testdata/wikidata_batch.csv, a trimmed answer to batchQuery read on
// 2026-12-31 (Wikidata, CC0).
func (f *fakeSPARQL) useRealAnswer(t *testing.T) {
	for line := range strings.Lines(string(readTestdata(t, "wikidata_batch.csv"))) {
		if id, row, ok := strings.Cut(strings.TrimPrefix(strings.TrimRight(line, "\r\n"), entityPrefix), ","); ok && id != "i" {
			f.rows[id] = append(f.rows[id], row)
		}
	}
	f.lists["P31"] = slices.Collect(maps.Keys(f.rows))
}

func TestWikidataMapsGameFilmSeriesAnime(t *testing.T) {
	f := newFakeSPARQL(t)
	f.useRealAnswer(t)
	im := f.importer(dbtest.New(t))
	if n, err := im.Wikidata(context.Background()); err != nil || n != 9 {
		t.Fatalf("import = %d, %v, want 9", n, err)
	}
	wantItems := []Item{
		{ID: "Q4267401", Kind: KindGames, TitleEN: "The Witcher 3: Wild Hunt", TitleRU: "Ведьмак 3: Дикая Охота",
			TitleOrig: "The Witcher 3: Wild Hunt", Popularity: 54,
			Facts: Facts{Genres: []string{"action role-playing game", "fantasy video game"}, Year: 2015,
				Modes: []string{"single-player video game"}, Stores: []string{"steam", "epic", "gog"}},
			IDs: IDs{Steam: "292030", Epic: "the-witcher-3-wild-hunt", GOG: "game/the_witcher_3_wild_hunt", IMDb: "tt2993508"}},
		{ID: "Q1192679", Kind: KindMovies, TitleEN: "Brother", TitleRU: "Брат", TitleOrig: "Брат", Popularity: 34,
			Facts: Facts{Genres: []string{"crime film", "drama film", "neo-noir", "thriller film"}, Year: 1997, RuntimeMin: 95},
			IDs:   IDs{IMDb: "tt0118767", Kinopoisk: "41519"}},
		{ID: "Q1079", Kind: KindSeries, TitleEN: "Breaking Bad", TitleRU: "Во все тяжкие", TitleOrig: "Breaking Bad", Popularity: 104,
			Facts: Facts{Genres: []string{"black comedy television series", "contemporary Western film", "crime television series",
				"drama television series", "thriller television series"}, Year: 2008, Episodes: 62, Seasons: 5},
			IDs: IDs{IMDb: "tt0903747", Kinopoisk: "404900"}},
	}
	for _, w := range wantItems {
		got, err := im.store.Get(context.Background(), []string{w.ID})
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %v, %v", w.ID, got, err)
		}
		w.Source, w.UpdatedAt = SourceWikidata, got[0].UpdatedAt
		if !reflect.DeepEqual(got[0], w) {
			t.Errorf("got  %+v\nwant %+v", got[0], w)
		}
	}
	fmab, _ := im.store.Get(context.Background(), []string{"Q437808"})
	if len(fmab) != 1 || fmab[0].Kind != KindAnime || fmab[0].IDs.MAL != "5114" || fmab[0].Facts.Episodes != 64 {
		t.Errorf("Fullmetal Alchemist: Brotherhood = %+v", fmab)
	}
	for name, id := range map[string]string{"сталкер 2": "", "Stalker 2": "Q10865101", "silksong": "Q63294487", "Интерстеллар": "Q13417189"} {
		got := lookup(t, im.store, Query{Names: []string{name}})
		if id == "" && len(got) != 0 || id != "" && !slices.Equal(got, []string{id}) {
			t.Errorf("%s = %v, want %s", name, got, id)
		}
	}
	// "Hollow Knight: Silksong" has no English label, only the one for all languages.
	if s, _ := im.store.Get(context.Background(), []string{"Q63294487"}); len(s) != 1 || s[0].TitleEN != "Hollow Knight: Silksong" {
		t.Errorf("a label for all languages is not used: %+v", s)
	}
	want(t, "RE4", lookup(t, im.store, Query{Names: []string{"Resident Evil 4"}, Kind: KindGames}), "Q275950", "Q112231148")
}

func TestWikidataSkipsPeople(t *testing.T) {
	f := newFakeSPARQL(t)
	f.useRealAnswer(t)
	im := f.importer(dbtest.New(t))
	if _, err := im.Wikidata(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := lookup(t, im.store, Query{Names: []string{"Christopher Nolan", "Кристофер Нолан"}}); len(got) != 0 {
		t.Errorf("a person is in the catalogue: %v", got)
	}
}

func TestEntityToItem(t *testing.T) {
	for name, tc := range map[string]struct {
		in   entity
		kind Kind // "" = left out
	}{
		"steam wins over class":      {entity{"label.en": {"X"}, "steam": {"1"}, "class": {"Q11424"}}, KindGames},
		"gog only":                   {entity{"label.en": {"X"}, "gog": {"game/x"}}, KindGames},
		"malformed steam id":         {entity{"label.en": {"X"}, "steam": {"x1"}}, ""},
		"anime film":                 {entity{"label.en": {"X"}, "mal": {"1"}, "class": {"Q11424"}}, KindAnime},
		"anime series without MAL":   {entity{"label.en": {"X"}, "kinopoisk": {"1"}, "class": {"Q63952888"}}, KindAnime},
		"film":                       {entity{"label.en": {"X"}, "kinopoisk": {"1"}, "class": {"Q1", "Q11424"}}, KindMovies},
		"series":                     {entity{"label.en": {"X"}, "imdb": {"tt1"}, "class": {"Q1259759"}}, KindSeries},
		"episode":                    {entity{"label.en": {"X"}, "imdb": {"tt1"}, "class": {"Q21191270"}}, ""},
		"console game without an id": {entity{"label.en": {"X"}, "class": {"Q7889"}}, KindGames},
		"film without an id":         {entity{"label.en": {"X"}, "class": {"Q11424"}}, ""},
		"no title":                   {entity{"steam": {"1"}}, ""},
	} {
		got, ok := itemFrom("Q5", tc.in)
		if ok != (tc.kind != "") || ok && got.Kind != tc.kind {
			t.Errorf("%s: kind %q, %v, want %q", name, got.Kind, ok, tc.kind)
		}
	}

	got, _ := itemFrom("Q5", entity{"label.ru": {"Икс"}, "steam": {"499450", "292030", "bad"}, "gog": {"game/x_deluxe", "game/x"},
		"date":    {"http://www.wikidata.org/.well-known/genid/1", "2016-01-01T00:00:00Z", "2015-05-19T00:00:00Z", "0001-01-01T00:00:00Z"},
		"seconds": {"23.0", "6600.0"}, "episodes": {"12.0", "24.0"}, "seasons": {"-1", "1e12"}, "alias": {"b", "a"}})
	if got.IDs != (IDs{Steam: "292030", GOG: "game/x"}) || !slices.Equal(got.MoreIDs, []IDs{{Steam: "499450"}, {GOG: "game/x_deluxe"}}) {
		t.Errorf("ids = %+v, more = %+v", got.IDs, got.MoreIDs)
	}
	if got.Facts.Year != 2015 || got.Facts.RuntimeMin != 1 || got.Facts.Episodes != 24 || got.Facts.Seasons != 0 {
		t.Errorf("facts = %+v", got.Facts)
	}
	if got.Title() != "Икс" {
		t.Errorf("title = %q", got.Title())
	}
}

func TestExclusives(t *testing.T) {
	game := func(platforms ...string) entity {
		return entity{"label.en": {"X"}, "class": {"Q7889"}, "platform": platforms}
	}
	with := func(e entity, key, value string) entity { e[key] = []string{value}; return e }
	for name, tc := range map[string]struct {
		in   entity
		want string
	}{
		"Bloodborne":                {game("Q5014725"), "playstation"},
		"The Last of Us, PS3 + PS4": {game("Q10683", "Q5014725"), "playstation"},
		"Forza Horizon 2":           {game("Q48263", "Q13361286"), "xbox"},
		"both families":             {game("Q5014725", "Q13361286"), ""},
		"God of War, with Windows":  {game("Q5014725", "Q1406"), ""},
		"Windows first":             {game("Q1406", "Q5014725"), ""},
		"a platform left unsaid":    {game("Q5014725", ""), ""},
		"Nintendo Switch":           {game("Q19610114"), ""},
		"unknown platforms":         {game(), ""},
		"on Steam all the same":     {with(game("Q5014725"), "steam", "1"), ""},
		"a film":                    {entity{"label.en": {"X"}, "imdb": {"tt1"}, "class": {"Q11424"}, "platform": {"Q5014725"}}, ""},
	} {
		if got, ok := itemFrom("Q5", tc.in); !ok || got.Facts.Exclusive != tc.want {
			t.Errorf("%s: exclusive %q, %v, want %q", name, got.Facts.Exclusive, ok, tc.want)
		}
	}
	if q := batchQuery([]uint64{1}); !strings.Contains(q, "wdt:P400") {
		t.Error("the platforms are not asked for")
	}
}

// "Some value" without saying which arrives as an address: it must not become a title.
func TestParseBatchDropsBlankNodes(t *testing.T) {
	got, err := parseBatch(strings.NewReader("i,p,v\r\n" + entityPrefix + "Q5,orig,http://www.wikidata.org/.well-known/genid/1f\r\n" +
		entityPrefix + "Q5,steam,1\r\n" + entityPrefix + "Q6,alias,\"Нолан, \"\"К\"\"\"\r\n"))
	want := map[uint64]entity{5: {"steam": {"1"}}, 6: {"alias": {`Нолан, "К"`}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("parseBatch = %v, %v, want %v", got, err, want)
	}
}

func TestQueriesTakeItemIDsOnly(t *testing.T) {
	for _, bad := range []string{"", "Q", "Q1x", "q1", "Q1 }", "Q1\n", "P31", "Q99999999999999999999999"} {
		if id, ok := parseQID(bad); ok {
			t.Errorf("%q accepted as item %d", bad, id)
		}
	}
	if q := batchQuery([]uint64{1, 22}); !strings.Contains(q, "VALUES ?i { wd:Q1 wd:Q22 }") {
		t.Errorf("batch query: %s", q)
	}
}
