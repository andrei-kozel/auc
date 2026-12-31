package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/riverqueue/river"

	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/twitch"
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

	// OnChange runs after a connection's status, listening, counts or rewards changed (WS
	// "integrations" message, m3-design §7.3). Must not block.
	OnChange func(streamerID string, version int)

	HTTPClient *http.Client     // nil: a client with a 10 s timeout
	NewID      func() string    // nil: UUIDv7
	Now        func() time.Time // nil: time.Now
	// RewardsBudget bounds the synchronous part of PUT /rewards, lock wait included (default
	// 9 s: well inside the server's 15 s write timeout with the reads around it).
	RewardsBudget time.Duration
	// ConnectLimit and RewardsLimit are the per-user limits of the connect and rewards PUT
	// routes; nil = m3-design §7.1 (connect 5 per minute; rewards burst 3, then 1 per 2 s).
	ConnectLimit *httpx.KeyLimiter
	RewardsLimit *httpx.KeyLimiter
	// CheckLimit and ListeningLimit: nil = check 1 per 10 s, listening burst 3 then 1 per 2 s.
	CheckLimit     *httpx.KeyLimiter
	ListeningLimit *httpx.KeyLimiter
}

// Service is the Twitch integration. It implements Events and Directory.
type Service struct {
	opts    Options
	client  *twitch.Client
	tokens  *tokenStore
	metrics *twitch.Metrics
	gauge   *prometheus.GaugeVec
	// staleSubs is auc_twitch_stale_subscriptions (set by twitch.reconcile).
	staleSubs prometheus.Gauge
	// callback is EventSubCallbackURL + "/<key id of the signing secret>" (§5.3).
	callback string

	ingest Ingest
	jobs   *river.Client[pgx.Tx]

	dirMu sync.Mutex
	dir   map[string]dirEntry // broadcaster id → cached lookup

	// Per-user limits of the connect and rewards PUT routes (m3-design §7.1).
	connectLimit   *httpx.KeyLimiter
	rewardsLimit   *httpx.KeyLimiter
	checkLimit     *httpx.KeyLimiter
	listeningLimit *httpx.KeyLimiter

	openMu   sync.Mutex
	openWant map[string]bool // streamer id → latest SetOpen value not yet written
	openNow  map[string]bool // streamers whose auction is open, for a connection made meanwhile
	openWake chan struct{}
}

type dirEntry struct {
	c  Connection
	ok bool
	at time.Time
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
	if opts.NewID == nil {
		opts.NewID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RewardsBudget <= 0 {
		opts.RewardsBudget = 9 * time.Second
	}
	opts.PublicBaseURL = strings.TrimRight(opts.PublicBaseURL, "/")
	s := &Service{
		opts: opts, metrics: twitch.NewMetrics(), dir: map[string]dirEntry{},
		openWant: map[string]bool{}, openNow: map[string]bool{}, openWake: make(chan struct{}, 1),
		connectLimit: opts.ConnectLimit, rewardsLimit: opts.RewardsLimit,
		checkLimit: opts.CheckLimit, listeningLimit: opts.ListeningLimit,
		gauge: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "auc_integrations",
			Help: "Integration connections by provider and status (refreshed by twitch.reconcile).",
		}, []string{"provider", "status"}),
	}
	s.staleSubs = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "auc_twitch_stale_subscriptions",
		Help: "Our enabled EventSub subscriptions signed with an older secret (0 = a secret rotation is complete).",
	})
	s.callback = callbackWithKey(opts.EventSubCallbackURL, s.signingSecret())
	if s.connectLimit == nil {
		s.connectLimit = httpx.NewKeyLimiter(12*time.Second, 5)
	}
	if s.rewardsLimit == nil {
		s.rewardsLimit = httpx.NewKeyLimiter(2*time.Second, 3)
	}
	if s.checkLimit == nil {
		s.checkLimit = httpx.NewKeyLimiter(10*time.Second, 1)
	}
	if s.listeningLimit == nil {
		s.listeningLimit = httpx.NewKeyLimiter(2*time.Second, 3)
	}
	s.tokens = &tokenStore{s: s, cache: map[string]cachedToken{}}
	s.client = twitch.New(twitch.Config{
		ClientID: opts.ClientID, ClientSecret: opts.ClientSecret, Issuer: opts.Issuer, APIURL: opts.APIURL,
		HTTPClient: opts.HTTPClient, Users: s.tokens, Metrics: s.metrics, Now: opts.Now,
	})
	return s, nil
}

