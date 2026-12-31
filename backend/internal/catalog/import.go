package catalog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Where the sources are.
const (
	DefaultSPARQLURL = "https://query.wikidata.org/sparql"
	DefaultSteamURL  = "https://api.steampowered.com"
)

const (
	defaultPause = time.Second
	// requestTimeout exceeds the query service's own limit of 60 s.
	requestTimeout = 90 * time.Second
	// maxAttempts per request; later ones wait 4 and 16 pauses, or longer when the source says so.
	maxAttempts = 3
	// maxRetryAfter is the longest wait a running import sits out. The next run continues
	// where it stopped, so a longer one is left to that.
	maxRetryAfter = 10 * time.Minute
	// maxAnswerBytes bounds one answer (the longest id list was 12 MB on 2026-12-31).
	maxAnswerBytes = 128 << 20
	// changeSlack is how far before the last import's start a new one looks for changes: the
	// sources publish with a delay. Reading an item twice costs nothing.
	changeSlack = 24 * time.Hour
)

// Errors of the importer.
var (
	ErrNoContact  = errors.New("catalog: importing from Wikidata needs CATALOG_CONTACT_URL")
	ErrNoSteamKey = errors.New("catalog: importing from Steam needs STEAM_API_KEY")
	ErrRunning    = errors.New("catalog: another import is running")
)

// ImporterOptions configure an Importer.
type ImporterOptions struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger // may be nil
	HTTP   *http.Client // may be nil; redirects are never followed

	SPARQLURL string // DefaultSPARQLURL when empty
	SteamURL  string // DefaultSteamURL when empty
	// ContactURL goes into the User-Agent, as Wikimedia's policy asks of automated clients
	// (https://foundation.wikimedia.org/wiki/Policy:Wikimedia_Foundation_User-Agent_Policy).
	ContactURL string
	SteamKey   string        // never logged and never part of an error
	Pause      time.Duration // between requests; 1 s when 0
}

// Importer fills the catalogue from Wikidata and Steam. One import runs at a time, whatever
// the source and the process. A stopped import continues where it was, and the entries it
// has not reached stay as they were.
type Importer struct {
	opts  ImporterOptions
	http  *http.Client
	store *Store
}

// NewImporter returns an Importer.
func NewImporter(o ImporterOptions) *Importer {
	o.SPARQLURL = cmp.Or(o.SPARQLURL, DefaultSPARQLURL)
	o.SteamURL = strings.TrimSuffix(cmp.Or(o.SteamURL, DefaultSteamURL), "/")
	o.Pause = cmp.Or(o.Pause, defaultPause)
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	client := http.Client{}
	if o.HTTP != nil {
		client = *o.HTTP
	}
	// A redirect would carry the Steam key to another address (query and Referer).
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Importer{opts: o, http: &client, store: NewStore(o.Pool)}
}

// syncRun is one import in progress.
type syncRun struct {
	source string
	// conn holds the lock and writes the progress, so an import that lost its lock stops at
	// the next batch.
	conn   *pgx.Conn
	since  time.Time // only what changed since; zero = everything
	last   string    // the last id that is done; "" at the start
	stored int       // items stored by this call
	asked  bool      // a request was sent: pause before the next
}

