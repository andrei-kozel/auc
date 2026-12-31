package catalog

import (
	"net/url"
	"regexp"
	"strings"

	"auc/backend/internal/auction"
)

// Stores and databases with ids, as in the JSON keys of IDs, Facts.Stores and catalog_ids.
const (
	storeSteam     = "steam"
	storeEpic      = "epic"
	storeGOG       = "gog"
	storeIMDb      = "imdb"
	storeKinopoisk = "kinopoisk"
	storeMAL       = "mal"
)

// storeID is one id at one store.
type storeID struct{ store, id string }

// stores lists the stores in the order links are shown. pattern is the whole form of an id;
// anything else is dropped on import and never becomes a link (A4). \z, because $ would
// accept a trailing line break.
var stores = []struct {
	name           string
	pattern        *regexp.Regexp
	prefix, suffix string // of the link
}{
	{storeSteam, regexp.MustCompile(`^[1-9][0-9]{0,9}\z`), "https://store.steampowered.com/app/", ""},
	{storeEpic, regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,199}\z`), "https://store.epicgames.com/p/", ""},
	{storeGOG, regexp.MustCompile(`^(?:game|movie)/[a-z0-9_]{1,200}\z`), "https://www.gog.com/", ""},
	{storeIMDb, regexp.MustCompile(`^tt[0-9]{1,10}\z`), "https://www.imdb.com/title/", "/"},
	{storeKinopoisk, regexp.MustCompile(`^[1-9][0-9]{0,9}\z`), "https://www.kinopoisk.ru/film/", "/"},
	{storeMAL, regexp.MustCompile(`^[1-9][0-9]{0,9}\z`), "https://myanimelist.net/anime/", ""},
}

// field is the id of the named store.
func (ids *IDs) field(store string) *string {
	switch store {
	case storeSteam:
		return &ids.Steam
	case storeEpic:
		return &ids.Epic
	case storeGOG:
		return &ids.GOG
	case storeIMDb:
		return &ids.IMDb
	case storeKinopoisk:
		return &ids.Kinopoisk
	case storeMAL:
		return &ids.MAL
	}
	panic("catalog: unknown store " + store)
}

// list returns the well-formed ids in the order of stores.
func (ids IDs) list() []storeID {
	var out []storeID
	for _, s := range stores {
		if id := *ids.field(s.name); s.pattern.MatchString(id) {
			out = append(out, storeID{s.name, id})
		}
	}
	return out
}

// Links are the item's pages, built from its ids: Steam, Epic, GOG, IMDb, Kinopoisk,
// MyAnimeList. An id that does not look like one of its store gives no link.
func (i Item) Links() []auction.Link {
	var out []auction.Link
	for _, s := range stores {
		if id := *i.IDs.field(s.name); s.pattern.MatchString(id) {
			out = append(out, auction.Link{Kind: auction.LinkKind(s.name), URL: s.prefix + id + s.suffix})
		}
	}
	return out
}

// linkPaths find an id in the path of a store's page.
var linkPaths = map[string]struct {
	store string
	path  *regexp.Regexp
}{
	"store.steampowered.com": {storeSteam, regexp.MustCompile(`^/(?:agecheck/)?app/([0-9]+)(?:/|$)`)},
	"store.epicgames.com":    {storeEpic, regexp.MustCompile(`^/(?:[a-z]{2}(?:-[a-z0-9]+)*/)?p/([a-z0-9_-]+)(?:/|$)`)},
	"epicgames.com":          {storeEpic, regexp.MustCompile(`^/store/(?:[a-z]{2}(?:-[a-z0-9]+)*/)?p/([a-z0-9_-]+)(?:/|$)`)},
	"gog.com":                {storeGOG, regexp.MustCompile(`^/(?:[a-z]{2}(?:-[a-z]+)*/)?((?:game|movie)/[a-z0-9_]+)(?:/|$)`)},
	"imdb.com":               {storeIMDb, regexp.MustCompile(`^/(?:[a-z]{2}(?:-[a-z]+)*/)?title/(tt[0-9]+)(?:/|$)`)},
	"kinopoisk.ru":           {storeKinopoisk, regexp.MustCompile(`^/(?:film|series)/([0-9]+)(?:/|$)`)},
	"myanimelist.net":        {storeMAL, regexp.MustCompile(`^/anime/([0-9]+)(?:/|$)`)},
}

// parseLink reads the store id from a link to a title's page. The scheme may be missing, as
// people type links in chat.
func parseLink(raw string) (storeID, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return storeID{}, false
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(strings.TrimPrefix(host, "www."), "m.")
	p, ok := linkPaths[host]
	if !ok {
		return storeID{}, false
	}
	m := p.path.FindStringSubmatch(strings.ToLower(u.Path))
	if m == nil {
		return storeID{}, false
	}
	return storeID{p.store, m[1]}, true
}