func (s *Service) now() time.Time { return s.opts.Now() }

// callbackWithKey adds the key id of the signing secret to the EventSub callback, so that
// the subscriptions signed with an older secret can be found after a rotation (Twitch never
// returns a subscription's secret). The key id is 8 hex digits of SHA-256 over a label and
// the secret: it identifies a secret without revealing a strong one.
func callbackWithKey(base, secret string) string {
	if base == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("auc/eventsub-key-id/v1:" + secret))
	return strings.TrimRight(base, "/") + "/" + hex.EncodeToString(sum[:4])
}

// ourCallback reports whether cb is this deployment's callback with any key id: the bare
// base, base/<key id> (one path segment), or the earlier base?k=<key id>. Everything but the
// current callback is then replaced as "another key id".
func (s *Service) ourCallback(cb string) bool {
	base := strings.TrimRight(s.opts.EventSubCallbackURL, "/")
	if base == "" {
		return false
	}
	if cb == base || strings.HasPrefix(cb, base+"?") {
		return true
	}
	key, ok := strings.CutPrefix(cb, base+"/")
	return ok && key != "" && !strings.ContainsAny(key, "/?#")
}

// Configured reports whether Twitch credentials are set.
func (s *Service) Configured() bool { return s.opts.ClientID != "" && s.opts.ClientSecret != "" }

// SetIngest sets the ingest service (built after this one; it uses Directory).
func (s *Service) SetIngest(i Ingest) { s.ingest = i }

// SetJobs sets the River client used to enqueue twitch.* jobs (insert-only is enough).
func (s *Service) SetJobs(c *river.Client[pgx.Tx]) { s.jobs = c }

// Client is the Twitch client (tests, tools and the moderator import).
func (s *Service) Client() *twitch.Client { return s.client }

// Redemptions returns the Twitch client bound to the connections' user tokens.
func (s *Service) Redemptions() Redemptions { return redemptions{c: s.client} }

// Collectors are this package's Prometheus metrics, for the process registry:
// auc_twitch_requests_total{endpoint, class}, auc_twitch_token_refresh_total{result},
// auc_integrations{provider, status}.
func (s *Service) Collectors() []prometheus.Collector {
	return append(s.metrics.Collectors(), s.gauge, s.staleSubs)
}

// ---------------------------------------------------------------------------------------
// SetOpen (m3-design §5.5)

// SetOpen records whether the streamer's live auction has a running timer, from engine
// OnAuctionOpen. It never blocks: the latest value per streamer is written, and the reward
// flags applied, by the Run loop.
func (s *Service) SetOpen(_ context.Context, streamerID string, open bool) {
	s.openMu.Lock()
	s.openWant[streamerID] = open // one entry per streamer: bounded by the streamers
	if open {
		s.openNow[streamerID] = true
	} else {
		delete(s.openNow, streamerID)
	}
	s.openMu.Unlock()
	select {
	case s.openWake <- struct{}{}:
	default:
	}
}

// repeatOpen writes an open auction again: its SetOpen came before the connection was stored.
func (s *Service) repeatOpen(streamerID string) {
	s.openMu.Lock()
	defer s.openMu.Unlock()
	if _, newer := s.openWant[streamerID]; newer || !s.openNow[streamerID] {
		return
	}
	s.openWant[streamerID] = true
	select {
	case s.openWake <- struct{}{}:
	default:
	}
}

// Run writes SetOpen changes, and evicts idle rate-limit buckets, until ctx ends. A failed write is retried after a second
// unless a newer value replaced it.
func (s *Service) Run(ctx context.Context) {
	go s.connectLimit.Run(ctx)
	go s.rewardsLimit.Run(ctx)
	go s.checkLimit.Run(ctx)
	go s.listeningLimit.Run(ctx)
	retry := time.NewTicker(time.Second)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.openWake:
		case <-retry.C:
		}
		s.openMu.Lock()
		batch := s.openWant
		s.openWant = map[string]bool{}
		s.openMu.Unlock()
		// A few writes at a time, so one slow write does not hold back every streamer.
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for streamerID, open := range batch {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				if err := s.writeOpen(ctx, streamerID, open); err != nil {
					if ctx.Err() != nil {
						return
					}
					s.opts.Logger.WarnContext(ctx, "integrations: write open", "err", err)
					s.openMu.Lock()
					if _, newer := s.openWant[streamerID]; !newer {
						s.openWant[streamerID] = open
					}
					s.openMu.Unlock()
				}
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}
	}
}

