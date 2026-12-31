// Package app wires the subsystems of one process together, starts the ones its ROLES
// select (ADR-0001) and shuts them down in the order of ADR-0010.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/google/uuid"

	"auc/backend/internal/admin"
	"auc/backend/internal/aicheck"
	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/catalog"
	"auc/backend/internal/cdn"
	"auc/backend/internal/config"
	"auc/backend/internal/dashboard"
	"auc/backend/internal/engine"
	"auc/backend/internal/enrich"
	"auc/backend/internal/features"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/ingest"
	"auc/backend/internal/integrations"
	"auc/backend/internal/jobs"
	"auc/backend/internal/migrations"
	"auc/backend/internal/moderators"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/privacy"
	"auc/backend/internal/publicpage"
	"auc/backend/internal/realtime"
	"auc/backend/internal/saves"
	"auc/backend/internal/settings"
	"auc/backend/internal/twitch"
	"auc/backend/internal/wheel"
)

// App is one running process.
type App struct {
	cfg      config.Config
	logger   *slog.Logger
	pool     *pgxpool.Pool
	metrics  *obs.Metrics
	draining atomic.Bool

	hub *realtime.Hub
	// published is the hub for publishers that are built before it (engine hooks, ingest
	// and integrations services, which run goroutines from New on): nil until buildAPI
	// built the hub, and in processes without the api role.
	published atomic.Pointer[realtime.Hub]
	engine    *engine.Engine
	worker    *river.Client[pgx.Tx]
	// river inserts jobs: the worker client with the worker role, else an insert-only one.
	river *river.Client[pgx.Tx]

	integrations *integrations.Service
	moderators   *moderators.Store
	// pages resolves public handles; the projection drops its entries (local purge hook).
	pages *publicpage.Resolver
	// plans answers entitlements (m5-design §5.4): PLAN_DEFAULT and admin overrides.
	plans  *plan.Service
	ingest *ingest.Service
	// features are the operator's switches, ai the AI checks of bids (M6).
	features *features.Store
	ai       *aicheck.Service
	// startWorker starts the worker (worker.Start); a seam for tests.
	startWorker func(context.Context) error
	servers     []*namedServer
	bgCancel    context.CancelFunc
}

type namedServer struct {
	name string
	srv  *http.Server
	ln   net.Listener
}

// Run starts the process and blocks until ctx is cancelled (SIGTERM) or a listener fails,
// then drains.
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	a, err := New(ctx, cfg, logger)
	if err != nil {
		return err
	}
	return a.Serve(ctx)
}

