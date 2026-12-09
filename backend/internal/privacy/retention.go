// Package privacy holds the personal-data jobs and flows of M5 (docs/architecture/m5-design.md
// §8): the daily retention job, privacy request intake, erasure and access export.
package privacy

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/riverqueue/river"
)

// Retention kinds, the label values of auc_retention_deleted_total.
const (
	RetentionBidMessages     = "bid_messages"     // bid_texts, 12 months from receipt
	RetentionReports         = "reports"          // closed reports, 12 months after closing
	RetentionPrivacyRequests = "privacy_requests" // personal fields, 30 days after closing (rows redacted, not deleted)
	RetentionAdminAudit      = "admin_audit"      // 2 years
)

// retentionBatch is the rows one statement touches; a kind loops until a batch is short.
const retentionBatch = 5000

// retentionRules are the statements of §8.4, in order. Each touches at most $1 rows and
// returns how many it did. The admin_audit trigger allows exactly the 2-year delete.
var retentionRules = []struct {
	kind string
	sql  string
}{
	{RetentionBidMessages, `DELETE FROM bid_texts WHERE bid_id IN (
		SELECT bid_id FROM bid_texts WHERE expires_at <= now() LIMIT $1)`},
	{RetentionReports, `DELETE FROM reports WHERE id IN (
		SELECT id FROM reports WHERE status <> 'open' AND resolved_at < now() - interval '12 months' LIMIT $1)`},
	{RetentionPrivacyRequests, `UPDATE privacy_requests SET handles = NULL, nicknames = NULL, details = NULL,
		twitch_user_id = NULL, requester_user_id = NULL, redacted_at = now()
		WHERE id IN (SELECT id FROM privacy_requests
			WHERE closed_at < now() - interval '30 days' AND redacted_at IS NULL LIMIT $1)`},
	{RetentionAdminAudit, `DELETE FROM admin_audit WHERE id IN (
		SELECT id FROM admin_audit WHERE at < now() - interval '2 years' LIMIT $1)`},
}

// RetentionMetrics are the job's metrics (alert: not run in 26 h).
type RetentionMetrics struct {
	deleted     *prometheus.CounterVec
	lastSuccess prometheus.Gauge
}

// NewRetentionMetrics returns unregistered metrics; register Collectors in the process registry.
func NewRetentionMetrics() *RetentionMetrics {
	m := &RetentionMetrics{
		deleted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_retention_deleted_total",
			Help: "Rows removed (or, for privacy_requests, redacted) by the privacy.retention job, by kind.",
		}, []string{"kind"}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_retention_last_success_timestamp_seconds",
			Help: "Unix time of the last privacy.retention run that finished every kind.",
		}),
	}
	for _, r := range retentionRules {
		m.deleted.WithLabelValues(r.kind)
	}
	return m
}

// Collectors returns every metric, for the process registry.
func (m *RetentionMetrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.deleted, m.lastSuccess}
}

// RunRetention applies every rule of §8.4 and returns the rows touched per kind. It stops at
// the first error (the job is retried; every rule is idempotent).
func RunRetention(ctx context.Context, pool *pgxpool.Pool, m *RetentionMetrics) (map[string]int64, error) {
	counts := make(map[string]int64, len(retentionRules))
	for _, r := range retentionRules {
		for {
			tag, err := pool.Exec(ctx, r.sql, retentionBatch)
			if err != nil {
				return counts, fmt.Errorf("privacy: retention %s: %w", r.kind, err)
			}
			n := tag.RowsAffected()
			counts[r.kind] += n
			if m != nil && n > 0 {
				m.deleted.WithLabelValues(r.kind).Add(float64(n))
			}
			if n < retentionBatch {
				break
			}
		}
	}
	if m != nil {
		m.lastSuccess.SetToCurrentTime()
	}
	return counts, nil
}

// RetentionArgs is privacy.retention (daily, on start).
type RetentionArgs struct{}

// Kind implements river.JobArgs.
func (RetentionArgs) Kind() string { return "privacy.retention" }

// InsertOpts makes the job unique per 20 hours, so restarts do not queue duplicates.
func (RetentionArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 20 * time.Hour}}
}

type retentionWorker struct {
	river.WorkerDefaults[RetentionArgs]
	pool    *pgxpool.Pool
	metrics *RetentionMetrics
	logger  *slog.Logger
}

func (w *retentionWorker) Work(ctx context.Context, _ *river.Job[RetentionArgs]) error {
	counts, err := RunRetention(ctx, w.pool, w.metrics)
	if err != nil {
		return err
	}
	w.logger.InfoContext(ctx, "privacy retention",
		RetentionBidMessages, counts[RetentionBidMessages], RetentionReports, counts[RetentionReports],
		RetentionPrivacyRequests, counts[RetentionPrivacyRequests], RetentionAdminAudit, counts[RetentionAdminAudit])
	return nil
}

// AddRetentionWorker registers privacy.retention.
func AddRetentionWorker(w *river.Workers, pool *pgxpool.Pool, m *RetentionMetrics, logger *slog.Logger) {
	river.AddWorker(w, &retentionWorker{pool: pool, metrics: m, logger: logger})
}

// PeriodicJobs is privacy.retention every 24 hours and on start.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return RetentionArgs{}, nil },
			&river.PeriodicJobOpts{ID: "privacy.retention", RunOnStart: true}),
	}
}