func (s *Service) writeOpen(ctx context.Context, streamerID string, open bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// The flag and its apply job commit together: if the insert failed after the UPDATE had
	// committed, the retry would find nothing to change and the job would be lost.
	return db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		var connID string
		err := tx.QueryRow(ctx, `UPDATE integration_connections SET open = $2, updated_at = now()
			WHERE streamer_id = $1 AND provider = 'twitch' AND open <> $2 RETURNING id::text`, streamerID, open).Scan(&connID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // not connected, or no change
		}
		if err != nil {
			return err
		}
		return s.enqueueApply(ctx, tx, connID)
	})
}

// ---------------------------------------------------------------------------------------
// Directory

// dirTTL caches a connection 30 s (m3-design §6.2); "not connected" only 5 s, so a
// reconnect is seen quickly by other instances.
const (
	dirTTL         = 30 * time.Second
	dirNegativeTTL = 5 * time.Second
)

// ByBroadcaster implements Directory.
func (s *Service) ByBroadcaster(ctx context.Context, broadcasterID string) (Connection, bool, error) {
	now := s.now()
	s.dirMu.Lock()
	e, hit := s.dir[broadcasterID]
	s.dirMu.Unlock()
	if hit && (e.ok && now.Sub(e.at) < dirTTL || !e.ok && now.Sub(e.at) < dirNegativeTTL) {
		return e.c, e.ok, nil
	}
	c, err := s.connByBroadcaster(ctx, s.opts.Pool, broadcasterID)
	e = dirEntry{at: now}
	switch {
	case errors.Is(err, errNoConnection):
	case err != nil:
		return Connection{}, false, err
	default:
		e.c, e.ok = c.public(), true
	}
	s.dirMu.Lock()
	if len(s.dir) > 50000 {
		clear(s.dir)
	}
	s.dir[broadcasterID] = e
	s.dirMu.Unlock()
	return e.c, e.ok, nil
}

func (s *Service) forgetBroadcaster(broadcasterID string) {
	s.dirMu.Lock()
	delete(s.dir, broadcasterID)
	s.dirMu.Unlock()
}

// OwnsReward implements Directory.
func (s *Service) OwnsReward(ctx context.Context, connectionID, rewardID string) (bool, error) {
	if rewardID == "" {
		return false, nil
	}
	var ok bool
	err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM twitch_rewards
		WHERE connection_id = $1 AND twitch_reward_id = $2)`, connectionID, rewardID).Scan(&ok)
	return ok, err
}

// ---------------------------------------------------------------------------------------
// Redemptions

type redemptions struct{ c *twitch.Client }

func toHelixStatus(s string) (string, error) {
	switch s {
	case "fulfilled":
		return twitch.StatusFulfilled, nil
	case "canceled":
		return twitch.StatusCanceled, nil
	}
	return "", errors.New("integrations: status must be fulfilled or canceled")
}

func statusMap(rs []twitch.Redemption) map[string]string {
	out := make(map[string]string, len(rs))
	for _, r := range rs {
		out[r.ID] = strings.ToLower(r.Status)
	}
	return out
}

func (r redemptions) UpdateRedemptionStatus(ctx context.Context, connectionID, rewardID string, ids []string, status string) (map[string]string, error) {
	st, err := toHelixStatus(status)
	if err != nil {
		return nil, err
	}
	rs, err := r.c.ForConnection(connectionID).UpdateRedemptionStatus(ctx, rewardID, ids, st)
	if err != nil {
		return nil, err
	}
	return statusMap(rs), nil
}

func (r redemptions) GetRedemptions(ctx context.Context, connectionID, rewardID string, ids []string) (map[string]string, error) {
	rs, err := r.c.ForConnection(connectionID).GetRedemptions(ctx, rewardID, ids)
	if err != nil {
		return nil, err
	}
	return statusMap(rs), nil
}
