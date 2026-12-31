package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/textnorm"
)

// Sources of items.
const (
	SourceWikidata = "wikidata"
	SourceSteam    = "steam"
)

const (
	// maxLookup is the most items Lookup returns.
	maxLookup = 5
	// maxNormBytes bounds a stored name (catalog_names_norm_len). Longer ones are left out:
	// nobody types them.
	maxNormBytes = 300
	// maxTitleRunes bounds a shown title: it becomes a lot's name.
	maxTitleRunes = auction.MaxLotNameLength
)

// Query asks for titles by name.
type Query struct {
	Names []string // any of these; compared by textnorm.Title
	Kind  Kind     // "" = any
	Year  int      // 0 = unknown
}

// NamedItem is an item to store with everything it can be found by.
type NamedItem struct {
	Item
	Names   []string // aliases; the item's titles are always added
	MoreIDs []IDs    // ids of further editions: ByLink finds them, Links leaves them out
}

// Store reads and writes the catalogue tables.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

const itemColumns = `i.id, i.kind, i.title_en, i.title_ru, i.title_orig, i.facts, i.ids, i.popularity, i.source, i.updated_at`

func scanItem(row pgx.CollectableRow) (Item, error) {
	var i Item
	err := row.Scan(&i.ID, &i.Kind, &i.TitleEN, &i.TitleRU, &i.TitleOrig, &i.Facts, &i.IDs, &i.Popularity, &i.Source, &i.UpdatedAt)
	return i, err
}

// Lookup returns at most five items with one of the names: those within a year of the asked
// one first, then the most popular. Titles that share a name all come back, so the caller
// sees that the name is ambiguous.
func (s *Store) Lookup(ctx context.Context, q Query) ([]Item, error) {
	var norms []string
	for _, n := range q.Names {
		if n = normName(n); n != "" {
			norms = append(norms, n)
		}
	}
	if len(norms) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+itemColumns+` FROM catalog_items i
		 WHERE i.id IN (SELECT item_id FROM catalog_names WHERE norm = ANY($1) AND ($2 = '' OR kind = $2))
		 ORDER BY ($3 > 0 AND coalesce(abs(i.year - $3) <= 1, false)) DESC, i.popularity DESC, i.id
		 LIMIT $4`, norms, string(q.Kind), q.Year, maxLookup)
	if err != nil {
		return nil, fmt.Errorf("catalog: look up a title: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanItem)
	if err != nil {
		return nil, fmt.Errorf("catalog: look up a title: %w", err)
	}
	return items, nil
}

// ByLink returns the item a store page belongs to; false when the link is not to a title we
// know. Of several items with the same store id the most popular one is returned.
func (s *Store) ByLink(ctx context.Context, url string) (Item, bool, error) {
	id, ok := parseLink(url)
	if !ok {
		return Item{}, false, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+itemColumns+` FROM catalog_ids c JOIN catalog_items i ON i.id = c.item_id
		 WHERE c.store = $1 AND c.store_id = $2
		 ORDER BY i.popularity DESC, i.id LIMIT 1`, id.store, id.id)
	if err != nil {
		return Item{}, false, fmt.Errorf("catalog: look up a link: %w", err)
	}
	item, err := pgx.CollectExactlyOneRow(rows, scanItem)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, false, nil
	}
	if err != nil {
		return Item{}, false, fmt.Errorf("catalog: look up a link: %w", err)
	}
	return item, true, nil
}

