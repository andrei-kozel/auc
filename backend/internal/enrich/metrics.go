package enrich

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics of the provider calls. Labels are bounded sets.
type Metrics struct {
	calls    *prometheus.CounterVec   // role, call, result
	duration *prometheus.HistogramVec // role, call
	cost     *prometheus.CounterVec   // provider
}

// NewMetrics returns unregistered metrics; register Collectors in the process registry.
func NewMetrics() *Metrics {
	return &Metrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_ai_calls_total",
			Help: "AI provider calls by role (main, backup), call (identify, judge) and result (ok, refused, invalid, timeout, network, auth, rate, http, skipped). Alert on any auth: the key does not work.",
		}, []string{"role", "call", "result"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "auc_ai_call_seconds",
			Help:    "Duration of AI provider calls.",
			Buckets: []float64{.25, .5, 1, 1.5, 2, 3, 4, 5, 7},
		}, []string{"role", "call"}),
		cost: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_ai_cost_usd_total",
			Help: "Estimated spend on AI providers in US dollars.",
		}, []string{"provider"}),
	}
}

// Collectors returns every metric, for the process registry.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.calls, m.duration, m.cost}
}

func (m *Metrics) observe(role, call string, d time.Duration, u Usage, err error) {
	m.calls.WithLabelValues(role, call, resultLabel(err)).Inc()
	m.duration.WithLabelValues(role, call).Observe(d.Seconds())
	if u.CostMicros > 0 {
		m.cost.WithLabelValues(u.Provider).Add(float64(u.CostMicros) / 1e6)
	}
}

func resultLabel(err error) string {
	var pe *ProviderError
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrRefused):
		return "refused"
	case !errors.As(err, &pe):
		return "invalid"
	case errors.Is(pe, context.DeadlineExceeded):
		return "timeout"
	case pe.Status == 0:
		return "network"
	case pe.Status == http.StatusUnauthorized || pe.Status == http.StatusForbidden:
		return "auth"
	case pe.Status == http.StatusTooManyRequests:
		return "rate"
	}
	return "http"
}
