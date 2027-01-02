// Command ztax-console serves the web pages staff use to manage a cell's
// tenants: list, create, suspend, reactivate and close.
//
// It is a separate deployable from ztax-core so that the tenant API keeps
// having no route, and no role, that reaches across tenants (ADR-0009 §2.6).
// Staff accounts are made with `ztax-admin staff add`.
//
// It runs in development only. Privileged workforce access needs MFA
// (ZTAX-SEC-REQ-0015), and in production time-bounded elevation (-0017); a
// username and password is neither. Taking it further means putting the
// organisation's own sign-in in front of it, and removing the check below is
// the last step of that, not the first.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/config"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/secrets"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/telemetry"
	"github.com/zoikogroup/zoikotax/backend/internal/transport/console"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "ztax-console: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Environment != "development" {
		return fmt.Errorf("refused in environment %q: staff sign-in here has no MFA (ZTAX-SEC-REQ-0015); use ztax-admin", cfg.Environment)
	}
	log := slog.New(telemetry.NewRedactingHandler(slog.NewJSONHandler(os.Stdout, nil))).
		With("service.name", "ztax-console", "ztax.cell", cfg.Cell, "ztax.region", cfg.Region)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	dsn, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.DatabaseURLRef)
	if err != nil {
		return err
	}
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := postgres.Open(startCtx, postgres.DefaultConfig(dsn))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pool.Ping(startCtx); err != nil {
		return fmt.Errorf("database unreachable at startup: %w", err)
	}

	store, clk, ids := postgres.NewStore(pool), clock.System{}, idgen.V7{}
	tenants := app.NewAdminService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store, clk, ids, cfg.Region).
		InCell(cfg.Cell).WithLegalEntities(store.LegalEntities())
	staff := app.NewStaffService(store.Staff(), store, clk, ids)
	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      console.New(tenants, staff, clk, log, cfg.Region, cfg.Cell, cfg.SecureCookies).Handler(),
		ReadTimeout:  cfg.HTTPReadTimeout,
		WriteTimeout: cfg.HTTPWriteTimeout,
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Info("tenant console listening", "addr", cfg.HTTPAddr)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stopCtx, cancelStop := context.WithTimeout(context.Background(), cfg.HTTPShutdownTimeout)
	defer cancelStop()
	if err := srv.Shutdown(stopCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
