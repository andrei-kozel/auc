package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"auc/backend/internal/platform/db/dbtest"
)

const testContact = "https://contact.example/catalogue"

// fakeSPARQL answers the importer's two kinds of query: id lists and batches.
type fakeSPARQL struct {
	*httptest.Server
	lists map[string][]string // property ("P1733") → ids; class lists are under "P31"
	rows  map[string][]string // id → "p,v" lines

	mu      sync.Mutex
	queries []string
	batches [][]string // ids asked for, failed requests too
	agents  []string
	// before may answer a request itself (true).
	before func(w http.ResponseWriter, query string, n int) bool
}

var (
	batchIDs = regexp.MustCompile(`wd:(Q[0-9]+)`)
	listProp = regexp.MustCompile(`\?i wdt:(P[0-9]+) `)
)

func newFakeSPARQL(t *testing.T) *fakeSPARQL {
	f := &fakeSPARQL{lists: map[string][]string{}, rows: map[string][]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func isBatch(query string) bool { return strings.Contains(query, "VALUES ?i {") }

func (f *fakeSPARQL) serve(w http.ResponseWriter, r *http.Request) {
	query := r.PostFormValue("query")
	f.mu.Lock()
	n := len(f.queries)
	f.queries, f.agents = append(f.queries, query), append(f.agents, r.UserAgent())
	var ids []string
	if isBatch(query) {
		for _, m := range batchIDs.FindAllStringSubmatch(query, -1) {
			ids = append(ids, m[1])
		}
		f.batches = append(f.batches, ids)
	}
	before := f.before
	f.mu.Unlock()
	if before != nil && before(w, query, n) {
		return
	}
	w.Header().Set("Content-Type", "text/csv;charset=utf-8")
	if isBatch(query) {
		fmt.Fprint(w, "i,p,v\r\n")
		for _, id := range ids {
			for _, row := range f.rows[id] {
				fmt.Fprintf(w, "%s%s,%s\r\n", entityPrefix, id, row)
			}
		}
		return
	}
	fmt.Fprint(w, "i\r\n")
	for _, id := range f.lists[listProp.FindStringSubmatch(query)[1]] {
		fmt.Fprintf(w, "%s%s\r\n", entityPrefix, id)
	}
}

// addGames adds games Q<from>…Q<to> with one Steam id each.
func (f *fakeSPARQL) addGames(from, to int) {
	for n := from; n <= to; n++ {
		id := fmt.Sprintf("Q%d", n)
		f.lists["P1733"] = append(f.lists["P1733"], id)
		f.rows[id] = []string{fmt.Sprintf("label.en,Game %d", n), fmt.Sprintf("steam,%d", n), "links,1"}
	}
}

func (f *fakeSPARQL) importer(pool *pgxpool.Pool) *Importer {
	return NewImporter(ImporterOptions{Pool: pool, Logger: slog.New(slog.DiscardHandler),
		SPARQLURL: f.URL, ContactURL: testContact, Pause: time.Millisecond})
}

func countItems(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM catalog_items`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImportResumesAfterFailure(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 900) // three batches
	slices.Reverse(f.lists["P1733"])
	pool := dbtest.New(t)
	im := f.importer(pool)
	f.before = func(w http.ResponseWriter, q string, _ int) bool {
		if isBatch(q) && strings.Contains(q, "wd:Q401 ") {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	n, err := im.Wikidata(context.Background())
	if err == nil || n != 400 {
		t.Fatalf("first run = %d, %v, want 400 and an error", n, err)
	}
	want(t, "an entry of the first batch", lookup(t, NewStore(pool), Query{Names: []string{"game 400"}}), "Q400")

	f.mu.Lock()
	f.before, f.batches = nil, nil
	f.mu.Unlock()
	if n, err = im.Wikidata(context.Background()); err != nil || n != 500 {
		t.Fatalf("second run = %d, %v, want 500", n, err)
	}
	if len(f.batches) != 2 || f.batches[0][0] != "Q401" || len(f.batches[0]) != 400 || f.batches[1][0] != "Q801" {
		t.Errorf("the second run did not continue with batch 2: %d batches, first %v", len(f.batches), f.batches[0][:1])
	}
	if got := countItems(t, pool); got != 900 {
		t.Errorf("%d items, want 900", got)
	}
	var items int64
	var finished bool
	if err := pool.QueryRow(context.Background(), `SELECT items, finished_at IS NOT NULL FROM catalog_sync WHERE source = 'wikidata'`).
		Scan(&items, &finished); err != nil || items != 900 || !finished {
		t.Errorf("catalog_sync: %d items, finished %v, %v", items, finished, err)
	}
}

func TestImportReadsOnlyChangesNextTime(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 3)
	im := f.importer(dbtest.New(t))
	if _, err := im.Wikidata(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, q := range f.queries {
		if strings.Contains(q, "dateModified") {
			t.Errorf("the first import asks for changes only: %s", q)
		}
	}
	f.queries = nil
	f.lists["P1733"] = []string{"Q2"}
	f.rows["Q2"] = []string{"label.en,Renamed", "steam,2"}
	if n, err := im.Wikidata(context.Background()); err != nil || n != 1 {
		t.Fatalf("second import = %d, %v", n, err)
	}
	day := time.Now().UTC().Add(-changeSlack).Format("2006-01-02T")
	for _, q := range f.queries {
		if !isBatch(q) && !strings.Contains(q, `schema:dateModified ?d FILTER(?d >= "`+day) {
			t.Errorf("a list query of the second import reads everything: %s", q)
		}
	}
	want(t, "renamed", lookup(t, im.store, Query{Names: []string{"renamed"}}), "Q2")
	want(t, "unchanged", lookup(t, im.store, Query{Names: []string{"game 1"}}), "Q1")
	// Nothing changed since: that is a normal, finished run.
	f.lists["P1733"] = nil
	if n, err := im.Wikidata(context.Background()); err != nil || n != 0 {
		t.Errorf("import without changes = %d, %v", n, err)
	}
}

func TestImportHonoursRetryAfter(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 1)
	retryAfter := "1"
	f.before = func(w http.ResponseWriter, _ string, n int) bool {
		if n == 0 {
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(http.StatusTooManyRequests)
		}
		return n == 0
	}
	im := f.importer(dbtest.New(t))
	start := time.Now()
	if n, err := im.Wikidata(context.Background()); err != nil || n != 1 {
		t.Fatalf("import = %d, %v", n, err)
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("asked again after %s, want at least 1 s", d)
	}

	// A very long wait is left to the next run.
	f.queries, retryAfter = nil, "7200"
	if _, err := im.Wikidata(context.Background()); err == nil || !strings.Contains(err.Error(), "429") || len(f.queries) != 1 {
		t.Errorf("Retry-After of two hours: %v after %d requests, want an error after 1", err, len(f.queries))
	}
}

