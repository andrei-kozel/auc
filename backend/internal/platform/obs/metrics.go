// Package obs holds Prometheus metrics. They are served on METRICS_ADDR (internal only,
// never through the edge) and shipped to Grafana Cloud by Alloy. Labels are bounded: no
// per-streamer, per-auction, per-user or per-IP labels, because the free tier allows 10k
// active series (docs/architecture/README.md §Observability).
package obs

import (
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics is the process-wide registry and the collectors the platform updates.
type Metrics struct {
	Registry     *prometheus.Registry
	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	wsConns      prometheus.Gauge
	wheelSpins   *prometheus.CounterVec
}

// New creates the registry with Go runtime, process and build-info collectors.
func New(version string, roles []string) *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "auc_build_info",
		Help:        "Build and role information; always 1.",
		ConstLabels: prometheus.Labels{"version": version, "roles": strings.Join(roles, ",")},
	})
	build.Set(1)
	m := &Metrics{
		Registry: reg,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_http_requests_total",
			Help: "HTTP requests by route group, method and status class.",
		}, []string{"group", "method", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "auc_http_request_duration_seconds",
			Help:    "HTTP request latency by route group.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}, []string{"group"}),
		wsConns: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_ws_connections",
			Help: "Open privileged WebSocket connections.",
		}),
		wheelSpins: NewWheelSpins(),
	}
	reg.MustRegister(build, m.httpRequests, m.httpDuration, m.wsConns, m.wheelSpins)
	return m
}

// Wheel names for WheelSpin.
const (
	WheelAuction = "auction" // the live auction's wheel (wheel.spin)
	WheelOwn     = "own"     // the streamer's own wheel list (POST /api/v1/wheel/spin)
)

// NewWheelSpins returns an unregistered auc_wheel_spins_total, for components built without
// the process registry (tests).
func NewWheelSpins() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "auc_wheel_spins_total",
		Help: "Wheel spins drawn, by wheel (auction or own).",
	}, []string{"wheel"})
}

// WheelSpin returns the spin counter of one wheel (WheelAuction or WheelOwn). m may be nil:
// the counter then counts into a private vector.
func (m *Metrics) WheelSpin(wheel string) prometheus.Counter {
	if m == nil {
		return NewWheelSpins().WithLabelValues(wheel)
	}
	return m.wheelSpins.WithLabelValues(wheel)
}

// Handler serves /metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{Registry: m.Registry})
}

// ObserveHTTP records a finished request on the public listener. The group comes from the
// path prefix, so label values are a fixed small set.
func (m *Metrics) ObserveHTTP(r *http.Request, status int, d time.Duration) {
	m.observe(RouteGroup(r.URL.Path), r, status, d)
}

// ObserveInternalHTTP records a finished request on the private /internal listener. Only
// that listener reports the "internal" group, so outside probes of /internal/... on the
// public listener cannot inflate it.
func (m *Metrics) ObserveInternalHTTP(r *http.Request, status int, d time.Duration) {
	m.observe("internal", r, status, d)
}

func (m *Metrics) observe(group string, r *http.Request, status int, d time.Duration) {
	m.httpRequests.WithLabelValues(group, method(r.Method), statusClass(status)).Inc()
	m.httpDuration.WithLabelValues(group).Observe(d.Seconds())
}

// WSConnChange adjusts the open-socket gauge (realtime.Options.OnConnChange).
func (m *Metrics) WSConnChange(delta int) { m.wsConns.Add(float64(delta)) }

// RegisterPool exposes pgx pool saturation.
func (m *Metrics) RegisterPool(pool *pgxpool.Pool) {
	gauge := func(name, help string, f func(*pgxpool.Stat) float64) prometheus.Collector {
		return prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, func() float64 { return f(pool.Stat()) })
	}
	m.Registry.MustRegister(
		gauge("auc_db_pool_acquired_conns", "Connections in use.", func(s *pgxpool.Stat) float64 { return float64(s.AcquiredConns()) }),
		gauge("auc_db_pool_total_conns", "Open connections.", func(s *pgxpool.Stat) float64 { return float64(s.TotalConns()) }),
		gauge("auc_db_pool_max_conns", "Pool size limit.", func(s *pgxpool.Stat) float64 { return float64(s.MaxConns()) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "auc_db_pool_empty_acquire_total", Help: "Acquires that had to wait for a connection."},
			func() float64 { return float64(pool.Stat().EmptyAcquireCount()) }),
	)
}

// RouteGroup maps a path on the public listener to its route group. /internal is not served
// there, so it falls into "other"; see ObserveInternalHTTP.
func RouteGroup(path string) string {
	switch {
	case strings.HasPrefix(path, "/api/public/"):
		return "public"
	case strings.HasPrefix(path, "/api/v1/"):
		return "api"
	case strings.HasPrefix(path, "/admin/api/"):
		return "admin"
	case path == "/ws":
		return "ws"
	case strings.HasPrefix(path, "/webhooks/"):
		return "webhooks"
	case path == "/healthz" || path == "/readyz":
		return "health"
	}
	return "other"
}

func method(m string) string {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return m
	}
	return "other"
}

func statusClass(code int) string {
	switch {
	case code < 200:
		return "1xx"
	case code < 300:
		return "2xx"
	case code < 400:
		return "3xx"
	case code < 500:
		return "4xx"
	}
	return "5xx"
}
