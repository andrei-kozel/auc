package aicheck

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/auction"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
	"auc/backend/internal/features"
)

// Switches answers the operator's switches (*features.Store).
type Switches interface {
	On(ctx context.Context, name string) (bool, error)
}

// Plans answers what a streamer's plan allows (*plan.Service).
type Plans interface {
	For(ctx context.Context, userID string) (plan.Entitlements, error)
}

// Titles is the catalogue (*catalog.Store).
type Titles interface {
	Lookup(ctx context.Context, q catalog.Query) ([]catalog.Item, error)
	ByLink(ctx context.Context, url string) (catalog.Item, bool, error)
	Get(ctx context.Context, ids []string) ([]catalog.Item, error)
}

// Engine takes the results (*engine.Engine).
type Engine interface {
	ApplyCheck(ctx context.Context, auctionID, inboxID string, run int64, c auction.BidCheck, guess *auction.CheckGuess) (applied bool, err error)
}

// Jobs inserts River jobs.
type Jobs interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Options configure a Service.
type Options struct {
	Pool     *pgxpool.Pool
	Logger   *slog.Logger
	Model    enrich.Model // nil = no provider is configured: AI is off
	Switches Switches
	Plans    Plans
	Titles   Titles
	// DailyCapMicros is the most all checks may cost per UTC day.
	DailyCapMicros int64
	Now            func() time.Time // default time.Now
}

// Service decides whether AI checks run and runs them.
type Service struct {
	opts   Options
	log    *slog.Logger
	store  *Store
	jobs   Jobs
	engine Engine
	checks *prometheus.CounterVec // result
	took   prometheus.Histogram
}

// New returns a Service. Call SetJobs, and SetEngine in a process that runs the jobs, before
// anything is served.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{opts: o, log: o.Logger, store: NewStore(o.Pool),
		checks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_ai_checks_total",
			Help: "Finished AI checks by result: a route (add, review, rejected, links), an unavailable reason, or dropped.",
		}, []string{"result"}),
		took: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "auc_ai_check_seconds",
			Help:    "Time from a bid's arrival to its AI result.",
			Buckets: []float64{.1, .5, 1, 2, 3, 5, 7, 10, 15, 20, 30, 60},
		}),
	}
}

// Collectors returns the metrics, for the process registry.
func (s *Service) Collectors() []prometheus.Collector {
	return []prometheus.Collector{s.checks, s.took}
}

// SetJobs sets the job client.
func (s *Service) SetJobs(j Jobs) { s.jobs = j }

// SetEngine sets the auction engine.
func (s *Service) SetEngine(e Engine) { s.engine = e }

// Store returns the SQL behind the service.
func (s *Service) Store() *Store { return s.store }

// available reports whether AI checks run at all here: switched on, with a provider.
func (s *Service) available(ctx context.Context) (bool, error) {
	if s.opts.Model == nil {
		return false, nil
	}
	return s.opts.Switches.On(ctx, features.AI)
}

// allowed returns the streamer's settings and entitlements; on reports whether AI checks their
// bids.
func (s *Service) allowed(ctx context.Context, streamerID string) (set Settings, ent plan.Entitlements, on bool, err error) {
	if on, err = s.available(ctx); err != nil || !on {
		return set, ent, false, err
	}
	if set, err = s.store.Settings(ctx, streamerID); err != nil || !set.On {
		return set, ent, false, err
	}
	ent, err = s.opts.Plans.For(ctx, streamerID)
	return set, ent, err == nil && ent.AI, err
}

// Intake is engine.Options.AIIntake.
func (s *Service) Intake(ctx context.Context, streamerID string) (auction.AIIntake, error) {
	set, _, on, err := s.allowed(ctx, streamerID)
	if err != nil || !on {
		return auction.AIIntake{}, err
	}
	ai := auction.AIIntake{On: true, MinAmount: set.MinAmount, Version: set.Version}
	if set.AutoRefund {
		if ai.AutoRefund, err = s.opts.Switches.On(ctx, features.AIAutoRefund); err != nil {
			return auction.AIIntake{}, err
		}
	}
	return ai, nil
}

// OnChecks is engine.Options.OnChecks: a row and a job per check, in the engine's transaction.
func (s *Service) OnChecks(ctx context.Context, tx pgx.Tx, streamerID, auctionID string, reqs []auction.CheckRequest) error {
	for _, r := range reqs {
		if _, err := tx.Exec(ctx, `INSERT INTO ai_checks (inbox_id, run, auction_id, streamer_id, item_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, r.InboxID, r.Run, auctionID, streamerID, r.ItemID, s.opts.Now()); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, CheckArgs{InboxID: r.InboxID, Run: r.Run}, nil); err != nil {
			return err
		}
	}
	return nil
}
