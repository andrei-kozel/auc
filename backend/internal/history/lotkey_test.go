package history

import (
	"strings"
	"testing"

	"auc/backend/internal/auction"
)

func lk(kind, url string) auction.Link { return auction.Link{Kind: auction.LinkKind(kind), URL: url} }

func TestLotKey(t *testing.T) {
	long := strings.Repeat("очень длинное название ", 20)
	tests := []struct {
		name string
		lot  auction.Lot
		want string
	}{
		// stores reduce to an id
		{"steam with slug", auction.Lot{Name: "Silksong", Links: []auction.Link{lk("steam", "https://store.steampowered.com/app/1030300/Hollow_Knight_Silksong/")}}, "steam:1030300"},
		{"steam without slug", auction.Lot{Name: "Hollow Knight Silksong", Links: []auction.Link{lk("steam", "https://store.steampowered.com/app/1030300")}}, "steam:1030300"},
		{"steam http, upper-case host, query", auction.Lot{Links: []auction.Link{lk("steam", "HTTP://Store.SteamPowered.com/app/1030300/?l=russian#reviews")}}, "steam:1030300"},
		{"steam non-app page", auction.Lot{Links: []auction.Link{lk("steam", "https://store.steampowered.com/bundle/123/")}}, "url:store.steampowered.com/bundle/123"},
		{"myanimelist", auction.Lot{Links: []auction.Link{lk("mal", "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood")}}, "mal:5114"},
		{"myanimelist www", auction.Lot{Links: []auction.Link{lk("mal", "https://www.myanimelist.net/anime/5114")}}, "mal:5114"},
		{"shikimori z-prefixed id", auction.Lot{Links: []auction.Link{lk("shikimori", "https://shikimori.one/animes/z5114-fullmetal-alchemist-brotherhood")}}, "shikimori:5114"},
		{"shikimori other domain, plain id", auction.Lot{Links: []auction.Link{lk("shikimori", "https://shikimori.me/animes/5114-fullmetal-alchemist-brotherhood")}}, "shikimori:5114"},
		{"imdb", auction.Lot{Links: []auction.Link{lk("imdb", "https://www.imdb.com/title/tt0111161/")}}, "imdb:tt0111161"},
		{"imdb mobile with query", auction.Lot{Links: []auction.Link{lk("imdb", "https://m.imdb.com/title/tt0111161/?ref_=nv_sr_1")}}, "imdb:tt0111161"},
		{"imdb upper-case id", auction.Lot{Links: []auction.Link{lk("imdb", "https://www.imdb.com/title/TT0111161/reviews")}}, "imdb:tt0111161"},
		{"tmdb movie with slug", auction.Lot{Links: []auction.Link{lk("tmdb", "https://www.themoviedb.org/movie/550-fight-club")}}, "tmdb:movie:550"},
		{"tmdb tv", auction.Lot{Links: []auction.Link{lk("tmdb", "https://www.themoviedb.org/tv/1399-game-of-thrones?language=ru")}}, "tmdb:tv:1399"},
		{"tmdb person is a plain url", auction.Lot{Links: []auction.Link{lk("tmdb", "https://www.themoviedb.org/person/287")}}, "url:themoviedb.org/person/287"},
		{"youtu.be", auction.Lot{Links: []auction.Link{lk("youtube", "https://youtu.be/dQw4w9WgXcQ?t=42")}}, "youtube:dQw4w9WgXcQ"},
		{"youtube watch", auction.Lot{Links: []auction.Link{lk("youtube", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PL1")}}, "youtube:dQw4w9WgXcQ"},
		{"youtube mobile watch", auction.Lot{Links: []auction.Link{lk("youtube", "https://m.youtube.com/watch?feature=share&v=dQw4w9WgXcQ")}}, "youtube:dQw4w9WgXcQ"},
		{"youtube watch without v", auction.Lot{Links: []auction.Link{lk("youtube", "https://www.youtube.com/watch?list=PL1")}}, "url:youtube.com/watch"},
		// any other URL
		{"other url: query, fragment, trailing slash dropped", auction.Lot{Links: []auction.Link{lk("other", "https://Example.COM/Games/Elden-Ring/?utm=1#top")}}, "url:example.com/Games/Elden-Ring"},
		{"other url: default port dropped", auction.Lot{Links: []auction.Link{lk("other", "https://example.com:443/x")}}, "url:example.com/x"},
		{"other url: other port kept", auction.Lot{Links: []auction.Link{lk("other", "http://example.com:8080/x")}}, "url:example.com:8080/x"},
		{"other url: root path", auction.Lot{Links: []auction.Link{lk("other", "https://www.kinopoisk.ru/")}}, "url:kinopoisk.ru"},
		// which link is first
		{"links sorted by kind then url", auction.Lot{Links: []auction.Link{
			lk("steam", "https://store.steampowered.com/app/1030300/"),
			lk("other", "https://hollowknightsilksong.com/"),
		}}, "url:hollowknightsilksong.com"},
		{"same kind sorted by url", auction.Lot{Links: []auction.Link{
			lk("tmdb", "https://www.themoviedb.org/movie/603"),
			lk("tmdb", "https://www.themoviedb.org/movie/550"),
		}}, "tmdb:movie:550"},
		{"non-http first link skipped", auction.Lot{Name: "x", Links: []auction.Link{
			lk("a", "ftp://files.example.com/game"),
			lk("b", "https://store.steampowered.com/app/70/"),
		}}, "steam:70"},
		{"no usable link falls back to the name", auction.Lot{Name: "Half-Life", Links: []auction.Link{lk("a", "mailto:x@example.com")}}, "name:half life"},
		// names
		{"name: case and punctuation", auction.Lot{Name: "Hollow Knight: Silksong!!"}, "name:hollow knight silksong"},
		{"name: other spelling, same key", auction.Lot{Name: "  hollow-knight   SILKSONG "}, "name:hollow knight silksong"},
		{"name: ё → е", auction.Lot{Name: "Ёлки 2"}, "name:елки 2"},
		{"name: decomposed ё", auction.Lot{Name: "Ёлки 2"}, "name:елки 2"},
		{"name: NFKC full-width", auction.Lot{Name: "ＤＯＯＭ　Eternal"}, "name:doom eternal"},
		{"name: ligature and superscript", auction.Lot{Name: "ﬁnal fantasy Ⅻ"}, "name:final fantasy xii"},
		{"name: emoji only between words", auction.Lot{Name: "Stardew 🌾 Valley"}, "name:stardew valley"},
		{"name: Japanese kept", auction.Lot{Name: "進撃の巨人"}, "name:進撃の巨人"},
		{"name: digits kept", auction.Lot{Name: "Fallout 76"}, "name:fallout 76"},
		{"empty name: lot id", auction.Lot{ID: "lot-1", Name: "  !!! "}, "lot:lot-1"},
		{"no name, no links", auction.Lot{ID: "lot-2"}, "lot:lot-2"},
		{"long name hashed", auction.Lot{Name: long}, "sha256:"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := LotKey(tc.lot)
			if tc.want == "sha256:" {
				if !strings.HasPrefix(got, "sha256:") || len(got) != len("sha256:")+64 {
					t.Fatalf("LotKey = %q, want a sha256 key", got)
				}
				if LotKey(tc.lot) != got {
					t.Fatal("hashed key is not stable")
				}
				return
			}
			if got != tc.want {
				t.Fatalf("LotKey = %q, want %q", got, tc.want)
			}
			if len(got) > MaxLotKeyBytes {
				t.Fatalf("key is %d bytes", len(got))
			}
		})
	}
}

// The acceptance examples of m5-design §2.3: two "Silksong" spellings with the same Steam
// link are one lot; a Steam URL with and without a slug is one lot.
func TestLotKeySameLot(t *testing.T) {
	a := auction.Lot{ID: "1", Name: "Silksong", Links: []auction.Link{lk("steam", "https://store.steampowered.com/app/1030300/Hollow_Knight_Silksong/")}}
	b := auction.Lot{ID: "2", Name: "Hollow Knight: Silksong", Links: []auction.Link{lk("steam", "https://store.steampowered.com/app/1030300")}}
	if LotKey(a) != LotKey(b) {
		t.Fatalf("%q != %q", LotKey(a), LotKey(b))
	}
	if LotKey(auction.Lot{ID: "1"}) == LotKey(auction.Lot{ID: "2"}) {
		t.Fatal("empty lots must never merge")
	}
}

func TestLotKeyLengthBound(t *testing.T) {
	url := "https://example.com/" + strings.Repeat("a", 400)
	got := LotKey(auction.Lot{Links: []auction.Link{lk("other", url)}})
	if !strings.HasPrefix(got, "sha256:") || len(got) > MaxLotKeyBytes {
		t.Fatalf("LotKey = %q", got)
	}
	exact := "name:" + strings.Repeat("a", MaxLotKeyBytes-len("name:"))
	if got := LotKey(auction.Lot{Name: strings.Repeat("A", MaxLotKeyBytes-len("name:"))}); got != exact {
		t.Fatalf("a key of exactly %d bytes must be kept, got %q", MaxLotKeyBytes, got)
	}
}