func TestRetryAfterForms(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for header, want := range map[string]time.Duration{
		"": 0, "30": 30 * time.Second, "-5": 0, "soon": 0,
		"Thu, 31 Dec 2026 12:02:00 GMT": 2 * time.Minute, "Thu, 31 Dec 2026 11:00:00 GMT": 0,
	} {
		if got := retryAfter(header, now); got != want {
			t.Errorf("retryAfter(%q) = %s, want %s", header, got, want)
		}
	}
}

func TestImportSendsContactUserAgent(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 1)
	if _, err := f.importer(dbtest.New(t)).Wikidata(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, ua := range f.agents {
		if !strings.Contains(ua, testContact) {
			t.Errorf("User-Agent %q has no contact address", ua)
		}
	}
}

func TestImportNeedsContactURL(t *testing.T) {
	f := newFakeSPARQL(t)
	im := NewImporter(ImporterOptions{Pool: dbtest.New(t), SPARQLURL: f.URL})
	if _, err := im.Wikidata(context.Background()); !errors.Is(err, ErrNoContact) {
		t.Errorf("import without a contact address: %v", err)
	}
	if len(f.queries) != 0 {
		t.Errorf("%d requests were sent without a contact address", len(f.queries))
	}
}

// The query service answers 200 and appends an error to a list it could not finish. Taking
// that for the whole list would mark the import as done.
func TestImportRefusesCutOffAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		batch bool
		body  string
	}{
		"list with a stack trace": {false, "i\r\n" + entityPrefix + "Q1\r\njava.util.concurrent.TimeoutException\r\n\tat java.base/x\r\n"},
		"list without a header":   {false, ""},
		"batch with a trace":      {true, "i,p,v\r\n" + entityPrefix + "Q1,label.en,X\r\njava.util.concurrent.TimeoutException\r\n"},
		"batch with a new key":    {true, "i,p,v\r\n" + entityPrefix + "Q1,surprise,X\r\n"},
		"not an item":             {true, "i,p,v\r\n" + entityPrefix + "Q1} DROP,label.en,X\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeSPARQL(t)
			f.addGames(1, 2)
			f.before = func(w http.ResponseWriter, q string, _ int) bool {
				if isBatch(q) == tc.batch {
					_, _ = w.Write([]byte(tc.body))
					return true
				}
				return false
			}
			pool := dbtest.New(t)
			if n, err := f.importer(pool).Wikidata(context.Background()); err == nil || n != 0 {
				t.Errorf("import = %d, %v, want an error", n, err)
			}
			var finished bool
			if err := pool.QueryRow(context.Background(), `SELECT finished_at IS NOT NULL FROM catalog_sync`).Scan(&finished); err != nil || finished {
				t.Errorf("the import counts as finished (%v)", err)
			}
		})
	}
}

