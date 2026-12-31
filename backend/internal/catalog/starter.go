package catalog

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
)

// starter is about 1,000 well-known titles from Wikidata (CC0), one JSON object per line: enough
// to try AI checks without an import.
//
//go:embed starter.jsonl
var starter []byte

type starterItem struct {
	ID         string   `json:"id"`
	Kind       Kind     `json:"kind"`
	EN         string   `json:"en"`
	RU         string   `json:"ru"`
	Orig       string   `json:"orig"`
	Facts      Facts    `json:"facts"`
	IDs        IDs      `json:"ids"`
	Popularity int      `json:"popularity"`
	Names      []string `json:"names"`
	MoreIDs    []IDs    `json:"moreIds"`
}

func starterItems() ([]NamedItem, error) {
	var out []NamedItem
	lines := bufio.NewScanner(bytes.NewReader(starter))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var s starterItem
		dec := json.NewDecoder(bytes.NewReader(lines.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return nil, fmt.Errorf("catalog: starter titles, line %d: %w", len(out)+1, err)
		}
		out = append(out, NamedItem{Names: s.Names, MoreIDs: s.MoreIDs, Item: Item{ID: s.ID, Kind: s.Kind, TitleEN: s.EN, TitleRU: s.RU,
			TitleOrig: s.Orig, Facts: s.Facts, IDs: s.IDs, Popularity: s.Popularity, Source: SourceWikidata}})
	}
	return out, lines.Err()
}

// AddStarter adds the starter titles the catalogue does not have and returns how many. It
// changes no entry that is there, and a later import updates these like all others.
func (s *Store) AddStarter(ctx context.Context) (int, error) {
	items, err := starterItems()
	if err != nil {
		return 0, err
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	have, err := s.Get(ctx, ids)
	if err != nil {
		return 0, err
	}
	known := make(map[string]bool, len(have))
	for _, it := range have {
		known[it.ID] = true
	}
	var missing []NamedItem
	for _, it := range items {
		if !known[it.ID] {
			missing = append(missing, it)
		}
	}
	const batch = 200
	for i := 0; i < len(missing); i += batch {
		if err := s.Upsert(ctx, missing[i:min(i+batch, len(missing))]); err != nil {
			return 0, err
		}
	}
	return len(missing), nil
}
