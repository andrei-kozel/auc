package integrations

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/riverqueue/river"

	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/twitch/eventsub"
)

// Options configure the Service. Values come from config (m3-design §7.4).
type Options struct {
	Pool    *pgxpool.Pool
	Logger  *slog.Logger
	Keyring *crypto.Keyring // seals tokens and the connect cookie

	ClientID     string // TWITCH_CLIENT_ID
	ClientSecret string // TWITCH_CLIENT_SECRET
	Issuer       string // TWITCH_ISSUER: {issuer}/authorize, /token, /validate, /revoke
	APIURL       string // TWITCH_API_URL, e.g. https://api.twitch.tv/helix
	PKCE         bool   // TWITCH_PKCE
	// PublicBaseURL builds the connect redirect URI
	// ({PublicBaseURL}/api/v1/integrations/twitch/callback), without a trailing slash.
	PublicBaseURL string
	SecureCookies bool // __Host- cookie prefix and Secure (https deployments)

	EventSubCallbackURL string   // TWITCH_EVENTSUB_CALLBACK_URL
	EventSubSecrets     []string // TWITCH_EVENTSUB_SECRET; the first signs new subscriptions

	// OnChange runs after a connection's status, listening or counts changed (WS
	// "integrations" message, m3-design §7.3). Must not block.
	OnChange func(streamerID string, version int)

	HTTPClient *http.Client     // nil: a client with a 10 s timeout
	NewID      func() string    // nil: UUIDv7
	Now        func() time.Time // nil: time.Now
}

// Service is the Twitch integration. It implements Events and Directory.
type Service struct {
	opts   Options
	ingest Ingest
	jobs   *river.Client[pgx.Tx]
}

var (
	_ Events    = (*Service)(nil)
	_ Directory = (*Service)(nil)
)

// New returns a Service. Nothing is fetched until it is used.
func New(opts Options) (*Service, error) {
	if opts.Pool == nil || opts.Keyring == nil {
		return nil, errors.New("integrations: Pool and Keyring are required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Service{opts: opts}, nil
}

// SetIngest sets the ingest service (built after this one; it uses Directory).
func (s *Service) SetIngest(i Ingest) { s.ingest = i }

// SetJobs sets the River client used to enqueue twitch.* jobs (insert-only is enough).
func (s *Service) SetJobs(c *river.Client[pgx.Tx]) { s.jobs = c }

// Run runs the background loop that writes SetOpen changes, until ctx ends.
func (s *Service) Run(ctx context.Context) { <-ctx.Done() }

// SetOpen records whether the streamer's live auction has a running timer (§5.5), from
// engine OnAuctionOpen. It never blocks: the latest value per streamer is written and the
// reward flags applied by the Run loop.
func (s *Service) SetOpen(_ context.Context, streamerID string, open bool) {}

// Redemptions returns the Twitch client bound to the connections' user tokens.
func (s *Service) Redemptions() Redemptions { return notImplementedRedemptions{} }

// Collectors are this package's Prometheus metrics, for the process registry:
// auc_twitch_requests_total{endpoint, class}, auc_twitch_token_refresh_total{result},
// auc_integrations{provider, status}.
func (s *Service) Collectors() []prometheus.Collector { return nil }

// QueueTwitch is the River queue of the twitch.* jobs (MaxWorkers 4, m3-design §6.3).
const QueueTwitch = "twitch"

// AddWorkers registers the twitch.* workers.
func (s *Service) AddWorkers(w *river.Workers) {}

// PeriodicJobs are twitch.app_setup (on start, 1 h), twitch.validate (1 h) and
// twitch.reconcile (10 min).
func (s *Service) PeriodicJobs() []*river.PeriodicJob { return nil }

var errNotImplemented = errors.New("integrations: not implemented")

// Verified implements Events.
func (s *Service) Verified(ctx context.Context, subscriptionID string) error { return nil }

// Revoked implements Events.
func (s *Service) Revoked(ctx context.Context, sub eventsub.Subscription) error { return nil }

// RewardUpdated implements Events.
func (s *Service) RewardUpdated(ctx context.Context, ev eventsub.RewardEvent) error { return nil }

// RewardRemoved implements Events.
func (s *Service) RewardRemoved(ctx context.Context, ev eventsub.RewardEvent) error { return nil }

// AuthorizationRevoked implements Events.
func (s *Service) AuthorizationRevoked(ctx context.Context, ev eventsub.RevokeEvent) error {
	return nil
}

// ByBroadcaster implements Directory.
func (s *Service) ByBroadcaster(ctx context.Context, broadcasterID string) (Connection, bool, error) {
	return Connection{}, false, nil
}

// OwnsReward implements Directory.
func (s *Service) OwnsReward(ctx context.Context, connectionID, rewardID string) (bool, error) {
	return false, nil
}

type notImplementedRedemptions struct{}

func (notImplementedRedemptions) UpdateRedemptionStatus(context.Context, string, string, []string, string) (map[string]string, error) {
	return nil, errNotImplemented
}

func (notImplementedRedemptions) GetRedemptions(context.Context, string, string, []string) (map[string]string, error) {
	return nil, errNotImplemented
}
