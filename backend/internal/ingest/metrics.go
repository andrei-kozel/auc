package ingest

import "github.com/prometheus/client_golang/prometheus"

// Metrics of the inbox and the webhook (m3-design §6.1, §6.3). Labels are bounded sets.
type Metrics struct {
	webhooks   *prometheus.CounterVec // provider, result
	ingested   *prometheus.CounterVec // source
	deliveries *prometheus.CounterVec // outcome (as the engine's, counted here per job)
	delivery   prometheus.Histogram
	lag        prometheus.Gauge
	dropped    *prometheus.CounterVec // reason
	updates    *prometheus.CounterVec // status, result
	unstorable *prometheus.CounterVec // source
}

// NewMetrics returns unregistered metrics; register Collectors in the process registry.
func NewMetrics() *Metrics {
	return &Metrics{
		webhooks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_webhook_requests_total",
			Help: "Provider webhook requests by provider and result.",
		}, []string{"provider", "result"}),
		ingested: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_inbox_ingested_total",
			Help: "Payments stored in the inbox (duplicates not counted), by source.",
		}, []string{"source"}),
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_inbox_delivery_jobs_total",
			Help: "inbox.deliver jobs by outcome (delivered, duplicate, limit, noAuction, rejected).",
		}, []string{"outcome"}),
		delivery: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "auc_inbox_delivery_seconds",
			Help:    "Time from storing a payment in the inbox to its delivery into the auction.",
			Buckets: []float64{.025, .05, .1, .25, .5, 1, 2, 5, 10, 30},
		}),
		lag: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_inbox_lag_seconds",
			Help: "Age of the oldest pending inbox row (alert at 30 s).",
		}),
		dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_inbox_dropped_total",
			Help: "Inbox rows that never reached an auction and were refunded, by reason.",
		}, []string{"reason"}),
		unstorable: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_ingest_unstorable_total",
			Help: "Payments the database refused even without their raw payload: acknowledged, not stored (alert on any).",
		}, []string{"source"}),
		updates: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_redemption_updates_total",
			Help: "Redemption status changes by status and result (ok, an error code, or twitch for changes made on Twitch).",
		}, []string{"status", "result"}),
	}
}

// Collectors returns every metric, for the process registry.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.webhooks, m.ingested, m.deliveries, m.delivery, m.lag, m.dropped, m.updates, m.unstorable}
}
