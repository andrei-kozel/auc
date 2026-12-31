package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
)

const (
	steamPage  = 10_000 // apps per request
	steamBatch = 1_000  // apps per transaction
)

// steamAppList is the answer of IStoreService/GetAppList/v1.
//
// To be confirmed with a real key: Steam answers 403 without one, and we have none yet
// (2026-12-31). This is the documented form, and the tests use a fake server.
type steamAppList struct {
	Response struct {
		Apps []struct {
			AppID int64  `json:"appid"`
			Name  string `json:"name"`
		} `json:"apps"`
		HaveMoreResults bool  `json:"have_more_results"`
		LastAppID       int64 `json:"last_appid"`
	} `json:"response"`
}

// Steam adds the games on Steam that Wikidata does not know, by name and app id, and returns
// how many it stored: all of them the first time, then those changed since the last import.
func (im *Importer) Steam(ctx context.Context) (int, error) {
	if im.opts.SteamKey == "" {
		return 0, ErrNoSteamKey
	}
	return im.run(ctx, SourceSteam, im.steam)
}

func (im *Importer) steam(ctx context.Context, r *syncRun) error {
	last := int64(0)
	if r.last != "" {
		n, err := strconv.ParseInt(r.last, 10, 64)
		if err != nil {
			return fmt.Errorf("cursor %q is not an app id", r.last)
		}
		last = n
	}
	for {
		page, err := im.steamApps(ctx, r, last)
		if err != nil {
			return err
		}
		for batch := range slices.Chunk(page.Response.Apps, steamBatch) {
			items := make([]NamedItem, 0, len(batch))
			for _, a := range batch {
				if name := cleanTitle(trademarks.Replace(a.Name)); a.AppID > 0 && name != "" {
					app := strconv.FormatInt(a.AppID, 10)
					items = append(items, NamedItem{Item: Item{ID: steamItemID(app), Kind: KindGames, TitleEN: name,
						Facts: Facts{Stores: []string{storeSteam}}, IDs: IDs{Steam: app}, Source: SourceSteam}})
				}
			}
			if items, err = im.unknownApps(ctx, items); err != nil {
				return err
			}
			if err := im.store.Upsert(ctx, items); err != nil {
				return err
			}
			if err := r.done(ctx, strconv.FormatInt(batch[len(batch)-1].AppID, 10), len(batch), len(items)); err != nil {
				return err
			}
		}
		if !page.Response.HaveMoreResults {
			return nil
		}
		if page.Response.LastAppID <= last {
			return errors.New("the app list does not advance")
		}
		last = page.Response.LastAppID
	}
}

func (im *Importer) steamApps(ctx context.Context, r *syncRun, last int64) (steamAppList, error) {
	var page steamAppList
	err := im.fetch(ctx, r, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, im.opts.SteamURL+"/IStoreService/GetAppList/v1/", nil)
		if err != nil {
			return nil, err
		}
		q := url.Values{"key": {im.opts.SteamKey}, "max_results": {strconv.Itoa(steamPage)}, "last_appid": {strconv.FormatInt(last, 10)},
			"include_games": {"true"}, "include_dlc": {"false"}, "include_software": {"false"}, "include_videos": {"false"},
			"include_hardware": {"false"}}
		if !r.since.IsZero() {
			q.Set("if_modified_since", strconv.FormatInt(r.since.Unix(), 10))
		}
		req.URL.RawQuery = q.Encode()
		return req, nil
	}, func(body io.Reader) error {
		page = steamAppList{}
		if err := json.NewDecoder(body).Decode(&page); err != nil {
			return fmt.Errorf("read the app list: %w", err)
		}
		return nil
	})
	return page, err
}

// unknownApps drops the apps an item from Wikidata has, as any of its editions.
func (im *Importer) unknownApps(ctx context.Context, items []NamedItem) ([]NamedItem, error) {
	apps := make([]string, len(items))
	for i, it := range items {
		apps[i] = it.IDs.Steam
	}
	rows, err := im.opts.Pool.Query(ctx, `
		SELECT c.store_id FROM catalog_ids c JOIN catalog_items i ON i.id = c.item_id
		 WHERE c.store = 'steam' AND c.store_id = ANY($1) AND i.source <> 'steam'`, apps)
	if err != nil {
		return nil, fmt.Errorf("read known apps: %w", err)
	}
	known, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read known apps: %w", err)
	}
	return slices.DeleteFunc(items, func(it NamedItem) bool { return slices.Contains(known, it.IDs.Steam) }), nil
}
