// Command pos runs the point-of-sale server: one binary, one SQLite file, no
// external services.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/channyeintun/pos/internal/config"
	"github.com/channyeintun/pos/internal/database"
	"github.com/channyeintun/pos/internal/render"
	"github.com/channyeintun/pos/internal/server"
	"github.com/channyeintun/pos/internal/store"
	"github.com/channyeintun/pos/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "pos:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load()

	level := slog.LevelInfo
	if cfg.Dev {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if dir := filepath.Dir(cfg.DatabasePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create data directory: %w", err)
		}
	}

	db, err := database.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()

	st := store.New(db)

	// A brand new database gets an owner account and, unless told otherwise,
	// a starter catalogue so the register works out of the box.
	created, err := st.EnsureAdmin(ctx, adminUsername(), adminPassword(), adminPIN())
	if err != nil {
		return fmt.Errorf("create first admin: %w", err)
	}
	if created {
		log.Info("created the first admin account",
			"username", adminUsername(), "password", adminPassword(), "pin", adminPIN())
		if os.Getenv("POS_SKIP_SEED") == "" {
			admin, err := st.User(ctx, 1)
			if err != nil {
				return err
			}
			if err := st.SeedDemo(ctx, admin.ID, os.Getenv("POS_SEED_HISTORY") != "0"); err != nil &&
				!errors.Is(err, store.ErrConflict) {
				return fmt.Errorf("seed starter data: %w", err)
			}
			log.Info("loaded the starter catalogue")
		}
	}

	// Trading that predates the ledger gets replayed into it once, so the books
	// agree with the history the shop already has.
	if needs, err := st.LedgerNeedsBackfill(ctx); err != nil {
		return err
	} else if needs {
		n, err := st.BackfillLedger(ctx, 1)
		if err != nil {
			return fmt.Errorf("backfill the ledger: %w", err)
		}
		log.Info("posted existing trading to the ledger", "entries", n)
	}

	assets, err := web.Assets(cfg.Dev)
	if err != nil {
		return err
	}
	templates, err := web.Templates(cfg.Dev)
	if err != nil {
		return err
	}
	renderer, err := render.New(templates, cfg.Dev)
	if err != nil {
		return fmt.Errorf("compile templates: %w", err)
	}

	srv := server.New(cfg, st, renderer, assets, log)
	return srv.Start(ctx)
}

// The first-run credentials can be overridden before the database is created.
func adminUsername() string { return envOr("POS_ADMIN_USER", "owner") }
func adminPassword() string { return envOr("POS_ADMIN_PASSWORD", "changeme") }
func adminPIN() string      { return envOr("POS_ADMIN_PIN", "1234") }

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
