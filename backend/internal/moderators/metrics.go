package moderators

import "github.com/prometheus/client_golang/prometheus"

// Import metric results: ok, an import_error code, or not_streamer (a user without a handle,
// answered import_error=handle_required).
const (
	resultOK          = "ok"
	resultNotStreamer = "not_streamer"
)

// importResults are the label values of auc_moderator_imports_total, created at zero.
var importResults = []string{resultOK, ImportCancelled, ImportWrongAccount, ImportMissingScopes,
	ImportTwitchUnavailable, ImportExpired, ImportFailed, ImportRateLimited, resultNotStreamer}

// Metrics of the moderators package. Labels are bounded sets.
type Metrics struct {
	imports *prometheus.CounterVec // result
}

// NewMetrics returns unregistered metrics; register Collectors in the process registry.
func NewMetrics() *Metrics {
	m := &Metrics{
		imports: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_moderator_imports_total",
			Help: "Twitch moderator imports by result (ok, an import_error code, or not_streamer).",
		}, []string{"result"}),
	}
	for _, r := range importResults {
		m.imports.WithLabelValues(r)
	}
	return m
}

// Collectors returns every metric, for the process registry.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.imports}
}

func (m *Metrics) imported(result string) { m.imports.WithLabelValues(result).Inc() }