// New opens the database, migrates and builds every enabled subsystem. Nothing is serving
// yet when it returns.
func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	roles := make([]string, len(cfg.Roles))
	for i, r := range cfg.Roles {
		roles[i] = string(r)
	}
	a := &App{cfg: cfg, logger: logger, metrics: obs.New(cfg.Version, roles)}

	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{
		MaxConns:        cfg.DBMaxConns,
		ApplicationName: "auc/" + cfg.InstanceID,
	})
	if err != nil {
		return nil, err
	}
	a.pool = pool
	a.metrics.RegisterPool(pool)

	if cfg.MigrateOnStart && cfg.Has(config.RoleAPI) {
		// Own short-lived pool: DDL needs a longer statement_timeout than the runtime pool's
		// 5 s, and a short lock_timeout so a blocked ALTER does not queue live traffic.
		if err := migrations.UpWithOwnPool(ctx, cfg.DatabaseURL, "auc/"+cfg.InstanceID+"/migrate", logger); err != nil {
			pool.Close()
			return nil, err
		}
	}

	keyring, err := loadKeyring(cfg, logger)
	if err != nil {
		pool.Close()
		return nil, err
	}

	authStore := auth.NewStore(pool)
	bgCtx, bgCancel := context.WithCancel(context.WithoutCancel(ctx))
	a.bgCancel = bgCancel

	// Twitch channel points (M3): the integration (connections, rewards, Twitch API) and the
	// inbox. Both are needed by the api role (webhook, routes) and the worker role (jobs).
	if err := a.buildIntegrations(keyring); err != nil {
		a.closeAll()
		return nil, err
	}

	a.moderators = moderators.NewStore(pool, moderators.Options{InviteTTL: cfg.InviteTTL})
	a.pages = publicpage.NewResolver(pool)
	a.plans = plan.NewService(pool, plan.Options{Default: plan.Plan(cfg.PlanDefault), MaxModerators: cfg.MaxModerators,
		AIChecksPro: cfg.AIChecksPro, AIChecksTrial: cfg.AIChecksTrial})
	a.features = features.NewStore(pool)
	a.buildAI()

	// The River client exists before the API: handlers insert jobs in their own transactions
	// (the webhook's inbox insert, m3-design §6.3). Workers start only in Serve, after the
	// API has filled in what they need.
	if cfg.Has(config.RoleWorker) {
		purge := a.cdnPurgeJob()
		projector := a.historyProjector()
		titles := catalog.NewImporter(catalog.ImporterOptions{Pool: pool, Logger: logger,
			ContactURL: cfg.CatalogContactURL, SteamKey: cfg.SteamAPIKey})
		retention := privacy.NewRetentionMetrics()
		a.metrics.Registry.MustRegister(retention.Collectors()...)
		w, err := jobs.NewWorkerClient(jobs.Deps{Pool: pool, Logger: logger, AuthStore: authStore,
			WheelStore: wheel.NewStore(pool, wheel.Options{}),
			// Inbox delivery needs the engine, which only the api role builds.
			Inbox: cfg.Has(config.RoleAPI),
			Register: []func(*river.Workers){a.ingest.AddWorkers, a.integrations.AddWorkers,
				func(w *river.Workers) { moderators.AddWorkers(w, a.moderators, logger) }, purge.AddWorkers, projector.AddWorkers, titles.AddWorkers, a.ai.AddWorkers,
				func(w *river.Workers) { privacy.AddRetentionWorker(w, pool, retention, logger) },
				func(w *river.Workers) {
					var exporter privacy.ErasureExporter
					if cfg.ErasureLogPath != "" {
						exporter = privacy.NewFileErasureExporter(cfg.ErasureLogPath)
					} else if cfg.IsProd() {
						logger.Warn("ERASURE_LOG_PATH is not set: completed erasures will not be exported outside PostgreSQL for restore replay")
					}
					privacy.AddEraseWorker(w, privacy.NewEraser(privacy.EraserOptions{
						Pool: pool, Logger: logger, Notify: engineErase{a}, Exporter: exporter,
					}))
				}},
			Periodic: slices.Concat(a.ingest.PeriodicJobs(), a.integrations.PeriodicJobs(), moderators.PeriodicJobs(),
				cdn.PeriodicJobs(), history.PeriodicJobs(), privacy.PeriodicJobs(), a.aiSchedules()),
		})
		if err != nil {
			a.closeAll()
			return nil, err
		}
		a.worker, a.river = w, w
		a.startWorker = w.Start
	} else {
		c, err := jobs.NewInsertClient(pool, logger)
		if err != nil {
			a.closeAll()
			return nil, err
		}
		a.river = c
	}
	a.ingest.SetJobs(a.river)
	a.integrations.SetJobs(a.river)
	a.ai.SetJobs(a.river)
	go a.ingest.Run(bgCtx)
	go a.integrations.Run(bgCtx)

	if cfg.Has(config.RoleAPI) {
		if err := a.buildAPI(bgCtx, authStore, keyring); err != nil {
			a.closeAll()
			return nil, err
		}
	}
	if cfg.Has(config.RoleIngest) {
		// Twitch delivers by webhook to the api role (ADR-0007 revised); leased socket
		// listeners arrive with the first socket provider.
		logger.Info("ingest role enabled; no socket integration sources yet")
	}
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", a.metrics.Handler())
		a.servers = append(a.servers, &namedServer{name: "metrics", srv: newServer(cfg.MetricsAddr, mux)})
	}
	return a, nil
}

// cdnPurgeJob is cdn.purge (m5-design §4.3): it sends queued purge tags to Cloudflare, or
// only deletes them when CLOUDFLARE_API_TOKEN is not set (dev, staging without Cloudflare).
func (a *App) cdnPurgeJob() *cdn.Job {
	m := cdn.NewMetrics()
	a.metrics.Registry.MustRegister(m.Collectors()...)
	job := &cdn.Job{Pool: a.pool, Logger: a.logger, Metrics: m}
	if a.cfg.CloudflarePurgeEnabled() {
		job.Purger = &cdn.Cloudflare{Token: a.cfg.CloudflareAPIToken, ZoneID: a.cfg.CloudflareZoneID}
		job.MinAge = cdn.PurgeSettleDelay
	}
	return job
}

