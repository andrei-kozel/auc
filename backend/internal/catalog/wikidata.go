package catalog

import (
	"bufio"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"auc/backend/internal/auction"
)

const (
	entityPrefix  = "http://www.wikidata.org/entity/"
	blankNode     = "http://www.wikidata.org/.well-known/genid/" // "some value", without saying which
	wikidataBatch = 400
)

// classKinds maps "instance of" (P31) to the kind of a title without a game or MyAnimeList id.
// These are the classes of released titles with 20 or more Kinopoisk ids on 2026-12-31;
// seasons, episodes and planned films are left out.
var classKinds = map[string]Kind{
	"Q11424":     KindMovies, // film
	"Q24862":     KindMovies, // short film
	"Q506240":    KindMovies, // television film
	"Q98701476":  KindMovies, // television film broadcast in two parts
	"Q202866":    KindMovies, // animated film
	"Q17517379":  KindMovies, // animated short film
	"Q98807719":  KindMovies, // animated television film
	"Q226730":    KindMovies, // silent film
	"Q20667187":  KindMovies, // silent short film
	"Q7751682":   KindMovies, // serial film
	"Q1261214":   KindMovies, // television special
	"Q123126551": KindMovies, // animated television special
	"Q7697093":   KindMovies, // television play

	"Q5398426":   KindSeries, // television series
	"Q1259759":   KindSeries, // miniseries
	"Q117467246": KindSeries, // animated television series
	"Q15416":     KindSeries, // television program
	"Q526877":    KindSeries, // web series
	"Q117467240": KindSeries, // animated web series

	"Q63952888":  KindAnime, // anime television series
	"Q20650540":  KindAnime, // anime film
	"Q117209498": KindAnime, // anime short film
	"Q113687694": KindAnime, // original video animation series
	"Q220898":    KindAnime, // original video animation
	"Q113671041": KindAnime, // original net animation series
}

// consoles maps the platforms (P400) of one family. A platform that is not here, such as
// Windows or a console of another maker, means the game is no exclusive.
var consoles = map[string]string{
	"Q10677":     auction.ExclusivePlayStation, // PlayStation
	"Q10680":     auction.ExclusivePlayStation, // PlayStation 2
	"Q10683":     auction.ExclusivePlayStation, // PlayStation 3
	"Q5014725":   auction.ExclusivePlayStation, // PlayStation 4
	"Q26906780":  auction.ExclusivePlayStation, // PlayStation 4 Pro
	"Q63184502":  auction.ExclusivePlayStation, // PlayStation 5
	"Q170325":    auction.ExclusivePlayStation, // PlayStation Portable
	"Q188808":    auction.ExclusivePlayStation, // PlayStation Vita
	"Q16011703":  auction.ExclusivePlayStation, // PlayStation VR
	"Q107944338": auction.ExclusivePlayStation, // PlayStation VR2

	"Q132020":   auction.ExclusiveXbox, // Xbox
	"Q48263":    auction.ExclusiveXbox, // Xbox 360
	"Q13361286": auction.ExclusiveXbox, // Xbox One
	"Q66712869": auction.ExclusiveXbox, // Xbox One S
	"Q30700179": auction.ExclusiveXbox, // Xbox One X
	"Q98973368": auction.ExclusiveXbox, // Xbox Series X and Series S
	"Q64513817": auction.ExclusiveXbox, // Xbox Series X
	"Q98967383": auction.ExclusiveXbox, // Xbox Series S
}

const (
	filmClass = "Q11424"
	gameClass = "Q7889" // video game
)

// listPatterns select the items to import: everything with an id of a store, Kinopoisk or
// MyAnimeList, and films and series with an IMDb id. IMDb ids are asked for by class, because
// most belong to people and a query over all of them runs out of time. Films get their own
// query: they alone took 24 s of the service's 60 on 2026-12-31. Video games with a page on any
// Wikimedia site come too, without a store id: console exclusives (35,312 on 2026-12-31).
func listPatterns() []string {
	out := []string{"?i wdt:P31 wd:" + gameClass + " ; wikibase:sitelinks ?v FILTER(?v > 0)", "?i wdt:P1733 ?v", "?i wdt:P6278 ?v", "?i wdt:P2725 ?v", "?i wdt:P2603 ?v", "?i wdt:P4086 ?v",
		"?i wdt:P31 wd:" + filmClass + " ; wdt:P345 ?v"}
	var classes strings.Builder
	for _, c := range slices.Sorted(maps.Keys(classKinds)) {
		if c != filmClass {
			classes.WriteString(" wd:" + c)
		}
	}
	return append(out, "VALUES ?c {"+classes.String()+" } ?i wdt:P31 ?c ; wdt:P345 ?v")
}