// run executes fn as the only import and records its progress in catalog_sync. After a
// finished import the next one reads what changed since it started; delete the source's row
// to read everything again.
func (im *Importer) run(ctx context.Context, source string, fn func(context.Context, *syncRun) error) (int, error) {
	c, err := im.opts.Pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("catalog: %w", err)
	}
	// Taken out of the pool: an import can take hours. Closing it releases the lock too, but the
	// server does that a moment after Close returns, so the next import could still be refused.
	conn := c.Hijack()
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(cctx, `SELECT pg_advisory_unlock_all()`)
		_ = conn.Close(cctx)
	}()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('auc/catalog-import', 0))`).Scan(&locked); err != nil {
		return 0, fmt.Errorf("catalog: lock: %w", err)
	}
	if !locked {
		return 0, ErrRunning
	}

	r := &syncRun{source: source, conn: conn}
	if err := r.begin(ctx); err != nil {
		return 0, fmt.Errorf("catalog: start the %s import: %w", source, err)
	}
	log := im.opts.Logger.With("source", source)
	log.InfoContext(ctx, "catalogue import started", "changes_only", !r.since.IsZero(), "continued", r.last != "")
	start := time.Now()
	if err := fn(ctx, r); err != nil {
		return r.stored, fmt.Errorf("catalog: import from %s: %w", source, err)
	}
	if _, err := conn.Exec(ctx, `UPDATE catalog_sync SET cursor = '', finished_at = now() WHERE source = $1`, source); err != nil {
		return r.stored, fmt.Errorf("catalog: finish the %s import: %w", source, err)
	}
	log.InfoContext(ctx, "catalogue import finished", "items", r.stored, "duration_s", int(time.Since(start).Seconds()))
	return r.stored, nil
}

// begin continues an unfinished import or starts a new one.
func (r *syncRun) begin(ctx context.Context) error {
	var (
		cursor   string
		started  time.Time
		finished *time.Time
	)
	err := r.conn.QueryRow(ctx, `SELECT cursor, started_at, finished_at FROM catalog_sync WHERE source = $1`, r.source).
		Scan(&cursor, &started, &finished)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case finished == nil:
		since, last, _ := strings.Cut(cursor, ":")
		n, err := strconv.ParseInt(since, 10, 64)
		if err != nil {
			return fmt.Errorf("cursor %q: %w", cursor, err)
		}
		if n > 0 {
			r.since = time.Unix(n, 0).UTC()
		}
		r.last = last
		return nil
	default:
		r.since = started.Add(-changeSlack).UTC().Truncate(time.Second)
	}
	_, err = r.conn.Exec(ctx, `
		INSERT INTO catalog_sync (source, cursor, started_at) VALUES ($1, $2, now())
		ON CONFLICT (source) DO UPDATE SET cursor = excluded.cursor, started_at = now(), finished_at = NULL, items = 0, done = 0, total = 0`,
		r.source, r.cursor())
	return err
}

// cursor is "<since in Unix seconds, 0 = everything>:<last id>".
func (r *syncRun) cursor() string {
	since := int64(0)
	if !r.since.IsZero() {
		since = r.since.Unix()
	}
	return strconv.FormatInt(since, 10) + ":" + r.last
}

// listed records how many entries the run reads in all and how many of them are done.
func (r *syncRun) listed(ctx context.Context, total, done int) error {
	if _, err := r.conn.Exec(ctx, `UPDATE catalog_sync SET total = $2, done = $3 WHERE source = $1`, r.source, total, done); err != nil {
		return fmt.Errorf("save progress: %w", err)
	}
	return nil
}

// done records that everything up to and including id last, read entries more, is stored.
func (r *syncRun) done(ctx context.Context, last string, read, stored int) error {
	r.last = last
	r.stored += stored
	_, err := r.conn.Exec(ctx, `UPDATE catalog_sync SET cursor = $2, items = items + $3, done = done + $4 WHERE source = $1`,
		r.source, r.cursor(), stored, read)
	if err != nil {
		return fmt.Errorf("save progress: %w", err)
	}
	return nil
}

// statusError is an answer other than 200. The body is left out: it can repeat the request.
type statusError struct {
	status     int
	retryAfter time.Duration
}

func (e *statusError) Error() string { return "answered " + strconv.Itoa(e.status) }

// fetch sends a request and hands the answer to read, again after 429, 5xx, a lost connection
// or an answer read refuses. Its errors never hold the request's address, which contains the
// Steam key.
func (im *Importer) fetch(ctx context.Context, r *syncRun, newRequest func(context.Context) (*http.Request, error), read func(io.Reader) error) error {
	for attempt := 1; ; attempt++ {
		if r.asked {
			if err := sleep(ctx, im.opts.Pause); err != nil {
				return err
			}
		}
		r.asked = true
		err := im.fetchOnce(ctx, newRequest, read)
		if err == nil || ctx.Err() != nil {
			return err
		}
		wait := im.opts.Pause << (2 * attempt)
		if se := (*statusError)(nil); errors.As(err, &se) {
			if se.status != http.StatusTooManyRequests && se.status < 500 {
				return err
			}
			wait = max(wait, se.retryAfter)
		}
		if attempt == maxAttempts || wait > maxRetryAfter {
			return err
		}
		im.opts.Logger.WarnContext(ctx, "catalogue source failed; trying again", "source", r.source, "err", err, "wait_s", wait.Seconds())
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func (im *Importer) fetchOnce(ctx context.Context, newRequest func(context.Context) (*http.Request, error), read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := newRequest(ctx)
	if err != nil {
		return withoutURL(err)
	}
	ua := "catalogue-import/1.0"
	if im.opts.ContactURL != "" {
		ua += " (" + im.opts.ContactURL + ")"
	}
	req.Header.Set("User-Agent", ua)
	resp, err := im.http.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &statusError{status: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	return read(http.MaxBytesReader(nil, resp.Body, maxAnswerBytes))
}

// withoutURL drops the address a *url.Error repeats.
func withoutURL(err error) error {
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		return fmt.Errorf("request failed: %w", ue.Err)
	}
	return err
}

// retryAfter reads a Retry-After header: seconds or a date; 0 when absent, past or malformed.
func retryAfter(h string, now time.Time) time.Duration {
	if n, err := strconv.Atoi(h); err == nil {
		return max(0, time.Duration(n)*time.Second)
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(0, t.Sub(now))
	}
	return 0
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