// historyProjector is history.project, history.sweep and history.reconcile (m5-design §2.2).
func (a *App) historyProjector() *history.Projector {
	m := history.NewMetrics()
	a.metrics.Registry.MustRegister(m.Collectors()...)
	return &history.Projector{Pool: a.pool, Logger: a.logger, Metrics: m, OnProjected: a.pages.Invalidate}
}

// queueProjectionTimeout bounds the insert of history.project when an auction ends.
const queueProjectionTimeout = 5 * time.Second

// queueProjection inserts history.project for an auction that just ended. It runs in its
// own goroutine (the engine hook must not block); a failure is logged and the sweep queues
// the projection within 5 minutes.
func (a *App) queueProjection(bgCtx context.Context, auctionID string) {
	ctx, cancel := context.WithTimeout(bgCtx, queueProjectionTimeout)
	defer cancel()
	if _, err := a.river.Insert(ctx, history.ProjectArgs{AuctionID: auctionID}, nil); err != nil && bgCtx.Err() == nil {
		a.logger.Warn("history: queue projection", "auction", auctionID, "err", err)
	}
}

func (a *App) buildAPI(bgCtx context.Context, store *auth.Store, keyring *crypto.Keyring) error {
	cfg := a.cfg
	sessions := auth.NewSessions(store, auth.SessionOptions{Secure: cfg.SecureCookies(), Logger: a.logger})

	var provider auth.IdentityProvider
	if cfg.TwitchClientID != "" && cfg.TwitchClientSecret != "" {
		redirect := cfg.PublicBaseURL.String() + "/api/v1/auth/" + auth.ProviderTwitch + "/callback"
		provider = auth.NewOIDCProvider(auth.TwitchConfig(cfg.TwitchIssuer, cfg.TwitchClientID, cfg.TwitchClientSecret, redirect, cfg.TwitchPKCE))
	} else {
		a.logger.Warn("TWITCH_CLIENT_ID/TWITCH_CLIENT_SECRET not set: login is unavailable")
	}
	// m5-design §7.2: Cloudflare Access in front of the admin host is required before launch
	// (M8); until then the admin login alone protects it.
	if cfg.IsProd() && cfg.AdminEnabled() && !cfg.CFAccessEnabled() {
		a.logger.Warn("ADMIN_BASE_URL is set without CF_ACCESS_TEAM_DOMAIN/CF_ACCESS_AUD: the admin host is not behind Cloudflare Access")
	}

	newID := func() string { return uuid.Must(uuid.NewV7()).String() }
	eng := engine.New(a.pool, a.logger, a.metrics, engine.Options{
		InstanceID:      cfg.InstanceID,
		Entitlements:    auction.Entitlements{MaxBids: cfg.MaxBidsPerAuction, MaxLots: cfg.MaxLotsPerAuction},
		CheckInvariants: !cfg.IsProd(),
		NewID:           newID,
		OnAuctionChange: func(streamerID, auctionID, status string) {
			a.publishTeam(bgCtx, streamerID, realtime.ServerMessage{Type: realtime.MsgAuction, AuctionID: auctionID, Status: status})
			if status == "ended" {
				go a.queueProjection(bgCtx, auctionID)
			}
		},
		// Reward binding (m3-design §5.5) and redemption statuses wanted by a commit (§4.3);
		// neither blocks.
		OnAuctionOpen: func(streamerID, _ string, open bool) {
			a.integrations.SetOpen(bgCtx, streamerID, open)
		},
		OnRedemptions: a.ingest.RedemptionsWanted,
		Grants:        a.moderators,
		OnChecks:      a.ai.OnChecks,
		AIIntake:      a.ai.Intake,
	})
	eng.Start(bgCtx)
	a.engine = eng
	a.ingest.SetEngine(eng)
	a.ai.SetEngine(eng)

	hub := realtime.NewHub(a.logger,
		func(r *http.Request) (realtime.Principal, error) {
			u, err := sessions.Lookup(r)
			if errors.Is(err, auth.ErrNotFound) {
				return realtime.Principal{}, realtime.ErrUnauthenticated
			}
			if err != nil {
				return realtime.Principal{}, err
			}
			// Re-checked on every ping, so a socket does not outlive its session (expiry,
			// cleanup, revocation on another instance). Lookup is cached (30 s) and does not
			// extend the session; only the session cookie is kept, not every cookie the
			// browser sent.
			session, err := r.Cookie(sessions.CookieName())
			if err != nil {
				return realtime.Principal{}, realtime.ErrUnauthenticated // Lookup found one above
			}
			valid := func(ctx context.Context) error {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/ws", nil)
				if err != nil {
					return err
				}
				req.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value})
				switch v, err := sessions.Lookup(req); {
				case errors.Is(err, auth.ErrNotFound):
					return realtime.ErrUnauthenticated
				case err != nil:
					return err
				case v.ID != u.ID || v.SessionID != u.SessionID:
					return realtime.ErrUnauthenticated
				}
				return nil
			}
			return realtime.Principal{UserID: u.ID, SessionID: u.SessionID, Valid: valid}, nil
		},
		eng, // the engine serves subscriptions (m1-design §6.2)
		realtime.Options{
			AllowedOrigins: cfg.AllowedOrigins,
			MaxConns:       cfg.WSMaxConns,
			MaxPerIP:       cfg.WSMaxPerIP,
			OnConnChange:   a.metrics.WSConnChange,
		})
	a.hub = hub
	a.published.Store(hub)

	authHandler := &auth.Handler{
		Logger: a.logger, Store: store, Sessions: sessions, Provider: provider,
		Keyring: keyring, Secure: cfg.SecureCookies(),
		OnSessionEnd: func(sessionID string) { hub.CloseSession(sessionID, realtime.CloseUnauthorized, "logged out") },
		OnUserLogout: func(userID string) { hub.CloseUser(userID, realtime.CloseUnauthorized, "logged out") },
		// Imported Twitch moderators become active when they log in (m4-design §2.3).
		OnLogin: moderators.LoginActivator(a.moderators, eng, hub.PublishUser, cfg.MaxModerators, a.logger),
	}

	// Burst is a few seconds' worth, and at least one request: a rate below 1/s would
	// otherwise truncate to a burst of 0 and refuse everything.
	publicLimiter := httpx.NewIPLimiter(cfg.RatePublicPerIP, burst(cfg.RatePublicPerIP, 3))
	apiLimiter := httpx.NewIPLimiter(cfg.RateAPIPerIP, burst(cfg.RateAPIPerIP, 2))
	go publicLimiter.Run(bgCtx)
	go apiLimiter.Run(bgCtx)

	settingsStore := settings.NewStore(a.pool)
	settingsHandler := &settings.Handler{
		Logger: a.logger, Store: settingsStore,
		OnChange: func(userID string, s dto.Settings) {
			// Hide amounts and Show chances gate the public live board (m5-design §3.2).
			a.pages.InvalidateStreamer(userID)
			eng.SettingsChanged(userID, s.Version, settings.TimerRules(s), settings.WheelRules(s), settings.IntakeRules(s))
			a.publishTeam(bgCtx, userID, realtime.ServerMessage{Type: realtime.MsgSettings, Version: s.Version})
		},
	}

	wheelHandler := wheel.NewHandler(a.logger,
		wheel.NewStore(a.pool, wheel.Options{NewID: newID, Spins: a.metrics.WheelSpin(obs.WheelOwn)}),
		settingsStore,
		func(userID string, version int, spin *dto.Spin, game *dto.WheelGame) {
			hub.PublishUser(userID, realtime.ServerMessage{Type: realtime.MsgWheel, Version: version, Spin: spin, Game: game})
		})
	go wheelHandler.Run(bgCtx)

	// The Twitch moderator import (m4-design §2.3) reuses the M3 Twitch client; without
	// credentials it answers twitch_unavailable.
	var modTwitch *twitch.Client
	if a.integrations.Configured() {
		modTwitch = a.integrations.Client()
	}
	modMetrics := moderators.NewMetrics()
	a.metrics.Registry.MustRegister(modMetrics.Collectors()...)
	modHandler := moderators.NewHandler(moderators.HandlerOptions{
		Store: a.moderators, Logger: a.logger, PublicBaseURL: cfg.PublicBaseURL, MaxModerators: cfg.MaxModerators,
		Notifier: eng,
		Live:     eng.Current,
		Display: func(ctx context.Context, streamerID string) (dto.DisplayView, error) {
			s, err := settingsStore.Get(ctx, streamerID)
			if err != nil {
				return dto.DisplayView{}, err
			}
			return dto.DisplayView{HideAmounts: s.Display.HideAmounts, ShowChances: s.Display.ShowChances, Pinning: s.Display.Pinning}, nil
		},
		PublishUser: hub.PublishUser,
		Twitch:      modTwitch, Keyring: keyring, SecureCookies: cfg.SecureCookies(), PKCE: cfg.TwitchPKCE, Metrics: modMetrics,
		// M3's rule: never revoke a grant of a channel the streamer has connected.
		HasChannelConnection: a.integrations.HasChannelConnection,
	})
	go modHandler.Run(bgCtx)

	routeLimits := httpapi.NewRouteLimits()
	routeLimits.Run(bgCtx)
	webhook := ingest.NewWebhook(ingest.WebhookOptions{
		Logger: a.logger, Secrets: cfg.TwitchEventSubSecrets, Ingest: a.ingest, Events: a.integrations,
		// Each verified request holds a connection: leave the other half to the engine.
		MaxInFlight: max(2, int(cfg.DBMaxConns)/2),
	})
	go webhook.Run(bgCtx)

	// Public page (M5): handle resolution for /api/public and the streamer's page settings.
	pages := a.pages
	pageStore := publicpage.NewStore(a.pool, newID)
	pageHandler := &publicpage.Handler{Logger: a.logger, Store: pageStore, Resolver: pages}

	// Report form and privacy request intake (m5-design §6.1, §8.1); without a Turnstile
	// secret (prod not configured) both answer 503.
	intake := privacy.NewIntake(privacy.IntakeOptions{
		Pool: a.pool, Logger: a.logger, Turnstile: privacy.NewTurnstile(cfg.TurnstileSecret, "", nil),
	})
	intake.Run(bgCtx)

	adminHandlers, adminAuth := a.buildAdmin(bgCtx, store, keyring, eng, admin.BlockEffects{
		Engine:     eng,
		Listening:  a.integrations,
		PageChange: a.pages.InvalidateStreamer,
		ForgetUser: sessions.ForgetUser,
		CloseUser:  func(userID string) { hub.CloseUser(userID, realtime.CloseUnauthorized, "blocked") },
	})

	router := httpapi.NewRouter(httpapi.Deps{
		Logger: a.logger, Config: cfg, Pool: a.pool, Auth: authHandler, Sessions: sessions,
		WS: hub, Metrics: a.metrics, Draining: a.draining.Load,
		PublicLimiter: publicLimiter, APILimiter: apiLimiter,
		Engine: eng, Saves: saves.NewStore(a.pool, newID), Settings: settingsHandler, Wheel: wheelHandler,
		Integrations: a.integrations.Handler(), Redemptions: a.ingest.Handlers(), TwitchWebhook: webhook,
		RouteLimits: routeLimits, Moderators: modHandler,
		PublicPages: pages, PublicPage: pageHandler, AuctionHidden: pageStore.AuctionHidden,
		Public:     httpapi.NewPublicHistory(&httpapi.PublicResolve{Logger: a.logger, Pages: pages}, &history.PublicQueries{Pool: a.pool}, nil),
		Dashboard:  dashboard.NewHandler(dashboard.Options{Pool: a.pool, Plans: dashboard.PlansFunc(a.dashboardPlan), Logger: a.logger}),
		PublicLive: httpapi.NewPublicLive(a.logger, pages, eng),
		Reports:    intake, Privacy: intake,
		Admin: adminHandlers, AdminAuth: adminAuth,
		AI: &aicheck.Handler{Logger: a.logger, Service: a.ai, CanReview: a.canReviewAI, OnSettings: eng.AIChanged},
	})
	a.servers = append(a.servers, &namedServer{name: "http", srv: newServer(cfg.HTTPAddr, router)})
	if cfg.InternalAddr != "" {
		internal := httpapi.NewInternalRouter(a.logger, cfg.InternalSecret, a.metrics)
		a.servers = append(a.servers, &namedServer{name: "internal", srv: newServer(cfg.InternalAddr, internal)})
	}
	return nil
}

