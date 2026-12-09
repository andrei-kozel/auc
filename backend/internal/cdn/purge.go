package cdn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/riverqueue/river"
)

// Purge limits (m5-design §4.3, checked 2026-12-09): tag purges are 5 requests per minute on
// the Free plan and at most 100 tags per request. One request every 15 s stays under both.
const (
	MaxTagsPerRequest = 100
	PurgeInterval     = 15 * time.Second
	// purgeTimeout bounds the Cloudflare call; the job's transaction is open meanwhile and
	// the pool's idle-in-transaction timeout is 30 s.
	purgeTimeout = 10 * time.Second
)

// DefaultAPIBase is Cloudflare's API root.
const DefaultAPIBase = "https://api.cloudflare.com/client/v4"

// Purger sends one tag purge to the CDN.
type Purger interface {
	PurgeTags(ctx context.Context, tags []string) error
}

// Cloudflare purges by tag through the Cloudflare API (POST /zones/{zone}/purge_cache). The
// token needs the Zone → Cache Purge permission only.
type Cloudflare struct {
	APIBase string // DefaultAPIBase when empty; tests point it at an httptest server
	Token   string
	ZoneID  string
	Client  *http.Client // http.DefaultClient's transport with purgeTimeout when nil
}

// PurgeTags implements Purger.
func (c *Cloudflare) PurgeTags(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	if len(tags) > MaxTagsPerRequest {
		return fmt.Errorf("cdn: %d tags in one purge (max %d)", len(tags), MaxTagsPerRequest)
	}
	base := c.APIBase
	if base == "" {
		base = DefaultAPIBase
	}
	body, err := json.Marshal(struct {
		Tags []string `json:"tags"`
	}{tags})
	if err != nil {
		return err
	}
	endpoint := base + "/zones/" + url.PathEscape(c.ZoneID) + "/purge_cache"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("cdn: purge request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: purgeTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cdn: purge: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode/100 != 2 || !out.Success {
		msg := ""
		if len(out.Errors) > 0 {
			msg = fmt.Sprintf(": %d %s", out.Errors[0].Code, out.Errors[0].Message)
		}
		return fmt.Errorf("cdn: purge answered %d%s", resp.StatusCode, msg)
	}
	return nil
}

// Metrics of the purge queue. Labels are bounded.
type Metrics struct {
	requests *prometheus.CounterVec // result: ok | error | skipped (no Cloudflare configured)
	queue    prometheus.Gauge
	oldest   prometheus.Gauge
}

// Purge request results.
const (
	resultOK      = "ok"
	resultError   = "error"
	resultSkipped = "skipped"
)

// NewMetrics returns unregistered metrics; register Collectors in the process registry.
func NewMetrics() *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_cdn_purge_requests_total",
			Help: "Cloudflare tag purge requests by result (ok, error, skipped = no Cloudflare configured).",
		}, []string{"result"}),
		queue: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_cdn_purge_queue",
			Help: "Purge tags waiting in cdn_purges after the last cdn.purge run.",
		}),
		oldest: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_cdn_purge_oldest_seconds",
			Help: "Age of the oldest queued purge tag after the last cdn.purge run (alert above 300).",
		}),
	}
	for _, r := range []string{resultOK, resultError, resultSkipped} {
		m.requests.WithLabelValues(r)
	}
	return m
}

// Collectors returns every metric, for the process registry.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.requests, m.queue, m.oldest}
}

// PurgeArgs is the periodic job cdn.purge.
type PurgeArgs struct{}

// Kind implements river.JobArgs.
func (PurgeArgs) Kind() string { return "cdn.purge" }

// InsertOpts: one job per 15 s period, few attempts (the next period's job takes over).
func (PurgeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByPeriod: PurgeInterval}}
}

// Job sends queued purges. Purger nil (no CLOUDFLARE_API_TOKEN) only deletes the rows.
type Job struct {
	Pool    *pgxpool.Pool
	Purger  Purger
	Logger  *slog.Logger
	Metrics *Metrics // may be nil
}

// RunOnce takes up to 100 tags, oldest first, sends one purge and deletes them, in one
// transaction: when the purge fails the transaction rolls back and the tags stay queued. It
// returns the tags sent.
func (j *Job) RunOnce(ctx context.Context) ([]string, error) {
	tags, err := j.runOnce(ctx)
	j.observeQueue(ctx)
	return tags, err
}

func (j *Job) runOnce(ctx context.Context) ([]string, error) {
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("cdn: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	rows, err := tx.Query(ctx, `
		DELETE FROM cdn_purges WHERE tag IN (
			SELECT tag FROM cdn_purges ORDER BY queued_at, tag LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING tag`, MaxTagsPerRequest)
	if err != nil {
		return nil, fmt.Errorf("cdn: take queued tags: %w", err)
	}
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("cdn: take queued tags: %w", err)
	}
	if len(tags) == 0 {
		return nil, tx.Commit(ctx)
	}
	if j.Purger == nil {
		j.count(resultSkipped)
		if j.Logger != nil {
			j.Logger.DebugContext(ctx, "cdn purge skipped: Cloudflare not configured", "tags", len(tags))
		}
	} else {
		pctx, cancel := context.WithTimeout(ctx, purgeTimeout)
		err := j.Purger.PurgeTags(pctx, tags)
		cancel()
		if err != nil {
			j.count(resultError)
			return nil, err
		}
		j.count(resultOK)
	}
	if err := tx.Commit(ctx); err != nil {
		// Purged but still queued: the next run purges them again, which is harmless.
		return nil, fmt.Errorf("cdn: commit: %w", err)
	}
	return tags, nil
}

func (j *Job) count(result string) {
	if j.Metrics != nil {
		j.Metrics.requests.WithLabelValues(result).Inc()
	}
}

func (j *Job) observeQueue(ctx context.Context) {
	if j.Metrics == nil {
		return
	}
	var (
		n   int64
		age float64
	)
	err := j.Pool.QueryRow(context.WithoutCancel(ctx), `
		SELECT count(*), coalesce(extract(epoch FROM now() - min(queued_at)), 0)::float8 FROM cdn_purges`).Scan(&n, &age)
	if err != nil {
		return
	}
	j.Metrics.queue.Set(float64(n))
	j.Metrics.oldest.Set(age)
}

type purgeWorker struct {
	river.WorkerDefaults[PurgeArgs]
	job *Job
}

func (w *purgeWorker) Work(ctx context.Context, _ *river.Job[PurgeArgs]) error {
	tags, err := w.job.RunOnce(ctx)
	if err != nil {
		if w.job.Logger != nil && !errors.Is(err, context.Canceled) {
			w.job.Logger.WarnContext(ctx, "cdn purge failed; tags stay queued", "err", err)
		}
		return err
	}
	if len(tags) > 0 && w.job.Logger != nil {
		w.job.Logger.DebugContext(ctx, "cdn purge", "tags", len(tags))
	}
	return nil
}

// AddWorkers registers the cdn.purge worker.
func (j *Job) AddWorkers(w *river.Workers) {
	river.AddWorker(w, &purgeWorker{job: j})
}

// PeriodicJobs is cdn.purge every 15 s.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(PurgeInterval),
			func() (river.JobArgs, *river.InsertOpts) { return PurgeArgs{}, nil },
			&river.PeriodicJobOpts{ID: "cdn.purge", RunOnStart: true}),
	}
}
