// Package catalog is our own copy of game, film, series and anime titles with their store and
// database ids (docs/architecture/m6-design.md §4). It is filled from Wikidata (CC0) and
// Steam's app list, so looking up a title never calls an outside service.
package catalog

import (
	"cmp"
	"time"
)

// Kind is the type of a title. The values are the built-in auction types AI checks support.
type Kind string

// Kinds.
const (
	KindGames  Kind = "games"
	KindMovies Kind = "movies"
	KindSeries Kind = "series"
	KindAnime  Kind = "anime"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	return k == KindGames || k == KindMovies || k == KindSeries || k == KindAnime
}

// Facts are what the catalogue knows about a title. Zero values are unknown. The JSON keys are
// the fact keys an AI verdict may cite as its basis (m6-design §6).
type Facts struct {
	Genres     []string `json:"genres,omitempty"`
	Year       int      `json:"year,omitempty"`
	RuntimeMin int      `json:"runtimeMin,omitempty"` // a film, or one episode of a series
	Episodes   int      `json:"episodes,omitempty"`
	Seasons    int      `json:"seasons,omitempty"`
	Modes      []string `json:"modes,omitempty"`  // e.g. "single-player video game"
	Stores     []string `json:"stores,omitempty"` // stores with a known id; a missing one is unknown
	// Exclusive is auction.ExclusivePlayStation or ExclusiveXbox for a game that came out on
	// that family of consoles only. Empty when it is on anything else, or we do not know.
	Exclusive string `json:"exclusive,omitempty"`
}

// IDs are a title's ids at stores and databases; links are built from them (A4).
type IDs struct {
	Steam     string `json:"steam,omitempty"`
	Epic      string `json:"epic,omitempty"`
	GOG       string `json:"gog,omitempty"`
	IMDb      string `json:"imdb,omitempty"`
	Kinopoisk string `json:"kinopoisk,omitempty"`
	MAL       string `json:"mal,omitempty"`
}

// Item is one title.
type Item struct {
	ID         string // Wikidata id ("Q190525") or "steam:<app id>"
	Kind       Kind
	TitleEN    string
	TitleRU    string
	TitleOrig  string
	Facts      Facts
	IDs        IDs
	Popularity int    // number of Wikipedia articles
	Source     string // wikidata | steam
	UpdatedAt  time.Time
}

// Title is the name shown for the item: English, else the original, else Russian.
func (i Item) Title() string { return cmp.Or(i.TitleEN, i.TitleOrig, i.TitleRU) }