// listQuery lists the ids of items matching pattern, only those changed since when it is set.
func listQuery(pattern string, since time.Time) string {
	q := "SELECT DISTINCT ?i WHERE { " + pattern
	if !since.IsZero() {
		q += ` . ?i schema:dateModified ?d FILTER(?d >= "` + since.UTC().Format("2006-01-02T15:04:05Z") + `"^^xsd:dateTime)`
	}
	return q + " }"
}

// batchQuery reads everything about the items as (item, key, value) rows. One row per value
// keeps items with several ids, titles and dates from multiplying, and needs no separator.
// Labels in "mul" stand for all languages; many items have no English one beside it. Lengths
// come in seconds whatever unit the editor chose. ids are numbers, so nothing from outside
// reaches the query text.
func batchQuery(ids []uint64) string {
	var b strings.Builder
	b.WriteString("SELECT ?i ?p ?v WHERE {\n VALUES ?i {")
	for _, id := range ids {
		b.WriteString(" wd:" + qid(id))
	}
	b.WriteString(` }
 { VALUES (?p ?prop) { ("steam" wdt:P1733) ("epic" wdt:P6278) ("gog" wdt:P2725) ("imdb" wdt:P345) ("kinopoisk" wdt:P2603) ("mal" wdt:P4086)
   ("orig" wdt:P1476) ("date" wdt:P577) ("start" wdt:P580) ("episodes" wdt:P1113) ("seasons" wdt:P2437) ("links" wikibase:sitelinks) } ?i ?prop ?v }
 UNION { ?i wdt:P31 ?c BIND("class" AS ?p) BIND(STRAFTER(STR(?c),"/entity/") AS ?v) }
 UNION { ?i wdt:P400 ?c BIND("platform" AS ?p) BIND(STRAFTER(STR(?c),"/entity/") AS ?v) }
 UNION { VALUES (?p ?l) { ("label.en" "en") ("label.ru" "ru") ("label.mul" "mul") } ?i rdfs:label ?v FILTER(LANG(?v)=?l) }
 UNION { ?i skos:altLabel ?v FILTER(LANG(?v) IN ("en","ru","mul")) BIND("alias" AS ?p) }
 UNION { ?i wdt:P136 ?g . ?g rdfs:label ?v FILTER(LANG(?v)="en") BIND("genre" AS ?p) }
 UNION { ?i wdt:P404 ?m . ?m rdfs:label ?v FILTER(LANG(?v)="en") BIND("mode" AS ?p) }
 UNION { ?i p:P2047 ?s . ?s a wikibase:BestRank ; psn:P2047/wikibase:quantityAmount ?v BIND("seconds" AS ?p) }
}`)
	return b.String()
}

// batchKeys are the values of ?p in batchQuery.
var batchKeys = map[string]bool{
	storeSteam: true, storeEpic: true, storeGOG: true, storeIMDb: true, storeKinopoisk: true, storeMAL: true,
	"orig": true, "date": true, "start": true, "episodes": true, "seasons": true, "links": true, "class": true, "platform": true,
	"label.en": true, "label.ru": true, "label.mul": true, "alias": true, "genre": true, "mode": true, "seconds": true,
}

// entity holds an item's values by key.
type entity map[string][]string

// Wikidata imports titles from Wikidata and returns how many it stored: all of them the first
// time, then those changed since the last import.
func (im *Importer) Wikidata(ctx context.Context) (int, error) {
	if im.opts.ContactURL == "" {
		return 0, ErrNoContact
	}
	return im.run(ctx, SourceWikidata, im.wikidata)
}