// newModel returns the AI providers; a seam for tests.
var newModel = enrich.FromConfig

// buildAI builds the AI checks. Without a provider they stay off, and so do they until the
// operator's switch is on.
func (a *App) buildAI() {
	m := enrich.NewMetrics()
	model, _ := newModel(a.cfg, m) // nil without a provider
	a.ai = aicheck.New(aicheck.Options{Pool: a.pool, Logger: a.logger, Model: model, Switches: a.features, Plans: a.plans,
		Titles: catalog.NewStore(a.pool), DailyCapMicros: a.cfg.AIDailyCapMicros})
	a.metrics.Registry.MustRegister(m.Collectors()...)
	a.metrics.Registry.MustRegister(a.ai.Collectors()...)
}

// aiSchedules are the sweep and the clean-up of the AI checks. The sweep hands results to the
// engine, which only a process with the api role has.
func (a *App) aiSchedules() []*river.PeriodicJob {
	if !a.cfg.Has(config.RoleAPI) {
		return nil
	}
	return aicheck.PeriodicJobs()
}

// canReviewAI reports whether userID moderates for streamerID with Review AI.
func (a *App) canReviewAI(ctx context.Context, streamerID, userID string) (bool, error) {
	grants, err := a.moderators.Active(ctx, streamerID)
	return grants[userID].Permissions.Has(auction.PermReviewAI), err
}

