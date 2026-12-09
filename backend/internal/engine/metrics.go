package engine

import (
	"errors"

	"github.com/prometheus/client_golang/prometheus"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/obs"
)

// engineMetrics are the engine's series (m1-design §4.10). No per-auction labels: the code
// label of auc_commands_total is the bounded error-code set of §4.9.
type engineMetrics struct {
	actorsLive     prometheus.Gauge
	mailboxDepth   prometheus.Histogram
	batchSize      prometheus.Histogram
	commitSeconds  prometheus.Histogram
	commands       *prometheus.CounterVec
	leaseLost      prometheus.Counter
	snapshots      prometheus.Counter
	reloads        prometheus.Counter
	brokenLoads    prometheus.Counter
	spins          prometheus.Counter     // auc_wheel_spins_total{wheel="auction"}
	deliveries     *prometheus.CounterVec // auc_deliveries_total{outcome}
	inboxConflicts prometheus.Counter     // auc_inbox_conflicts_total
	grantsReloads  prometheus.Counter     // auc_grants_reloads_total
	forbidden      *prometheus.CounterVec // auc_forbidden_total{kind="command"|"read"}
	// Rollback (m4-design §6.7): preparation time, the cache, and rollback commands by result.
	rollbackPrepare prometheus.Histogram   // auc_rollback_prepare_seconds
	rollbackCache   *prometheus.CounterVec // auc_rollback_prepare_cache_total{result="hit"|"miss"}
	rollbacks       *prometheus.CounterVec // auc_rollbacks_total{result}
	// Public live board (m5-design §3.3).
	publicBuilds   prometheus.Counter     // auc_public_live_builds_total
	publicRequests *prometheus.CounterVec // auc_public_live_requests_total{result="hit|stale|build"}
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
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_deliveries_total", Help: "Inbox rows handed to live auctions, by outcome (delivered, duplicate, limit, noAuction, error).",
		}, []string{"outcome"}),
		inboxConflicts: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_inbox_conflicts_total", Help: "Batches rolled back because an inbox row they consumed was no longer pending.",
		}),
		grantsReloads: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_grants_reloads_total", Help: "Loads of a streamer's moderator grants.",
		}),
		forbidden: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_forbidden_total", Help: "Requests refused as forbidden, by kind (command or read).",
		}, []string{"kind"}),
		rollbackPrepare: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "auc_rollback_prepare_seconds", Help: "Duration of a rollback preparation (reading state(N) from the log).",
			Buckets: []float64{.01, .05, .1, .25, .5, 1, 2, 3, 5, 10},
		}),
		rollbackCache: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_rollback_prepare_cache_total", Help: "Rollback inputs taken from the cache (hit) or prepared (miss).",
		}, []string{"result"}),
		rollbacks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_rollbacks_total", Help: "Rollback commands by result code (ok or an error code).",
		}, []string{"result"}),
		publicBuilds: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_public_live_builds_total", Help: "Public live snapshots built.",
		}),
		publicRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_public_live_requests_total", Help: "Public live snapshot reads by result (hit: fresh cache, stale: cache under 500 ms old, build).",
		}, []string{"result"}),
	}
	em.spins = m.WheelSpin(obs.WheelAuction) // m nil: a private counter
	reg.MustRegister(em.actorsLive, em.mailboxDepth, em.batchSize, em.commitSeconds, em.commands,
		em.leaseLost, em.snapshots, em.reloads, em.brokenLoads, em.deliveries, em.inboxConflicts, em.grantsReloads, em.forbidden,
		em.rollbackPrepare, em.rollbackCache, em.rollbacks, em.publicBuilds, em.publicRequests)
	return em
}

// Kinds of auc_forbidden_total.
const (
	forbiddenCommand = "command"
	forbiddenRead    = "read"
)

// refused counts err in auc_forbidden_total{kind} when it is ErrForbidden or the domain's
// forbidden (a permission the actor lacks), and returns it.
func (m *engineMetrics) refused(kind string, err error) error {
	if errors.Is(err, ErrForbidden) || auction.CodeOf(err) == auction.CodeForbidden {
		m.forbidden.WithLabelValues(kind).Inc()
	}
	return err
}

func (m *engineMetrics) command(err error) {
	if isWarning(err) {
		err = nil // committed: a success with a warning, not a failure (M3 review M1)
	}
	m.commands.WithLabelValues(ErrorCode(err)).Inc()
}

// isWarning reports whether err is a success with a warning: the command committed and its
// result is valid (RedemptionsSkippedError, ErrStillCounted).
func isWarning(err error) bool {
	var skipped *RedemptionsSkippedError
	return errors.As(err, &skipped) || errors.Is(err, ErrStillCounted)
}
