// Command api is the auc server binary. One binary runs every role (ADR-0001).
//
//	api                          serve the roles in ROLES (default api,worker,ingest)
//	api migrate up|status        apply or list database migrations
//	api admin grant <id|@handle> give a user the admin role (the only way to make an admin)
//	api admin revoke <id|@handle> take the admin role away (ends the user's admin sessions)
//	api privacy replay <path>    replay an external erasure log after a database restore
//	api catalog import [wikidata|steam]
//	                             fill or refresh the title catalogue; both sources by default
//	api catalog starter          add about 1,000 well-known titles, without any request
//	api features [set <name> on|off]
//	                             show or change the operator's switches (ai, aiAutoRefund)
//	api keygen [kid]             print a new ENCRYPTION_KEY entry
//	api version                  print the build version
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	adminapi "auc/backend/internal/admin"
	"auc/backend/internal/app"
	"auc/backend/internal/auth"
	"auc/backend/internal/catalog"
	"auc/backend/internal/config"
	"auc/backend/internal/features"
	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/privacy"
)

// version is set at build time: -ldflags "-X main.version=..." (Dockerfile, Makefile).
var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "version":
		if len(args) > 0 {
			return errors.New("usage: api version")
		}
		fmt.Fprintln(stdout, version)
		return nil
	case "keygen":
		if len(args) > 1 {
			return errors.New("usage: api keygen [kid]")
		}
		kid := "k1"
		if len(args) > 0 {
			kid = args[0]
		}
		spec, err := crypto.GenerateKeySpec(kid)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, spec)
		return nil
	case "serve":
		if len(args) > 0 {
			return errors.New("usage: api [serve] (settings come from the environment)")
		}
	case "migrate":
		if len(args) > 1 || (len(args) == 1 && args[0] != "up" && args[0] != "status") {
			return errors.New("usage: api migrate [up|status]")
		}
	case "admin":
		if len(args) != 2 || (args[0] != "grant" && args[0] != "revoke") {
			return errors.New("usage: api admin grant|revoke <user-id|@handle>")
		}
	case "privacy":
		if len(args) != 2 || args[0] != "replay" || args[1] == "" {
			return errors.New("usage: api privacy replay <erasure-log-path>")
		}
	case "catalog":
		starter := len(args) == 1 && args[0] == "starter"
		if !starter && (len(args) < 1 || len(args) > 2 || args[0] != "import" ||
			(len(args) == 2 && args[1] != catalog.SourceWikidata && args[1] != catalog.SourceSteam)) {
			return errors.New("usage: api catalog import [wikidata|steam] | api catalog starter")
		}
	case "features":
		if len(args) != 0 && (len(args) != 3 || args[0] != "set" || !slices.Contains(features.Names, args[1]) || (args[2] != "on" && args[2] != "off")) {
			return fmt.Errorf("usage: api features [set %s on|off]", strings.Join(features.Names, "|"))
		}
	default:
		// Checked before config.Load, so a typo does not print configuration errors.
		return fmt.Errorf("unknown command %q (want serve, migrate, admin, privacy, catalog, features, keygen, version)", cmd)
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	cfg.Version = version
	// The server logs to stdout for the log collector; CLI commands keep stdout for their
	// output and log to stderr.
	logOut := stdout
	if cmd != "serve" {
		logOut = stderr
	}
	logger := slog.New(httpx.QuietCanceled(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: cfg.LogLevel}))).
		With("instance", cfg.InstanceID)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "migrate":
		return migrate(ctx, cfg, logger, args, stdout)
	case "admin":
		// The audit record is written whatever LOG_LEVEL says (M1 review L6).
		audit := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: slog.LevelInfo})).
			With("instance", cfg.InstanceID)
		return admin(ctx, cfg, audit, args, stdout)
	case "privacy":
		return privacyReplay(ctx, cfg, logger, args[1], stdout)
	case "features":
		return setFeature(ctx, cfg, args, stdout)
	case "catalog":
		if args[0] == "starter" {
			return catalogStarter(ctx, cfg, stdout)
		}
		return catalogImport(ctx, cfg, logger, args[1:], stdout)
	default:
		return app.Run(ctx, cfg, logger)
	}
}