// adminFeatures is the admin area's Features page.
func (a *App) adminFeatures() admin.FeatureOptions {
	var providers []string
	for _, p := range []string{a.cfg.AIProvider, a.cfg.AIBackupProvider} {
		if p != "" {
			providers = append(providers, p)
		}
	}
	return admin.FeatureOptions{
		Switches: a.features,
		Imports: &catalog.Control{Pool: a.pool, Jobs: a.river,
			HasContact: a.cfg.CatalogContactURL != "", HasSteamKey: a.cfg.SteamAPIKey != ""},
		SpentToday: a.ai.Store().SpentToday, DailyCapMicros: a.cfg.AIDailyCapMicros, Providers: providers,
		Changed: func(string) { a.engine.AIChanged("") },
	}
}

// buildAdmin builds the admin API and its session middleware (m5-design §7.2) when
// ADMIN_BASE_URL is set; otherwise both are nil (the router mounts nothing). The admin login
// uses the same Twitch app with the admin host's redirect URL.
func (a *App) buildAdmin(bgCtx context.Context, store *auth.Store, keyring *crypto.Keyring, live admin.LiveState, effects admin.BlockEffects) (httpapi.AdminHandlers, httpx.Middleware) {
	cfg := a.cfg
	if !cfg.AdminEnabled() {
		return nil, nil
	}
	sessions := auth.NewAdminSessions(store, cfg.SecureCookies(), nil, a.logger)
	var provider auth.IdentityProvider
	if cfg.TwitchClientID != "" && cfg.TwitchClientSecret != "" {
		redirect := cfg.AdminOrigin() + "/admin/api/auth/callback"
		provider = auth.NewOIDCProvider(auth.TwitchConfig(cfg.TwitchIssuer, cfg.TwitchClientID, cfg.TwitchClientSecret, redirect, cfg.TwitchPKCE))
	}
	login := &auth.AdminLogin{Logger: a.logger, Store: store, Sessions: sessions, Provider: provider,
		Keyring: keyring, Secure: cfg.SecureCookies()}
	h := admin.New(admin.Options{Pool: a.pool, Logger: a.logger, Plans: a.plans, Login: login, Sessions: sessions,
		Effects: effects, Jobs: a.river, Live: live, Features: a.adminFeatures()})
	attach := httpx.Middleware(sessions.Attach)
	if cfg.CFAccessEnabled() {
		access := auth.NewAccessVerifier(bgCtx, cfg.CFAccessTeamDomain, cfg.CFAccessAUD, nil, a.logger)
		attach = func(next http.Handler) http.Handler { return access.Middleware(sessions.Attach(next)) }
	}
	return h, attach
}

