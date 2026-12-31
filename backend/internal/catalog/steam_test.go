package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/platform/db/dbtest"
)

const testSteamKey = "SECRET+KEY/0123456789"

type steamApp struct {
	AppID        int64  `json:"appid"`
	Name         string `json:"name"`
	LastModified int64  `json:"last_modified"`
	PriceChange  int64  `json:"price_change_number"`
}

// fakeSteam serves apps in pages of two.
type fakeSteam struct {
	*httptest.Server
	apps    []steamApp
	queries []url.Values
	fail    func(q url.Values) bool
}

func newFakeSteam(t *testing.T, apps ...steamApp) *fakeSteam {
	f := &fakeSteam{apps: apps}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.queries = append(f.queries, q)
		if r.URL.Path != "/IStoreService/GetAppList/v1/" || q.Get("key") != testSteamKey {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if f.fail != nil && f.fail(q) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		last, _ := strconv.ParseInt(q.Get("last_appid"), 10, 64)
		var page []steamApp
		more := false
		for _, a := range f.apps {
			if a.AppID <= last {
				continue
			}
			if len(page) == 2 {
				more = true
				break
			}
			page = append(page, a)
		}
		resp := map[string]any{}
		if len(page) > 0 {
			resp = map[string]any{"apps": page}
		}
		if more {
			resp["have_more_results"], resp["last_appid"] = true, page[1].AppID
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": resp})
	}))
	t.Cleanup(f.Close)
	return f
}

func steamImporter(pool *pgxpool.Pool, base string, logger *slog.Logger) *Importer {
	return NewImporter(ImporterOptions{Pool: pool, Logger: logger, SteamURL: base, SteamKey: testSteamKey, Pause: time.Millisecond})
}

func TestSteamAddsOnlyUnknownApps(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	witcher := NamedItem{Item: Item{ID: "Q4267401", Kind: KindGames, TitleEN: "The Witcher 3", Source: SourceWikidata,
		IDs: IDs{Steam: "292030"}}, MoreIDs: []IDs{{Steam: "499450"}}}
	if err := NewStore(pool).Upsert(ctx, []NamedItem{witcher}); err != nil {
		t.Fatal(err)
	}
	f := newFakeSteam(t, steamApp{AppID: 10, Name: "Counter-Strike"}, steamApp{AppID: 20, Name: ""},
		steamApp{AppID: 292030, Name: "The Witcher® 3: Wild Hunt"}, steamApp{AppID: 499450, Name: "The Witcher 3 GOTY"},
		steamApp{AppID: 999999, Name: "New Game™"})
	im := steamImporter(pool, f.URL, nil)
	if n, err := im.Steam(ctx); err != nil || n != 2 {
		t.Fatalf("import = %d, %v, want 2", n, err)
	}
	if len(f.queries) != 3 {
		t.Errorf("%d requests, want 3 pages", len(f.queries))
	}
	want(t, "new game", lookup(t, im.store, Query{Names: []string{"new game"}, Kind: KindGames}), "steam:999999")
	item, ok, err := im.store.ByLink(ctx, "https://store.steampowered.com/app/999999")
	if err != nil || !ok || item.Title() != "New Game" || item.Source != SourceSteam || len(item.Links()) != 1 ||
		len(item.Facts.Stores) != 1 || item.Facts.Stores[0] != "steam" {
		t.Errorf("item = %+v, %v, %v", item, ok, err)
	}
	if got := countItems(t, pool); got != 3 {
		t.Errorf("%d items, want 3 (an app without a name and known ones are left out)", got)
	}
	// Its own entries are not "known": a new name arrives.
	f.apps = []steamApp{{AppID: 999999, Name: "Newer Game"}}
	if n, err := im.Steam(ctx); err != nil || n != 1 {
		t.Fatalf("second import = %d, %v", n, err)
	}
	want(t, "renamed", lookup(t, im.store, Query{Names: []string{"newer game"}}), "steam:999999")
	want(t, "old name", lookup(t, im.store, Query{Names: []string{"new game"}}))
}

func TestSteamUsesIfModifiedSince(t *testing.T) {
	pool := dbtest.New(t)
	f := newFakeSteam(t, steamApp{AppID: 10, Name: "A"}, steamApp{AppID: 20, Name: "B"}, steamApp{AppID: 30, Name: "C"})
	im := steamImporter(pool, f.URL, nil)
	if _, err := im.Steam(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, q := range f.queries {
		if q.Has("if_modified_since") {
			t.Errorf("the first import asks for changes only: %v", q.Get("if_modified_since"))
		}
		if q.Get("include_games") != "true" || q.Get("include_dlc") != "false" {
			t.Errorf("asks for more than games: include_dlc=%s", q.Get("include_dlc"))
		}
	}
	f.queries = nil
	f.fail = func(q url.Values) bool { return q.Get("last_appid") == "20" }
	if _, err := im.Steam(context.Background()); err == nil {
		t.Fatal("a failing page did not fail the import")
	}
	since := f.queries[0].Get("if_modified_since")
	n, err := strconv.ParseInt(since, 10, 64)
	if d := time.Since(time.Unix(n, 0)); err != nil || d < changeSlack || d > changeSlack+time.Minute {
		t.Errorf("if_modified_since = %q, want the last start less %s", since, changeSlack)
	}
	// The interrupted run continues at its page with the same time.
	f.queries, f.fail = nil, nil
	if _, err := im.Steam(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.queries[0]; got.Get("last_appid") != "20" || got.Get("if_modified_since") != since {
		t.Errorf("continued with last_appid=%s if_modified_since=%s, want 20 and %s", got.Get("last_appid"), got.Get("if_modified_since"), since)
	}
}

func TestSteamNeedsKey(t *testing.T) {
	im := NewImporter(ImporterOptions{Pool: dbtest.New(t), SteamURL: "http://127.0.0.1:1"})
	if _, err := im.Steam(context.Background()); err != ErrNoSteamKey {
		t.Errorf("import without a key: %v", err)
	}
}

func TestSteamKeyNeverInErrors(t *testing.T) {
	pool := dbtest.New(t)
	echo := func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.URL.String(), " ", testSteamKey) }
	var other []string // what a redirect's target sees
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		other = append(other, r.URL.String()+r.Referer())
	}))
	defer target.Close()
	servers := map[string]http.HandlerFunc{
		"forbidden":  func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden); echo(w, r) },
		"not JSON":   echo,
		"error page": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway); echo(w, r) },
		"wrong type": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"response":{"apps":%q}}`, testSteamKey)
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/?"+r.URL.RawQuery, http.StatusFound)
		},
		"hangs up": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"no progress": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"response":{"apps":[],"have_more_results":true,"last_appid":0}}`)
		},
	}
	bases := map[string]string{"no server": "http://127.0.0.1:1", "bad address": "http://bad host/", "bad scheme": "nothttp://x"}
	for name, h := range servers {
		s := httptest.NewServer(h)
		defer s.Close()
		bases[name] = s.URL
	}
	for name, base := range bases {
		var log bytes.Buffer
		im := steamImporter(pool, base, slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
		_, err := im.Steam(context.Background())
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		for _, secret := range []string{testSteamKey, url.QueryEscape(testSteamKey), "0123456789"} {
			if text := fmt.Sprintf("%v %+v %#v", err, err, err) + log.String(); strings.Contains(text, secret) {
				t.Errorf("%s: the key is in %s", name, text)
			}
		}
	}
	if len(other) != 0 {
		t.Errorf("a redirect was followed: %d requests", len(other))
	}
}
