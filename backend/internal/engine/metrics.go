package engine

import (
	"github.com/prometheus/client_golang/prometheus"

	"auc/backend/internal/platform/obs"
)

// engineMetrics are the engine's series (m1-design §4.10). No per-auction labels: the code
// label of auc_commands_total is the bounded error-code set of §4.9.
type engineMetrics struct {
	actorsLive    prometheus.Gauge
	mailboxDepth  prometheus.Histogram
	batchSize     prometheus.Histogram
	commitSeconds prometheus.Histogram
	commands      *prometheus.CounterVec
	leaseLost     prometheus.Counter
	snapshots     prometheus.Counter
	reloads       prometheus.Counter
	brokenLoads   prometheus.Counter
	spins         prometheus.Counter // auc_wheel_spins_total{wheel="auction"}
}

func newEngineMetrics(m *obs.Metrics) *engineMetrics {
	reg := prometheus.NewRegistry()
	if m != nil {
		reg = m.Registry
	}
	em := &engineMetrics{
		actorsLive: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "auc_actors_live", Help: "Auction actors running on this instance.",
		}),
		mailboxDepth: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "auc_actor_mailbox_depth", Help: "Commands waiting in an actor's mailbox when a batch starts.",
			Buckets: []float64{0, 1, 2, 4, 8, 16, 32, 64, 128, 256},
		}),
		batchSize: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "auc_actor_batch_size", Help: "Commands per actor batch (one commit).",
			Buckets: []float64{1, 2, 4, 8, 16, 32, 64},
		}),
		commitSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "auc_event_commit_seconds", Help: "Duration of a batch's commit transaction.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1},
		}),
		commands: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_commands_total", Help: "Auction commands by result code (ok or an error code).",
		}, []string{"code"}),
		leaseLost: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_lease_lost_total", Help: "Actors stopped because their lease was taken or not renewed.",
		}),
		snapshots: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_snapshot_writes_total", Help: "Auction snapshots written.",
		}),
		reloads: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_actor_reloads_total", Help: "Actor reloads from the database after a failed batch.",
		}),
		brokenLoads: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_actor_broken_loads_total", Help: "Auctions whose stored state failed to replay or check.",
		}),
	}
	em.spins = m.WheelSpin(obs.WheelAuction) // m nil: a private counter
	reg.MustRegister(em.actorsLive, em.mailboxDepth, em.batchSize, em.commitSeconds, em.commands,
		em.leaseLost, em.snapshots, em.reloads, em.brokenLoads)
	return em
}

func (m *engineMetrics) command(err error) {
	m.commands.WithLabelValues(ErrorCode(err)).Inc()
}