// dashboardPlan answers whether a streamer's plan includes the dashboard (m5-design §5.4):
// PLAN_DEFAULT and the admin's overrides.
func (a *App) dashboardPlan(ctx context.Context, streamerID string) (bool, error) {
	e, err := a.plans.For(ctx, streamerID)
	return e.Dashboard, err
}

// engineErase tells the auction engine about an erasure (m5-design §8.2). The job is built
// before the engine, so it reads a.engine when it runs; a process without the api role has
// none and notifies the instances that do.
type engineErase struct{ a *App }

func (n engineErase) ParticipantsErased(ctx context.Context, streamerID string, participantIDs []string) {
	if n.a.engine != nil {
		n.a.engine.ParticipantsErased(ctx, streamerID, participantIDs)
		return
	}
	engine.NotifyErased(ctx, n.a.pool, n.a.logger, streamerID, participantIDs)
}

// publishUser sends a user message once the hub exists; before that (and without the api
// role) there is no socket to send it to.
func (a *App) publishUser(userID string, msg realtime.ServerMessage) {
	if h := a.published.Load(); h != nil {
		h.PublishUser(userID, msg)
	}
}

// teamFanOutTimeout bounds the lookup of a streamer's moderators for one message.
const teamFanOutTimeout = 5 * time.Second