// An endpoint that lists nothing at all is broken, not an empty catalogue.
func TestFirstImportNeedsIDs(t *testing.T) {
	if _, err := newFakeSPARQL(t).importer(dbtest.New(t)).Wikidata(context.Background()); err == nil {
		t.Error("an import of nothing succeeded")
	}
}

func TestImportsDoNotOverlap(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 1)
	pool := dbtest.New(t)
	im := f.importer(pool)
	inside, release := make(chan struct{}), make(chan struct{})
	f.before = func(_ http.ResponseWriter, _ string, n int) bool {
		if n == 0 {
			close(inside)
			<-release
		}
		return false
	}
	done := make(chan error, 1)
	go func() {
		_, err := im.Wikidata(context.Background())
		done <- err
	}()
	<-inside
	if _, err := f.importer(pool).Wikidata(context.Background()); !errors.Is(err, ErrRunning) {
		t.Errorf("second import at the same time: %v, want ErrRunning", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := im.Wikidata(context.Background()); err != nil {
		t.Errorf("import after the first one ended: %v", err)
	}
}

func TestJobsRunWhenDue(t *testing.T) {
	f := newFakeSPARQL(t)
	f.addGames(1, 1)
	pool := dbtest.New(t)
	w := &refreshWorker{im: f.importer(pool)}
	work := func() int {
		t.Helper()
		f.queries = nil
		if err := w.Work(context.Background(), &river.Job[RefreshArgs]{}); err != nil {
			t.Fatal(err)
		}
		return len(f.queries)
	}
	if work() == 0 {
		t.Error("the first job did not import")
	}
	if n := work(); n != 0 {
		t.Errorf("a job right after an import sent %d requests", n)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE catalog_sync SET finished_at = now() - interval '7 days'`); err != nil {
		t.Fatal(err)
	}
	if work() == 0 {
		t.Error("the job a week later did not import")
	}
	if _, err := pool.Exec(context.Background(), `UPDATE catalog_sync SET finished_at = NULL, cursor = '0:Q0'`); err != nil {
		t.Fatal(err)
	}
	if work() == 0 {
		t.Error("an interrupted import was not continued")
	}
}

func TestPeriodicJobsNeedTheirSetting(t *testing.T) {
	for _, tc := range []struct {
		opts ImporterOptions
		want int
	}{{ImporterOptions{}, 0}, {ImporterOptions{ContactURL: testContact}, 1}, {ImporterOptions{SteamKey: "k"}, 1}, {ImporterOptions{ContactURL: testContact, SteamKey: "k"}, 2}} {
		if got := len(NewImporter(tc.opts).PeriodicJobs()); got != tc.want {
			t.Errorf("%d periodic jobs, want %d", got, tc.want)
		}
	}
	// A job left over from before a setting was removed ends instead of retrying.
	im := NewImporter(ImporterOptions{Pool: dbtest.New(t)})
	var cancel *river.JobCancelError
	if err := (&refreshWorker{im: im}).Work(context.Background(), nil); !errors.As(err, &cancel) {
		t.Errorf("refresh without a contact address: %v", err)
	}
	if err := (&steamWorker{im: im}).Work(context.Background(), nil); !errors.As(err, &cancel) {
		t.Errorf("Steam without a key: %v", err)
	}
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(b)
}