func (im *Importer) wikidata(ctx context.Context, r *syncRun) error {
	var ids []uint64
	for _, p := range listPatterns() {
		list, err := im.listIDs(ctx, r, listQuery(p, r.since))
		if err != nil {
			return err
		}
		ids = append(ids, list...)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 && r.since.IsZero() {
		return errors.New("the query service listed no items")
	}
	total := len(ids)
	if r.last != "" {
		last, ok := parseQID(r.last)
		if !ok {
			return fmt.Errorf("cursor %q is not an item id", r.last)
		}
		i, found := slices.BinarySearch(ids, last)
		if found {
			i++
		}
		ids = ids[i:]
	}
	if err := r.listed(ctx, total, total-len(ids)); err != nil {
		return err
	}
	im.opts.Logger.InfoContext(ctx, "catalogue: items listed", "source", r.source, "items", total, "left", len(ids))

	n := 0
	for batch := range slices.Chunk(ids, wikidataBatch) {
		items, err := im.readBatch(ctx, r, batch)
		if err != nil {
			return err
		}
		if err := im.store.Upsert(ctx, items); err != nil {
			return err
		}
		if err := r.done(ctx, qid(batch[len(batch)-1]), len(batch), len(items)); err != nil {
			return err
		}
		if n++; n%50 == 0 {
			im.opts.Logger.InfoContext(ctx, "catalogue import", "source", r.source, "batches", n, "stored", r.stored)
		}
	}
	return nil
}

func (im *Importer) sparql(ctx context.Context, r *syncRun, query string, read func(io.Reader) error) error {
	form := url.Values{"query": {query}}.Encode()
	return im.fetch(ctx, r, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, im.opts.SPARQLURL, strings.NewReader(form))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "text/csv")
		return req, nil
	}, read)
}

func (im *Importer) listIDs(ctx context.Context, r *syncRun, query string) ([]uint64, error) {
	var ids []uint64
	err := im.sparql(ctx, r, query, func(body io.Reader) (err error) {
		ids, err = parseIDs(body)
		return err
	})
	return ids, err
}

func (im *Importer) readBatch(ctx context.Context, r *syncRun, ids []uint64) ([]NamedItem, error) {
	var entities map[uint64]entity
	err := im.sparql(ctx, r, batchQuery(ids), func(body io.Reader) (err error) {
		entities, err = parseBatch(body)
		return err
	})
	if err != nil {
		return nil, err
	}
	var items []NamedItem
	for _, id := range ids {
		if e, ok := entities[id]; ok {
			if item, ok := itemFrom(qid(id), e); ok {
				items = append(items, item)
			}
		}
	}
	return items, nil
}

// parseIDs reads a list answer. The service answers 200 before it is done and appends an
// error text when it runs out of time, so any line that is not an item fails the whole list.
func parseIDs(body io.Reader) ([]uint64, error) {
	sc := bufio.NewScanner(body)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "i" {
		return nil, cmp.Or(sc.Err(), errors.New("the id list has no header"))
	}
	var ids []uint64
	for sc.Scan() {
		id, ok := parseEntity(strings.TrimRight(sc.Text(), "\r"))
		if !ok {
			return nil, fmt.Errorf("the id list breaks off after %d items", len(ids))
		}
		ids = append(ids, id)
	}
	return ids, sc.Err()
}

// parseBatch reads the answer to batchQuery, as strictly as parseIDs.
func parseBatch(body io.Reader) (map[uint64]entity, error) {
	cr := csv.NewReader(body)
	cr.FieldsPerRecord = 3
	cr.ReuseRecord = true
	head, err := cr.Read()
	if err != nil || !slices.Equal(head, []string{"i", "p", "v"}) {
		return nil, cmp.Or(err, errors.New("the batch has no header"))
	}
	out := map[uint64]entity{}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the batch breaks off after %d items: %w", len(out), err)
		}
		id, ok := parseEntity(rec[0])
		if !ok || !batchKeys[rec[1]] {
			return nil, fmt.Errorf("the batch has a row that was not asked for after %d items", len(out))
		}
		if strings.HasPrefix(rec[2], blankNode) {
			continue
		}
		if out[id] == nil {
			out[id] = entity{}
		}
		out[id][rec[1]] = append(out[id][rec[1]], rec[2])
	}
}

var qidPattern = regexp.MustCompile(`^Q[0-9]+$`)

func qid(id uint64) string { return "Q" + strconv.FormatUint(id, 10) }

func parseQID(s string) (uint64, bool) {
	if !qidPattern.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s[1:], 10, 64)
	return n, err == nil
}

func parseEntity(s string) (uint64, bool) {
	id, ok := strings.CutPrefix(s, entityPrefix)
	if !ok {
		return 0, false
	}
	return parseQID(id)
}