// publishTeam sends msg, stamped with streamerID, to the streamer at once and to the
// streamer's active moderators from a goroutine (m4-design §7.3, PD-15): the lookup reads
// the database and the callers (an auction's actor, the settings handler) must not wait for
// it. A failed lookup is logged; the streamer's own message has gone out already.
func (a *App) publishTeam(ctx context.Context, streamerID string, msg realtime.ServerMessage) {
	msg.StreamerID = streamerID
	a.publishUser(streamerID, msg)
	go func() {
		lookupCtx, cancel := context.WithTimeout(ctx, teamFanOutTimeout)
		defer cancel()
		grants, err := a.moderators.Active(lookupCtx, streamerID)
		if err != nil {
			if ctx.Err() == nil { // not shutting down
				a.logger.Warn("realtime: moderators for a team message", "streamer", streamerID, "type", msg.Type, "err", err)
			}
			return
		}
		for userID := range grants {
			if userID != streamerID { // Active names the streamer too
				a.publishUser(userID, msg)
			}
		}
	}()
}

// buildIntegrations builds the Twitch integration and the inbox (m3-design §5, §6). The
// realtime hub they publish to is built later by buildAPI (nil in other roles); publishUser
// reads it atomically.
func (a *App) buildIntegrations(keyring *crypto.Keyring) error {
	cfg := a.cfg
	publish := a.publishUser
	integ, err := integrations.New(integrations.Options{
		Pool: a.pool, Logger: a.logger, Keyring: keyring,
		ClientID: cfg.TwitchClientID, ClientSecret: cfg.TwitchClientSecret,
		Issuer: cfg.TwitchIssuer, APIURL: cfg.TwitchAPIURL, PKCE: cfg.TwitchPKCE,
		PublicBaseURL: cfg.PublicBaseURL.String(), SecureCookies: cfg.SecureCookies(),
		EventSubCallbackURL: cfg.TwitchEventSubCallbackURL, EventSubSecrets: cfg.TwitchEventSubSecrets,
		OnChange: func(streamerID string, version int) {
			publish(streamerID, realtime.ServerMessage{Type: realtime.MsgIntegrations, Version: version})
		},
	})
	if err != nil {
		return err
	}
	metrics := ingest.NewMetrics()
	ing, err := ingest.New(ingest.Options{
		Pool: a.pool, Logger: a.logger, Directory: integ, Twitch: integ.Redemptions(), Metrics: metrics,
		OnRedemptions: func(streamerID string) {
			publish(streamerID, realtime.ServerMessage{Type: realtime.MsgRedemptions})
		},
	})
	if err != nil {
		return err
	}
	integ.SetIngest(ing)
	a.metrics.Registry.MustRegister(metrics.Collectors()...)
	a.metrics.Registry.MustRegister(integ.Collectors()...)
	a.integrations, a.ingest = integ, ing
	return nil
}

// burst is a limiter burst of seconds × rps, rounded up and at least 1.
func burst(rps, seconds float64) int {
	return max(1, int(math.Ceil(rps*seconds)))
}

// newServer applies the server timeouts. The WebSocket handler clears the read/write
// deadlines on upgraded connections (realtime package).
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}
}

// Addr returns the bound address of a listener ("http", "metrics", "internal") once
// Serve has started it.
func (a *App) Addr(name string) string {
	for _, s := range a.servers {
		if s.name == name && s.ln != nil {
			return s.ln.Addr().String()
		}
	}
	return ""
}

