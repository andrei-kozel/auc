package catalog

import (
	"slices"
	"testing"

	"auc/backend/internal/auction"
)

func TestLinksAreBuiltFromIDs(t *testing.T) {
	got := Item{IDs: IDs{Steam: "1030300", IMDb: "tt1", Kinopoisk: "447301", MAL: "5114"}}.Links()
	want := []auction.Link{
		{Kind: "steam", URL: "https://store.steampowered.com/app/1030300"},
		{Kind: "imdb", URL: "https://www.imdb.com/title/tt1/"},
		{Kind: "kinopoisk", URL: "https://www.kinopoisk.ru/film/447301/"},
		{Kind: "mal", URL: "https://myanimelist.net/anime/5114"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}

	got = Item{IDs: IDs{Epic: "among-us", GOG: "game/darksiders_iii"}}.Links()
	want = []auction.Link{
		{Kind: "epic", URL: "https://store.epicgames.com/p/among-us"},
		{Kind: "gog", URL: "https://www.gog.com/game/darksiders_iii"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}
}

// A4: an id that is not exactly an id of its store never becomes a link.
func TestLinksRefuseOddIDs(t *testing.T) {
	bad := IDs{
		Steam: "10/../../evil", Epic: "x?u=https://evil.example", GOG: "game/../x",
		IMDb: "nm0634240", Kinopoisk: "12 3", MAL: "5114#x",
	}
	if got := (Item{IDs: bad}).Links(); len(got) != 0 {
		t.Errorf("links from malformed ids: %v", got)
	}
	if got := (Item{IDs: IDs{Steam: "1\n", IMDb: "tt1\n"}}).Links(); len(got) != 0 {
		t.Errorf("links from ids with a line break: %v", got)
	}
}

func TestParseLink(t *testing.T) {
	for url, want := range map[string]storeID{
		"https://store.steampowered.com/app/1030300":                         {"steam", "1030300"},
		"https://store.steampowered.com/app/1030300/Silksong/?l=russian#x":   {"steam", "1030300"},
		"store.steampowered.com/app/1030300":                                 {"steam", "1030300"},
		"HTTP://Store.SteamPowered.com/agecheck/app/1030300/":                {"steam", "1030300"},
		"https://store.epicgames.com/en-US/p/among-us":                       {"epic", "among-us"},
		"https://store.epicgames.com/p/among-us":                             {"epic", "among-us"},
		"https://www.epicgames.com/store/ru/p/among-us":                      {"epic", "among-us"},
		"https://www.gog.com/en/game/darksiders_iii":                         {"gog", "game/darksiders_iii"},
		"https://www.gog.com/game/darksiders_iii":                            {"gog", "game/darksiders_iii"},
		"https://m.imdb.com/title/TT0816692/?ref_=x":                         {"imdb", "tt0816692"},
		"https://www.imdb.com/de/title/tt0816692/":                           {"imdb", "tt0816692"},
		"https://www.kinopoisk.ru/film/258687/":                              {"kinopoisk", "258687"},
		"https://www.kinopoisk.ru/series/404900/?utm=1":                      {"kinopoisk", "404900"},
		"https://myanimelist.net/anime/5114/Fullmetal_Alchemist_Brotherhood": {"mal", "5114"},
	} {
		if got, ok := parseLink(url); !ok || got != want {
			t.Errorf("parseLink(%q) = %v, %v, want %v", url, got, ok, want)
		}
	}
	for _, url := range []string{
		"", "hello", "https://store.steampowered.com/bundle/1/", "https://evil.example/app/1030300",
		"https://store.steampowered.com.evil.example/app/1", "javascript:alert(1)", "ftp://store.steampowered.com/app/1",
		"https://www.imdb.com/name/nm0634240/", "https://%zz",
	} {
		if got, ok := parseLink(url); ok {
			t.Errorf("parseLink(%q) = %v, want none", url, got)
		}
	}
}