func migrate(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, migrations.PoolOptions("auc/migrate"))
	if err != nil {
		return err
	}
	defer pool.Close()

	if len(args) == 0 || args[0] == "up" {
		return migrations.Up(ctx, pool, logger)
	}
	st, err := migrations.List(ctx, pool, logger)
	if err != nil {
		return err
	}
	for _, s := range st {
		state := "pending"
		if s.Applied {
			state = "applied"
		}
		fmt.Fprintf(stdout, "%05d  %-8s %s\n", s.Version, state, s.Name)
	}
	return nil
}

// admin runs `api admin grant|revoke`; audit is a logger that always writes info records.
// Both also write an admin_audit row (admin_id NULL) in the same transaction as the change.
// setFeature changes an operator's switch where the admin area is not reachable, and prints
// them all. A running server follows within about 30 seconds.
func setFeature(ctx context.Context, cfg config.Config, args []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 1, ApplicationName: "auc/features"})
	if err != nil {
		return err
	}
	defer pool.Close()
	if len(args) > 0 {
		inTx := func(ctx context.Context, fn func(pgx.Tx) error) error { return db.InTx(ctx, pool, fn) }
		if _, err := adminapi.SetSwitch(ctx, inTx, args[1], args[2] == "on", ""); err != nil {
			return err
		}
	}
	list, err := features.NewStore(pool).List(ctx)
	if err != nil {
		return err
	}
	for _, f := range list {
		fmt.Fprintf(stdout, "%s: %s\n", f.Name, map[bool]string{true: "on", false: "off"}[f.On])
	}
	return nil
}

func admin(ctx context.Context, cfg config.Config, audit *slog.Logger, args []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 1, ApplicationName: "auc/admin"})
	if err != nil {
		return err
	}
	defer pool.Close()
	grant := args[0] == "grant"
	id, err := auth.NewStore(pool).SetAdmin(ctx, args[1], grant)
	if err != nil {
		return err
	}
	// Audit trail: the admin role is the most privileged setting in the system.
	if grant {
		audit.InfoContext(ctx, "audit: admin role granted",
			"audit", true, "action", "admin.grant", "actor", "cli", "target", args[1], "user_id", id)
		fmt.Fprintf(stdout, "user %s is now an admin\n", id)
		return nil
	}
	audit.InfoContext(ctx, "audit: admin role revoked",
		"audit", true, "action", "admin.revoke", "actor", "cli", "target", args[1], "user_id", id)
	fmt.Fprintf(stdout, "user %s is no longer an admin\n", id)
	return nil
}

// privacyReplay runs `api privacy replay <path>` (restore runbook, ADR-0013 §5, m5-design §8.2).
func privacyReplay(ctx context.Context, cfg config.Config, logger *slog.Logger, path string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 2, ApplicationName: "auc/privacy-replay"})
	if err != nil {
		return err
	}
	defer pool.Close()
	res, err := privacy.NewEraser(privacy.EraserOptions{Pool: pool, Logger: logger}).ReplayFile(ctx, path)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "replayed erasures: participants=%d renamed=%d messages=%d\n", res.Participants, res.Renamed, res.Messages)
	return nil
}

// catalogImport runs `api catalog import [wikidata|steam]` (m6-design §4). Without a source it
// reads Wikidata, then Steam when a key is set. It can be stopped and run again: it continues.
func catalogStarter(ctx context.Context, cfg config.Config, stdout io.Writer) error {
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 2, ApplicationName: "auc/catalog-starter"})
	if err != nil {
		return err
	}
	defer pool.Close()
	n, err := catalog.NewStore(pool).AddStarter(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%d titles added\n", n)
	return nil
}

func catalogImport(ctx context.Context, cfg config.Config, logger *slog.Logger, sources []string, stdout io.Writer) error {
	if len(sources) == 0 {
		sources = []string{catalog.SourceWikidata}
		if cfg.SteamAPIKey != "" {
			sources = append(sources, catalog.SourceSteam)
		}
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 2, ApplicationName: "auc/catalog-import"})
	if err != nil {
		return err
	}
	defer pool.Close()
	im := catalog.NewImporter(catalog.ImporterOptions{Pool: pool, Logger: logger,
		ContactURL: cfg.CatalogContactURL, SteamKey: cfg.SteamAPIKey})
	for _, source := range sources {
		run := im.Wikidata
		if source == catalog.SourceSteam {
			run = im.Steam
		}
		n, err := run(ctx)
		if err != nil {
			return fmt.Errorf("%w (%d titles stored; run the command again to continue)", err, n)
		}
		fmt.Fprintf(stdout, "%s: %d titles stored\n", source, n)
	}
	return nil
}