// Serve starts listeners and workers, blocks until ctx is done or a listener fails, then
// drains. ready, if given, is called once every listener is bound.
func (a *App) Serve(ctx context.Context, ready ...func()) error {
	errc := make(chan error, len(a.servers)+1)
	for _, s := range a.servers {
		ln, err := net.Listen("tcp", s.srv.Addr)
		if err != nil {
			a.closeServers()
			a.closeAll()
			return fmt.Errorf("listen %s on %s: %w", s.name, s.srv.Addr, err)
		}
		s.ln = ln
	}
	// The worker starts before any request is served: if it fails, the pool closes under
	// nothing that is already running (no actors, no sockets; M1 review L15).
	if a.startWorker != nil {
		if err := a.startWorker(context.WithoutCancel(ctx)); err != nil {
			a.closeServers()
			a.closeAll()
			return fmt.Errorf("start worker: %w", err)
		}
	}
	for _, s := range a.servers {
		a.logger.Info("listening", "server", s.name, "addr", s.ln.Addr().String())
		go func() {
			if err := s.srv.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("%s server: %w", s.name, err)
			}
		}()
	}
	a.logger.Info("started", "roles", a.cfg.Roles, "instance", a.cfg.InstanceID, "version", a.cfg.Version, "env", a.cfg.Env)
	for _, f := range ready {
		f()
	}

	var runErr error
	select {
	case <-ctx.Done():
		a.logger.Info("shutdown signal received")
	case runErr = <-errc:
		a.logger.Error("listener failed; shutting down", "err", runErr)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()
	if err := a.Drain(shutdownCtx); err != nil {
		a.logger.Error("drain incomplete", "err", err)
	}
	return runErr
}

// Drain shuts down in the order of ADR-0010 (m1-design §4.8):
//  1. /readyz reports 503 and the proxy stops sending new requests (wait DRAIN_DELAY);
//  2. auction actors stop activating, finish their batch, snapshot and release leases;
//  3. sockets close with 1012 and a reconnect hint, so reconnecting clients find the lease
//     free on the new colour; 4. ingest listeners hand off (M3);
//  5. workers stop fetching, finish or cancel running jobs; 6. HTTP servers shut down and
//     the pool closes.
func (a *App) Drain(ctx context.Context) error {
	var errs []error
	step := func(name string, f func(context.Context) error) {
		start := time.Now()
		if err := f(ctx); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
		a.logger.Info("drain step done", "step", name, "duration_ms", float64(time.Since(start).Microseconds())/1000)
	}

	a.draining.Store(true)
	step("readiness", func(ctx context.Context) error {
		select {
		case <-time.After(a.cfg.DrainDelay):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if a.engine != nil {
		step("auctions", a.engine.Drain)
	}
	if a.hub != nil {
		step("websockets", a.hub.Drain)
	}
	if a.worker != nil {
		step("workers", func(ctx context.Context) error {
			soft, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if err := a.worker.Stop(soft); err != nil {
				// ctx may have expired in an earlier step: cancelling jobs still gets a short
				// grace of its own, so they stop before the pool closes (M0 M13, M1 review M13).
				grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				return errors.Join(err, a.worker.StopAndCancel(grace))
			}
			return nil
		})
	}
	for _, s := range a.servers {
		if s.ln == nil {
			continue
		}
		step("server "+s.name, func(ctx context.Context) error {
			err := s.srv.Shutdown(ctx) // closes the listener at once, then waits for idle conns
			if err != nil {
				_ = s.srv.Close() // ctx expired: drop the remaining connections before the pool goes
			}
			return err
		})
	}
	a.closeAll()
	return errors.Join(errs...)
}

// closeServers force-closes the servers Serve has started, when startup fails part way.
func (a *App) closeServers() {
	for _, s := range a.servers {
		if s.ln == nil {
			continue
		}
		_ = s.srv.Close()
		_ = s.ln.Close() // in case Serve has not started tracking it yet
	}
}

func (a *App) closeAll() {
	if a.bgCancel != nil {
		a.bgCancel()
	}
	if a.pool != nil {
		a.pool.Close()
	}
}

func loadKeyring(cfg config.Config, logger *slog.Logger) (*crypto.Keyring, error) {
	if cfg.EncryptionKey != "" {
		kr, err := crypto.ParseKeyring(cfg.EncryptionKey)
		if err != nil {
			return nil, fmt.Errorf("ENCRYPTION_KEY: %w", err)
		}
		return kr, nil
	}
	if cfg.IsProd() {
		return nil, errors.New("ENCRYPTION_KEY is required in prod") // also enforced by config
	}
	logger.Warn("ENCRYPTION_KEY not set: using a random development key; sealed values do not survive a restart")
	return crypto.NewEphemeralKeyring(), nil
}
