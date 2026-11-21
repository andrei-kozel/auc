// Command api is the auc server binary. One binary runs every role (ADR-0001).
//
//	api                          serve the roles in ROLES (default api,worker,ingest)
//	api migrate up|status        apply or list database migrations
//	api admin grant <id|@handle> give a user the admin role (the only way to make an admin)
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
	"syscall"
	"time"

	"auc/backend/internal/app"
	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db"
)

// version is set at build time: -ldflags "-X main.version=..." (Dockerfile, Makefile).
var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, version)
		return nil
	case "keygen":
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
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	cfg.Version = version
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})).
		With("instance", cfg.InstanceID)

	switch cmd {
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return app.Run(ctx, cfg, logger)
	case "migrate":
		return migrate(cfg, logger, args, stdout)
	case "admin":
		return admin(cfg, args, stdout)
	}
	return fmt.Errorf("unknown command %q (want serve, migrate, admin, keygen, version)", cmd)
}

func migrate(cfg config.Config, logger *slog.Logger, args []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 2, ApplicationName: "auc/migrate", StatementTimeout: 5 * time.Minute})
	if err != nil {
		return err
	}
	defer pool.Close()

	sub := "up"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "up":
		return migrations.Up(ctx, pool, logger)
	case "status":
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
	return fmt.Errorf("unknown migrate command %q (want up or status)", sub)
}

func admin(cfg config.Config, args []string, stdout io.Writer) error {
	if len(args) != 2 || args[0] != "grant" {
		return errors.New("usage: api admin grant <user-id|@handle>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL, db.Options{MaxConns: 1, ApplicationName: "auc/admin"})
	if err != nil {
		return err
	}
	defer pool.Close()
	id, err := auth.NewStore(pool).GrantAdmin(ctx, args[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "user %s is now an admin\n", id)
	return nil
}
