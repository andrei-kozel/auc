// Package app wires the subsystems of one process together, starts the ones its ROLES
// select (ADR-0001) and shuts them down in the order of ADR-0010.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/jobs"
	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/realtime"
	"auc/backend/internal/saves"
	"auc/backend/internal/settings"
)

// App is one running process.
type App struct {
	cfg      config.Config
	logger   *slog.Logger
	pool     *pgxpool.Pool
	metrics  *obs.Metrics
	draining atomic.Bool

	hub      *realtime.Hub
	engine   *engine.Engine
	worker   *river.Client[pgx.Tx]
	servers  []*namedServer
	bgCancel context.CancelFunc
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
		if err := migrations.Up(ctx, pool, logger); err != nil {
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

	if cfg.Has(config.RoleAPI) {
		if err := a.buildAPI(bgCtx, authStore, keyring); err != nil {
			a.closeAll()
			return nil, err
		}
	}
	if cfg.Has(config.RoleWorker) {
		w, err := jobs.NewWorkerClient(jobs.Deps{Pool: pool, Logger: logger, AuthStore: authStore})
		if err != nil {
			a.closeAll()
			return nil, err
		}
		a.worker = w
	}
	if cfg.Has(config.RoleIngest) {
		// Integration listeners (Twitch EventSub first) arrive with M3 (ADR-0007).
		logger.Info("ingest role enabled; no integration sources yet")
	}
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", a.metrics.Handler())
		a.servers = append(a.servers, &namedServer{name: "metrics", srv: newServer(cfg.MetricsAddr, mux)})
	}
	return a, nil
}

func (a *App) buildAPI(bgCtx context.Context, store *auth.Store, keyring *crypto.Keyring) error {
	cfg := a.cfg
	sessions := auth.NewSessions(store, auth.SessionOptions{Secure: cfg.SecureCookies()})

	var provider auth.IdentityProvider
	if cfg.TwitchClientID != "" && cfg.TwitchClientSecret != "" {
		redirect := cfg.PublicBaseURL.String() + "/api/v1/auth/" + auth.ProviderTwitch + "/callback"
		provider = auth.NewOIDCProvider(auth.TwitchConfig(cfg.TwitchIssuer, cfg.TwitchClientID, cfg.TwitchClientSecret, redirect, cfg.TwitchPKCE))
	} else {
		a.logger.Warn("TWITCH_CLIENT_ID/TWITCH_CLIENT_SECRET not set: login is unavailable")
	}

	newID := func() string { return uuid.Must(uuid.NewV7()).String() }
	eng := engine.New(a.pool, a.logger, a.metrics, engine.Options{
		InstanceID:      cfg.InstanceID,
		Entitlements:    auction.Entitlements{MaxBids: cfg.MaxBidsPerAuction, MaxLots: cfg.MaxLotsPerAuction},
		CheckInvariants: !cfg.IsProd(),
		NewID:           newID,
	})
	eng.Start(bgCtx)
	a.engine = eng

	hub := realtime.NewHub(a.logger,
		func(r *http.Request) (realtime.Principal, error) {
			u, err := sessions.Lookup(r)
			return realtime.Principal{UserID: u.ID}, err
		},
		eng, // the engine serves subscriptions (m1-design §6.2)
		realtime.Options{
			OriginPatterns: originHosts(cfg.AllowedOrigins),
			MaxConns:       cfg.WSMaxConns,
			MaxPerIP:       cfg.WSMaxPerIP,
			OnConnChange:   a.metrics.WSConnChange,
		})
	a.hub = hub

	authHandler := &auth.Handler{
		Logger: a.logger, Store: store, Sessions: sessions, Provider: provider,
		Keyring: keyring, Secure: cfg.SecureCookies(),
		OnLogout: func(userID string) { hub.CloseUser(userID, realtime.CloseUnauthorized, "logged out") },
	}

	publicLimiter := httpx.NewIPLimiter(cfg.RatePublicPerIP, int(cfg.RatePublicPerIP*3))
	apiLimiter := httpx.NewIPLimiter(cfg.RateAPIPerIP, int(cfg.RateAPIPerIP*2))
	go publicLimiter.Run(bgCtx)
	go apiLimiter.Run(bgCtx)

	settingsHandler := &settings.Handler{
		Logger: a.logger, Store: settings.NewStore(a.pool),
		OnChange: func(userID string, s dto.Settings) {
			eng.SettingsChanged(userID, settings.TimerRules(s))
			hub.PublishUser(userID, realtime.ServerMessage{Type: realtime.MsgSettings, Version: s.Version})
		},
	}

	router := httpapi.NewRouter(httpapi.Deps{
		Logger: a.logger, Config: cfg, Pool: a.pool, Auth: authHandler, Sessions: sessions,
		WS: hub, Metrics: a.metrics, Draining: a.draining.Load,
		PublicLimiter: publicLimiter, APILimiter: apiLimiter,
		Engine: eng, Saves: saves.NewStore(a.pool, newID), Settings: settingsHandler,
	})
	a.servers = append(a.servers, &namedServer{name: "http", srv: newServer(cfg.HTTPAddr, router)})
	if cfg.InternalAddr != "" {
		a.servers = append(a.servers, &namedServer{name: "internal", srv: newServer(cfg.InternalAddr, httpapi.NewInternalRouter(a.logger, cfg.InternalSecret))})
	}
	return nil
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
			a.closeAll()
			return fmt.Errorf("listen %s on %s: %w", s.name, s.srv.Addr, err)
		}
		s.ln = ln
		a.logger.Info("listening", "server", s.name, "addr", ln.Addr().String())
		go func() {
			if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("%s server: %w", s.name, err)
			}
		}()
	}
	if a.worker != nil {
		if err := a.worker.Start(context.WithoutCancel(ctx)); err != nil {
			a.closeAll()
			return fmt.Errorf("start worker: %w", err)
		}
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
				return a.worker.StopAndCancel(ctx)
			}
			return nil
		})
	}
	for _, s := range a.servers {
		if s.ln == nil {
			continue
		}
		step("server "+s.name, s.srv.Shutdown)
	}
	a.closeAll()
	return errors.Join(errs...)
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

// originHosts turns allowed origins into host patterns for the WebSocket origin check.
func originHosts(origins []string) []string {
	var out []string
	for _, o := range origins {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			out = append(out, u.Host)
		}
	}
	return out
}