// itemFrom maps an item; false when it is not a title we keep: no title, no usable id (but a
// video game needs none), or a
// person, season, episode and the like.
func itemFrom(id string, e entity) (NamedItem, bool) {
	ids, more := idsFrom(e)
	kind := kindFrom(e, ids)
	if kind == "" {
		return NamedItem{}, false
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := slices.Sorted(slices.Values(e[k])); len(v) > 0 {
				return v[0]
			}
		}
		return ""
	}
	it := NamedItem{Item: Item{ID: id, Kind: kind, TitleEN: first("label.en", "label.mul"), TitleRU: first("label.ru"),
		TitleOrig: first("orig"), IDs: ids, Source: SourceWikidata, Popularity: number(first("links"))}, MoreIDs: more}
	if it.Title() == "" {
		return NamedItem{}, false
	}
	it.Names = slices.Concat(e["label.mul"], e["orig"], e["alias"])
	it.Facts = Facts{
		Genres: distinct(e["genre"]), Modes: distinct(e["mode"]), Year: firstYear(slices.Concat(e["date"], e["start"])),
		Episodes: maxNumber(e["episodes"]), Seasons: maxNumber(e["seasons"]), RuntimeMin: shortestMinutes(e["seconds"]),
	}
	for _, s := range []string{storeSteam, storeEpic, storeGOG} {
		if *ids.field(s) != "" {
			it.Facts.Stores = append(it.Facts.Stores, s)
		}
	}
	if kind == KindGames && len(it.Facts.Stores) == 0 {
		it.Facts.Exclusive = exclusiveOf(e["platform"])
	}
	return it, true
}

// exclusiveOf is the console family all platforms belong to; "" when there is none. A page at
// a PC store counts as another platform (itemFrom), because the platform list can lag behind.
func exclusiveOf(platforms []string) string {
	family := ""
	for i, p := range platforms {
		f := consoles[p]
		if f == "" || i > 0 && f != family {
			return ""
		}
		family = f
	}
	return family
}

func kindFrom(e entity, ids IDs) Kind {
	switch {
	case ids == (IDs{}):
		if slices.Contains(e["class"], gameClass) {
			return KindGames // a console exclusive: no page we could link to
		}
		return ""
	case ids.Steam != "" || ids.Epic != "" || ids.GOG != "":
		return KindGames
	case ids.MAL != "":
		return KindAnime
	}
	found := map[Kind]bool{}
	for _, c := range e["class"] {
		found[classKinds[c]] = true
	}
	for _, k := range []Kind{KindAnime, KindMovies, KindSeries} {
		if found[k] {
			return k
		}
	}
	return ""
}

// idsFrom picks the id to link at each store and returns the others separately. The shortest,
// then lowest one wins: on Steam that is the oldest app, on GOG the edition without a suffix.
func idsFrom(e entity) (IDs, []IDs) {
	var (
		ids  IDs
		more []IDs
	)
	for _, s := range stores {
		var valid []string
		for _, v := range e[s.name] {
			if s.pattern.MatchString(v) {
				valid = append(valid, v)
			}
		}
		slices.SortFunc(valid, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })
		for i, v := range slices.Compact(valid) {
			if i == 0 {
				*ids.field(s.name) = v
				continue
			}
			var other IDs
			*other.field(s.name) = v
			more = append(more, other)
		}
	}
	return ids, more
}

func distinct(in []string) []string { return slices.Compact(slices.Sorted(slices.Values(in))) }

// firstYear is the earliest year among dates like "2015-05-19T00:00:00Z"; 0 when unknown.
// Nothing here is older than film.
func firstYear(dates []string) int {
	year := 0
	for _, d := range dates {
		y, _, _ := strings.Cut(d, "-")
		if n, err := strconv.Atoi(y); err == nil && n >= 1870 && n <= 2200 && (year == 0 || n < year) {
			year = n
		}
	}
	return year
}

// number reads a count such as "62.0"; 0 when it is not a sensible one.
func number(s string) int {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f > 0 && f <= 1e6) {
		return 0
	}
	return int(math.Round(f))
}

func maxNumber(in []string) int {
	n := 0
	for _, s := range in {
		n = max(n, number(s))
	}
	return n
}

// shortestMinutes is the shortest of several cuts, at least a minute.
func shortestMinutes(seconds []string) int {
	shortest := 0
	for _, s := range seconds {
		if n := number(s); n > 0 && (shortest == 0 || n < shortest) {
			shortest = n
		}
	}
	if shortest == 0 {
		return 0
	}
	return max(1, (shortest+30)/60)
}