// Get returns the items with these ids in the given order, leaving out unknown ones.
func (s *Store) Get(ctx context.Context, ids []string) ([]Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+itemColumns+` FROM catalog_items i
		 WHERE i.id = ANY($1) ORDER BY array_position($1, i.id)`, ids)
	if err != nil {
		return nil, fmt.Errorf("catalog: read items: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanItem)
	if err != nil {
		return nil, fmt.Errorf("catalog: read items: %w", err)
	}
	return items, nil
}

// Upsert stores items with their names and ids, replacing what was there, in one transaction.
// The database sets the update time (Item.UpdatedAt is ignored), and only when the item
// itself changed. A Wikidata item takes the place of the Steam entry with the same app id.
// Ids must be unique within a call.
func (s *Store) Upsert(ctx context.Context, items []NamedItem) error {
	if len(items) == 0 {
		return nil
	}
	b, err := newUpsertRows(items)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO catalog_items AS i (id, kind, title_en, title_ru, title_orig, year, facts, ids, popularity, source)
			  SELECT id, kind, en, ru, orig, nullif(year, 0), facts::jsonb, ids::jsonb, popularity, source
			    FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::int[], $7::text[], $8::text[], $9::int[], $10::text[])
			      AS n (id, kind, en, ru, orig, year, facts, ids, popularity, source)
			  ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, title_en = excluded.title_en, title_ru = excluded.title_ru,
			         title_orig = excluded.title_orig, year = excluded.year, facts = excluded.facts, ids = excluded.ids,
			         popularity = excluded.popularity, source = excluded.source, updated_at = now()
			   WHERE (i.kind, i.title_en, i.title_ru, i.title_orig, i.year, i.facts, i.ids, i.popularity, i.source)
			         IS DISTINCT FROM (excluded.kind, excluded.title_en, excluded.title_ru, excluded.title_orig,
			         excluded.year, excluded.facts, excluded.ids, excluded.popularity, excluded.source)`,
				[]any{b.id, b.kind, b.en, b.ru, b.orig, b.year, b.facts, b.ids, b.popularity, b.source}},
			{`DELETE FROM catalog_names c WHERE item_id = ANY($1) AND NOT EXISTS (
			    SELECT 1 FROM unnest($2::text[], $3::text[], $4::text[]) AS n (kind, norm, item_id)
			     WHERE (n.kind, n.norm, n.item_id) = (c.kind, c.norm, c.item_id))`,
				[]any{b.id, b.nameKind, b.nameNorm, b.nameItem}},
			{`INSERT INTO catalog_names (kind, norm, item_id)
			  SELECT * FROM unnest($1::text[], $2::text[], $3::text[]) ON CONFLICT DO NOTHING`,
				[]any{b.nameKind, b.nameNorm, b.nameItem}},
			{`DELETE FROM catalog_ids c WHERE item_id = ANY($1) AND NOT EXISTS (
			    SELECT 1 FROM unnest($2::text[], $3::text[], $4::text[]) AS n (store, store_id, item_id)
			     WHERE (n.store, n.store_id, n.item_id) = (c.store, c.store_id, c.item_id))`,
				[]any{b.id, b.idStore, b.idValue, b.idItem}},
			{`INSERT INTO catalog_ids (store, store_id, item_id)
			  SELECT * FROM unnest($1::text[], $2::text[], $3::text[]) ON CONFLICT DO NOTHING`,
				[]any{b.idStore, b.idValue, b.idItem}},
			{`DELETE FROM catalog_items WHERE id = ANY($1)`, []any{b.replaced}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("catalog: store %d items: %w", len(items), err)
	}
	return nil
}

// upsertRows are the columns of the rows Upsert writes.
type upsertRows struct {
	id, kind, en, ru, orig, facts, ids, source []string
	year, popularity                           []int32
	nameKind, nameNorm, nameItem               []string
	idStore, idValue, idItem                   []string
	replaced                                   []string // Steam entries a Wikidata item replaces
}

func newUpsertRows(items []NamedItem) (*upsertRows, error) {
	b := &upsertRows{replaced: []string{}}
	for _, it := range items {
		it.TitleEN, it.TitleRU, it.TitleOrig = cleanTitle(it.TitleEN), cleanTitle(it.TitleRU), cleanTitle(it.TitleOrig)
		it.Facts.Genres, it.Facts.Modes = cleanTitles(it.Facts.Genres), cleanTitles(it.Facts.Modes)
		facts, err := json.Marshal(it.Facts)
		if err != nil {
			return nil, fmt.Errorf("catalog: encode %s: %w", it.ID, err)
		}
		ids, err := json.Marshal(it.IDs)
		if err != nil {
			return nil, fmt.Errorf("catalog: encode %s: %w", it.ID, err)
		}
		b.id, b.kind, b.source = append(b.id, it.ID), append(b.kind, string(it.Kind)), append(b.source, it.Source)
		b.en, b.ru, b.orig = append(b.en, it.TitleEN), append(b.ru, it.TitleRU), append(b.orig, it.TitleOrig)
		b.facts, b.ids = append(b.facts, string(facts)), append(b.ids, string(ids))
		b.year, b.popularity = append(b.year, int32(it.Facts.Year)), append(b.popularity, int32(it.Popularity))

		seen := map[string]bool{"": true}
		for _, name := range append([]string{it.TitleEN, it.TitleRU, it.TitleOrig}, it.Names...) {
			n := normName(name)
			if seen[n] || len(n) > maxNormBytes {
				continue
			}
			seen[n] = true
			b.nameKind, b.nameNorm, b.nameItem = append(b.nameKind, string(it.Kind)), append(b.nameNorm, n), append(b.nameItem, it.ID)
		}
		for _, more := range append([]IDs{it.IDs}, it.MoreIDs...) {
			for _, id := range more.list() {
				b.idStore, b.idValue, b.idItem = append(b.idStore, id.store), append(b.idValue, id.id), append(b.idItem, it.ID)
				if id.store == storeSteam && it.Source != SourceSteam {
					b.replaced = append(b.replaced, steamItemID(id.id))
				}
			}
		}
	}
	return b, nil
}

// steamItemID is the id of an item known from Steam only.
func steamItemID(app string) string { return "steam:" + app }

var trademarks = strings.NewReplacer("™", " ", "®", " ", "©", " ", "℠", " ")

// normName is the stored form of a name. Trademark signs go first: textnorm.Title would turn
// "Hollow Knight™" into "hollow knighttm".
func normName(s string) string { return textnorm.Title(trademarks.Replace(cleanText(s))) }

// cleanText drops what PostgreSQL's text type refuses.
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// cleanTitle makes text from outside fit to show: one line, single spaces, no characters that
// reorder the text around them, bounded.
func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxTitleRunes {
		s = strings.TrimSpace(string(r[:maxTitleRunes]))
	}
	return s
}

func cleanTitles(in []string) []string {
	var out []string
	for _, s := range in {
		if s = cleanTitle(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
