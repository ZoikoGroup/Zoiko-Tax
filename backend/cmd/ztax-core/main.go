// Command ztax-core is the regional execution cell's fiscal core.
//
// One binary per cell holds determination, jurisdiction, classification,
// obligations, the fiscal subledger, the integration surface and the idempotency
// service as compile-time-separated modules — see ADR-0009 for why the commit
// path is one database transaction and therefore one process.
//
// This file is the only place that knows about every layer at once. ADR-0007
// §2.5 keeps the layers apart by import lint; wiring them together is a
// composition act and it belongs in main, where it is readable top to bottom.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"

	adaptercontent "github.com/zoikogroup/zoikotax/backend/internal/adapter/content"
	adapterevidence "github.com/zoikogroup/zoikotax/backend/internal/adapter/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/mailer"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/officialsite"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/testsite"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/legal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/market"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rule"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/config"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/kms"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/secretbox"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/secrets"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/telemetry"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
	ztaxhttp "github.com/zoikogroup/zoikotax/backend/internal/transport/http"
)

func main() {
	if err := run(); err != nil {
		// Configuration failures happen before the logger exists, so this is the
		// one place a bare stderr write is correct.
		fmt.Fprintf(os.Stderr, "ztax-core: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := newLogger(cfg)
	// The single startup record of what this process is actually running with.
	// ADR-0017 §2.9.
	log.Info("starting ztax-core", cfg.LogAttrs()...)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The credential is resolved from its reference once, here, and held in
	// memory. It is never logged and never placed back in the environment
	// (ADR-0017 §2.4).
	dsn, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.DatabaseURLRef)
	if err != nil {
		return err
	}

	startCtx, cancelStart := context.WithTimeout(ctx, 30*time.Second)
	defer cancelStart()

	pool, err := postgres.Open(startCtx, postgres.DefaultConfig(dsn))
	if err != nil {
		return err
	}
	defer pool.Close()

	// Ping at startup rather than discovering the database on the first
	// request. A cell that cannot reach its store should fail its readiness
	// probe immediately, not serve one 503 per caller until somebody notices.
	if err := pool.Ping(startCtx); err != nil {
		return fmt.Errorf("database unreachable at startup: %w", err)
	}

	store := postgres.NewStore(pool)
	clk := clock.System{}
	ids := idgen.V7{}

	auth := app.NewAuthService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store, clk, ids)
	admin := app.NewAdminService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store, clk, ids, cfg.Region).InCell(cfg.Cell).
		WithLegalEntities(store.LegalEntities())

	if err := bootstrap(startCtx, cfg, admin, log); err != nil {
		return err
	}

	// Content is activated before the listener opens. ADR-0005 §2.6 makes bundle
	// load warm, verified and atomic, and doing it here means the first request
	// to reach this cell finds either a verified bundle or none — never a bundle
	// mid-verification.
	content := &rule.Holder{}
	if err := activateContent(startCtx, cfg, content, log, clk); err != nil {
		return err
	}

	tracing, err := setupTracing(startCtx, cfg, content, log)
	if err != nil {
		return err
	}
	defer func() {
		// Flush what the batcher holds, bounded: a collector that has gone
		// away must not hold the process open past its shutdown budget.
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tracing.Shutdown(flushCtx); err != nil {
			log.Warn("trace flush failed", "error", err.Error())
		}
	}()

	router := ztaxhttp.NewRouter(auth, admin, store.Users(), readiness{store: store}, log, ids)
	router.Tracer = tracing.Provider
	router.Content = content
	if router.Determination, err = wireDetermination(cfg, store, content, clk, ids, log); err != nil {
		return err
	}
	if router.Webhooks, err = wireWebhooks(cfg, store, clk, ids, log); err != nil {
		return err
	}
	if router.Credentials, router.Contact, err = wireMail(cfg, store, clk, ids, log); err != nil {
		return err
	}
	if router.Seals, err = wireSeals(cfg, store, clk, ids, log); err != nil {
		return err
	}
	if router.Determination != nil {
		// Refunds read what commits posted, so they are served wherever the
		// determination surface is.
		router.Refunds = app.NewRefundService(store.Decisions(), store.Journals(), store.Refunds(), store.Outbox(),
			store, clk, ids, app.NewIdempotency(store.Idempotency(), store, clk)).WithPeriods(store.Periods())
		router.Periods = app.NewPeriodService(store.Periods(), store.LegalEntities(), store, clk, ids)
		router.Batches = app.NewBatchService(store.Batches(), router.Determination,
			app.NewIdempotency(store.Idempotency(), store, clk), clk, ids)
		go runBatchWorker(ctx, router.Batches, log)
		router.Documents = app.NewDocumentService(router.Determination, store.Documents(),
			app.NewIdempotency(store.Idempotency(), store, clk))
		router.Reconciliations = app.NewReconciliationService(router.Documents, store.Refunds(), store.Reconciliations())
	}
	// Retention reads decisions as recorded; it needs no content, so it is
	// served wherever the cell's store is.
	router.Retention = app.NewRetentionService(store.Retention(), store.Decisions(), store.LegalEntities(), store.Audit(), store, clk, ids)
	matrix, err := loadLegalMatrix(cfg, log)
	if err != nil {
		return err
	}
	router.Legal = app.NewLegalService(matrix, store.Authorizations(), store.LegalEntities(), store.Audit(), store, clk, ids)
	// Migration converts history into its own tables; it needs no content,
	// so it is served wherever the cell's store is.
	router.Migration = app.NewMigrationService(store.Migrations(), store.LegalEntities(), store, clk, ids)
	// Support cases touch nothing fiscal; like migration they are served
	// wherever the cell's store is.
	router.Support = app.NewSupportService(store.Support(), store.Audit(), store, clk, ids)
	// Provider contributions are recorded from the provider's own source
	// events and read no decision, so they need no content either.
	router.Contributions = app.NewProviderContributionService(store.ProviderContributions(), store.LegalEntities(), store, clk, ids)
	// The ERP journal bridge reads posted journals and writes its own records
	// and outbox events; like contributions it needs only the store.
	router.ERP = app.NewERPService(store.ERP(), store.LegalEntities(), store.Outbox(), store, clk, ids)
	// Regulatory notices reference fiscal records and change none; like
	// migration they need only the store.
	router.Notices = app.NewNoticeService(store.Notices(), store.LegalEntities(), store, clk, ids)
	// Regulatory workpapers are built from the contribution ledger and the
	// subledger and read no decision, so they need only the store too.
	router.Workpapers = app.NewWorkpaperService(store.Workpapers(), store.ProviderContributions(), store.Periods(),
		store.LegalEntities(), store, clk, ids)
	// Registrations and exemption evidence read and write their own records
	// and no decision; like notices they need only the store.
	router.Registrations = app.NewRegistrationService(store.Registrations(), store.LegalEntities(), store, clk, ids)
	// The content workbench reads and writes its own records only: vendor
	// crosswalks and the rule approval queue.
	router.Crosswalks = app.NewCrosswalkService(store.Crosswalks(), store, clk, ids)
	router.RuleChanges = app.NewRuleChangeService(store.RuleChanges(), store, clk, ids)
	// E-invoicing / CTC reads committed fiscal documents and writes only its
	// own records; it recomputes no tax, so it needs only the store.
	router.CTC = app.NewCTCService(store.CTC(), store.Documents(), store.LegalEntities(), store, clk, ids)
	// Regulatory change intelligence reads the active content's coverage,
	// registrations, obligations and the rule approval queue, and writes only its
	// own ledgers.
	router.RegulatoryChanges = app.NewRegulatoryChangeService(store.RegulatoryChanges(), app.BundleCoverage{Holder: content},
		store.Registrations(), store.Obligations(), store, clk, ids).WithRuleChanges(store.RuleChanges())
	watchList, err := loadWatchList(cfg, log)
	if err != nil {
		return err
	}
	router.SourceWatch = app.NewSourceWatchService(watchList, store.SourceWatch(), router.RegulatoryChanges, store, clk, ids)
	if err := startSourceWatcher(ctx, cfg, watchList, router.SourceWatch, store, clk, log); err != nil {
		return err
	}
	if router.Determination != nil {
		// Compliance packages execute the obligations commits assess, and
		// move them only on filing evidence, so they are served wherever the
		// determination surface is.
		router.Compliance = app.NewComplianceService(store.Compliance(), store.Obligations(), router.Determination,
			router.Legal, store, clk, ids)
		// Remittance reads the customer's payment mandates from the same
		// customer authorizations the legal service records, and blocks a
		// submission without one (ZTAX-EXC-2026-0018).
		router.Remittance = app.NewRemittanceService(store.Remittances(), store.Obligations(), router.Determination,
			store.Authorizations(), store, clk, ids)
		// Shadow reads committed decisions' sealed results and writes only
		// its own runs.
		objects, err := adapterevidence.NewFileStore(cfg.EvidenceDir)
		if err != nil {
			return err
		}
		router.Shadow = app.NewShadowService(store.Shadow(), store.Decisions(), objects, store, clk, ids)
	}
	// The dashboard reads what was recorded; like retention it needs no
	// content, so a cell without a bundle reports zeros rather than 503.
	router.Dashboard = app.NewDashboardService(store.Dashboard(), store.LegalEntities(), store.Obligations(),
		store.Authorizations(), matrix, clk)
	catalogue, err := loadMarketCatalogue(cfg, log)
	if err != nil {
		return err
	}
	router.Dashboard.WithMarkets(catalogue, contentInForce(content), cfg.Authoritative)
	// Entitlements are read against the same verified coverage the dashboard
	// reports, and change none of it; usage is counted from the store.
	router.Entitlements = app.NewEntitlementService(store.Entitlements(), store.Usage(), store.LegalEntities(), store, clk, ids).
		WithCoverage(catalogue, contentInForce(content), cfg.Authoritative, matrix, store.Authorizations())
	models, closeModels, err := wireModelGateway(cfg, store.AITransfers(), clk, ids, log)
	if err != nil {
		return err
	}
	defer closeModels()
	router.Models = models
	router.Classification = app.NewClassificationService(models)
	// Explaining an obligation reads it through the determination surface, so a
	// cell without one leaves the service unwired and the route answers 503.
	if router.Determination != nil {
		router.ObligationExplanation = app.NewObligationExplanationService(models, router.Determination)
		// Likewise a committed decision: a service of its own that reads it
		// through the determination surface. The determination service itself
		// holds no gateway.
		// Every outcome is recorded, apart from the decision, and a checked
		// answer is held as a template for its rule shape: the next decision
		// of that shape is explained with no model call.
		promptKey, err := app.ExplanationPromptKey(cfg.TrainAI, cfg.AIPolicyFile, cfg.AIPromptProfiles, app.ExplainDecisionUseCase)
		if err != nil {
			return err
		}
		router.DecisionExplanation = app.NewDecisionExplanationService(models, router.Determination).
			WithStore(store.Explanations(), clk).
			WithPromptKey(promptKey)
		log.Info("decision explanation templates keyed on the prompt in force", "prompt_key", promptKey)
		if cfg.ExplainAuto {
			worker := app.NewExplanationWorker(router.DecisionExplanation, store.Explanations(), clk, app.ExplanationWorkerConfig{
				Lookback: cfg.ExplainAutoLookback, MaxModelCalls: cfg.ExplainAutoMaxModelCalls,
			})
			go runExplanationWorker(ctx, worker, cfg.ExplainAutoInterval, log)
			log.Info("background decision explanation enabled",
				"interval", cfg.ExplainAutoInterval.String(), "lookback", cfg.ExplainAutoLookback.String(),
				"max_model_calls_per_pass", cfg.ExplainAutoMaxModelCalls)
		}
	}
	// Reviewers' decisions on those proposals are stored wherever the store is.
	router.ClassificationDecisions = app.NewClassificationDecisionService(store.ClassificationDecisions(), store.Audit(), store, clk, ids)
	if cfg.OntologyApprovedList != "" {
		// A bad or unreadable list stops the cell with a fixed message; the
		// check is never silently turned off.
		list, err := app.LoadApprovedList(cfg.OntologyApprovedList)
		if err != nil {
			return err
		}
		router.Classification.WithApprovedCodes(list, clk)
		router.ClassificationDecisions.WithApprovedCodes(list)
		log.Info("approved ontology list loaded for the classification check")
	}
	router.SecureCookies = cfg.SecureCookies
	router.TrustProxy = cfg.TrustProxy
	router.Cell, router.Region, router.Environment = cfg.Cell, cfg.Region, cfg.Environment
	router.Authoritative = cfg.Authoritative
	router.Trains = ztaxhttp.Trains{
		App: cfg.TrainApp, Content: cfg.TrainContent, Ai: cfg.TrainAI,
		Adapter: cfg.TrainAdapter, Infra: cfg.TrainInfra,
		Schema: cfg.TrainSchema, Migration: cfg.TrainMigration,
	}

	srv := &nethttp.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      router.Handler(),
		ReadTimeout:  cfg.HTTPReadTimeout,
		WriteTimeout: cfg.HTTPWriteTimeout,
	}

	// Expired sessions are swept in-process rather than by a separate
	// deployable: it is one DELETE on an indexed column, with none of the
	// lifecycle or failure-mode differences that ADR-0009 §2.7 makes the test
	// for extracting something.
	sweepDone := startSessionSweep(ctx, auth, log)

	errc := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			errc <- fmt.Errorf("http server: %w", err)
			return
		}
		errc <- nil
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received", "timeout", cfg.HTTPShutdownTimeout.String())
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTPShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	<-sweepDone
	log.Info("stopped")
	return nil
}

// readiness answers /readyz by checking the one dependency a replica cannot
// serve without. Liveness deliberately does not (see Router.handleHealthz).
type readiness struct{ store *postgres.Store }

// Ready reports whether this replica can take traffic.
func (r readiness) Ready(ctx context.Context) error {
	// A short deadline of its own: a readiness probe that blocks until the
	// caller's timeout tells the orchestrator nothing in time to be useful.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return r.store.Pool().Ping(ctx)
}

// newLogger builds the process logger.
//
// JSON to stdout, structured only (ADR-0015 §2.7). The cell, region and
// environment are bound once as resource attributes so that every line carries
// them and no call site has to remember. Every record passes through the
// redaction backstop (ADR-0015 §2.2) before it is written.
func newLogger(cfg config.Config) *slog.Logger {
	var level slog.Level
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	return slog.New(telemetry.NewLogHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))).With(
		"service.name", "ztax-core",
		"ztax.cell", cfg.Cell,
		"ztax.region", cfg.Region,
		"deployment.environment", cfg.Environment,
	)
}

// bootstrap provisions the first tenant and administrator.
//
// A cell with no tenants cannot be administered, because every administrative
// endpoint requires an administrator — so the first one cannot be created
// through the API without an unauthenticated endpoint that creates tenants,
// which is an unauthenticated endpoint that creates residency obligations.
// Doing it at startup from configuration keeps that endpoint from existing.
//
// It is a no-op once the tenant exists, so restarting is safe and the
// configuration can be left in place.
func bootstrap(ctx context.Context, cfg config.Config, admin *app.AdminService, log *slog.Logger) error {
	if cfg.BootstrapTenant == "" {
		return nil
	}
	if cfg.BootstrapAdminPasswordRef == "" {
		return fmt.Errorf("ZTAX_BOOTSTRAP_TENANT is set but ZTAX_BOOTSTRAP_ADMIN_PASSWORD_REF is not")
	}
	password, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.BootstrapAdminPasswordRef)
	if err != nil {
		return err
	}

	tenant, user, err := admin.ProvisionTenant(ctx, app.ProvisionTenantInput{
		Slug:                  cfg.BootstrapTenant,
		DisplayName:           orElse(cfg.BootstrapTenantName, cfg.BootstrapTenant),
		AdminEmail:            cfg.BootstrapAdminEmail,
		AdminName:             orElse(cfg.BootstrapAdminName, cfg.BootstrapAdminEmail),
		AdminPasswordProvider: app.StaticPassword(password),
	})
	if err != nil {
		// Already provisioned is the steady state after the first start, not a
		// failure. Anything else is.
		if !errs.IsCategory(err, errs.CategoryConflict) {
			return fmt.Errorf("bootstrap tenant %q: %w", cfg.BootstrapTenant, err)
		}
		log.Info("bootstrap tenant already present", "tenant", cfg.BootstrapTenant)
		return bootstrapRoles(ctx, cfg, admin, log)
	}
	// The password is not logged. The identifiers are, so an operator can find
	// what was created.
	log.Info("bootstrap tenant provisioned",
		"tenant", tenant.Slug,
		"tenant_id", tenant.ID.String(),
		"admin_user_id", user.ID.String(),
		// Classified, so the log carries its redacted form: a bootstrap line is
		// retained as operational telemetry, not under the user record's own
		// retention (ADR-0015 §2.2).
		"admin_email", privacy.Email(user.Email),
	)
	return bootstrapRoles(ctx, cfg, admin, log)
}

// bootstrapRoles grants ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES, which config.Load
// admits in development only. It runs whether or not the tenant was just
// provisioned, so a role added to an existing local stack still arrives.
func bootstrapRoles(ctx context.Context, cfg config.Config, admin *app.AdminService, log *slog.Logger) error {
	if len(cfg.BootstrapAdminExtraRoles) == 0 {
		return nil
	}
	roles := make([]security.Role, len(cfg.BootstrapAdminExtraRoles))
	for i, r := range cfg.BootstrapAdminExtraRoles {
		roles[i] = security.Role(r)
	}
	granted, err := admin.GrantBootstrapRoles(ctx, cfg.BootstrapTenant, cfg.BootstrapAdminEmail, roles)
	if err != nil {
		return fmt.Errorf("bootstrap roles: %w", err)
	}
	if len(granted) > 0 {
		log.Warn("bootstrap administrator granted fiscal roles; development only", "tenant", cfg.BootstrapTenant, "roles", granted)
	}
	return nil
}

// startSessionSweep removes sessions past their absolute limit, on a timer.
func startSessionSweep(ctx context.Context, auth *app.AuthService, log *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Derived from ctx, not Background: a shutdown cancels an
				// in-flight sweep rather than leaving it running against a pool
				// that is about to close.
				sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				n, err := auth.SweepExpiredSessions(sweepCtx)
				cancel()
				if err != nil {
					// A failed sweep is not worth stopping the process for:
					// expired sessions are already refused at authentication,
					// so this is housekeeping rather than a control.
					log.Warn("session sweep failed", "error", err.Error())
					continue
				}
				if n > 0 {
					log.Info("swept expired sessions", "count", n)
				}
			}
		}
	}()
	return done
}

func orElse(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// activateContent loads and publishes this cell's rule bundle.
//
// A cell with no content configured starts anyway. That is not leniency: before
// A4 no authoritative fiscal output is permitted at all, and a cell serving the
// administrative surface with no pack loaded is a legitimate deployment. What it
// must never do is serve determination as though it had content, and it does not
// — rule.Evaluate refuses a nil bundle with NO_CONTENT_BUNDLE, which is
// CategoryUnavailable and therefore safely retryable once content arrives.
//
// Everything else is fatal. A configured content directory that cannot be read,
// a keyring that does not parse, a seal that does not verify: each of those is a
// cell that would run without the content it was deployed to run, and starting
// is worse than not starting.
func activateContent(ctx context.Context, cfg config.Config, holder *rule.Holder, log *slog.Logger, clk clock.Clock) error {
	if cfg.ContentDir == "" {
		log.Warn("no content bundle configured; determination will refuse with " + string(errs.ReasonNoContentBundle))
		return nil
	}

	// #nosec G304 -- a path from this process's own configuration.
	keyringBytes, err := os.ReadFile(cfg.ContentKeyring)
	if err != nil {
		return fmt.Errorf("content keyring: %w", err)
	}
	keyring, err := kms.ParseKeyring(keyringBytes)
	if err != nil {
		return err
	}

	loader := &adaptercontent.Loader{
		Dir:      cfg.ContentDir,
		Verifier: keyring,
		Clock:    clk,
		Cell:     cfg.Cell,
		// Anything but exactly "development" is strict: a bundle without
		// four-eyes approvals is refused (CONT-001 four-eyes governance).
		Environment: cfg.Environment,
	}
	loaded, err := loader.Activate(ctx, holder)
	if err != nil {
		return fmt.Errorf("content activation: %w", err)
	}

	// These seven values are what a decision names when it says which
	// combination produced it, so they are logged once at startup in the same
	// shape the evidence manifest records them (ADR-0011 §2.8).
	log.Info("content activated",
		"bundle.id", loaded.Seal.BundleID,
		"bundle.digest", loaded.Digest,
		"ir.version", loaded.Seal.IRVersion,
		"canon.profile", loaded.Seal.CanonProfile,
		"content.version", loaded.Seal.ContentVersion,
		"key.id", loaded.KeyID,
		"nodes", loaded.Bundle.NodeCount(),
		"keyring.keys", keyring.KeyIDs())
	return nil
}

// setupTracing builds the tracer provider (ADR-0015 §2.1). It runs after
// content activation so the resource can name the bundle this process started
// with; a later activation is visible in /v1/capabilities, and a restart
// refreshes the resource.
func setupTracing(ctx context.Context, cfg config.Config, content *rule.Holder, log *slog.Logger) (telemetry.Tracing, error) {
	res := telemetry.Resource{
		ServiceName: "ztax-core", Environment: cfg.Environment, Cell: cfg.Cell, Region: cfg.Region,
		TrainApp: cfg.TrainApp, TrainContent: cfg.TrainContent, TrainAI: cfg.TrainAI,
		TrainAdapter: cfg.TrainAdapter, TrainInfra: cfg.TrainInfra, TrainSchema: cfg.TrainSchema,
		TrainMigration: cfg.TrainMigration, CanonProfile: canonical.ProfileVersion,
	}
	if b := content.Current(); b != nil {
		res.BundleDigest, res.IRVersion = b.Digest(), b.IRVersion()
	}
	// The exporter's own failures — a collector that is down, a batch that
	// was dropped — go to the structured log rather than to stderr through the
	// SDK's default handler, so they are redacted and correlated like
	// everything else.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		log.Warn("telemetry export failed", "error", err.Error())
	}))
	tracing, err := telemetry.SetupTracing(ctx, telemetry.TracingConfig{
		Endpoint: cfg.OTLPEndpoint, Insecure: cfg.OTLPInsecure, SampleRatio: cfg.TraceSampleRatio,
	}, res)
	if err != nil {
		return telemetry.Tracing{}, err
	}
	if cfg.OTLPEndpoint == "" {
		log.Info("tracing disabled; no collector configured")
	} else {
		log.Info("tracing to collector", "otlp.endpoint", cfg.OTLPEndpoint, "trace.sample_ratio", cfg.TraceSampleRatio)
	}
	return tracing, nil
}

// wireDetermination builds the quote, commit, decision and replay service, or
// returns nil in a cell with no evidence store — which then answers that
// surface with 503 rather than evaluating what it cannot record.
//
// The library holds the bundle this process started with, so a decision made
// under it replays here. A decision made under an earlier bundle replays as
// BUNDLE_UNAVAILABLE until the library is populated from the content store,
// which is a verdict about this cell rather than about the decision.
func wireDetermination(cfg config.Config, store *postgres.Store, content *rule.Holder, clk clock.Clock, ids idgen.Generator, log *slog.Logger) (*app.DeterminationService, error) {
	if cfg.EvidenceDir == "" {
		log.Warn("no evidence store configured; the determination surface will refuse with " + string(errs.ReasonNoContentBundle))
		return nil, nil
	}
	objects, err := adapterevidence.NewFileStore(cfg.EvidenceDir)
	if err != nil {
		return nil, err
	}
	library := &rule.Library{}
	if b := content.Current(); b != nil {
		library.Add(b)
	}
	trains := evidence.Trains{
		App: cfg.TrainApp, Content: cfg.TrainContent, AI: cfg.TrainAI, Adapter: cfg.TrainAdapter,
		Infra: cfg.TrainInfra, Schema: cfg.TrainSchema, Migration: cfg.TrainMigration,
	}
	svc := app.NewDeterminationService(content, library, store.Decisions(), objects, store, clk, ids, trains).
		WithIdempotency(app.NewIdempotency(store.Idempotency(), store, clk)).
		WithFiscal(app.FiscalStores{
			Accumulators: store.Accumulators(), Journals: store.Journals(),
			LegalEntities: store.LegalEntities(), Outbox: store.Outbox(), Obligations: store.Obligations(),
			Periods: store.Periods(),
		}).
		WithResponsibility(store.Responsibilities())
	log.Info("determination surface enabled", "evidence.dir", cfg.EvidenceDir)
	return svc, nil
}

// runBatchWorker executes queued batches until ctx ends. Every replica runs
// one; jobs are leased with SKIP LOCKED, so they share the queue without
// coordinating. A pass that fails is logged and retried on the next tick: the
// job's lease lapses and it is taken up again where its results end.
func runBatchWorker(ctx context.Context, svc *app.BatchService, log *slog.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for {
			found, err := svc.Work(ctx)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("batch pass failed", "error", err.Error())
				}
				break
			}
			if !found {
				break
			}
		}
	}
}

// runExplanationWorker explains committed decisions after the fact until ctx
// ends. It is never on the commit path: a decision is committed and answered
// before this ever reads it. A pass that fails is logged and the next tick
// tries again; the decisions it did not reach have no attempt and are listed
// again.
func runExplanationWorker(ctx context.Context, w *app.ExplanationWorker, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		p, err := w.Work(ctx)
		if err != nil && ctx.Err() == nil {
			log.Warn("explanation pass failed", "error", err.Error())
		}
		if p.Seen > 0 || p.Stopped != "" {
			log.Info("explanation pass", "seen", p.Seen, "model_calls", p.ModelCalls,
				"from_template", p.FromTemplate, "unsupported", p.Unsupported, "held_back", p.HeldBack, "failed", p.Failed, "stopped", p.Stopped)
		}
	}
}

// loadLegalMatrix reads the LegalAuthorization matrix (ADR-LEG-001). With
// none configured the cell still starts, and the gate blocks every legally
// sensitive action: an unknown posture fails closed (ZTAX-LEG-REQ-0007). A
// draft matrix — one nobody has approved — loads in development only.
func loadLegalMatrix(cfg config.Config, log *slog.Logger) (legal.Matrix, error) {
	if cfg.LegalMatrix == "" {
		log.Warn("no legal authorization matrix configured; every legally sensitive action will be blocked")
		return legal.Matrix{}, nil
	}
	// #nosec G304 -- a path from this process's own configuration.
	b, err := os.ReadFile(cfg.LegalMatrix)
	if err != nil {
		return legal.Matrix{}, fmt.Errorf("legal matrix: %w", err)
	}
	m, err := legal.ParseMatrix(b)
	if err != nil {
		return legal.Matrix{}, err
	}
	if m.Draft && cfg.Environment != "development" {
		return legal.Matrix{}, fmt.Errorf("legal matrix %s is a draft; a draft loads in development only", m.Version)
	}
	log.Info("legal authorization matrix loaded", "version", m.Version, "digest", m.Digest.String(), "rules", len(m.Rules), "draft", m.Draft)
	return m, nil
}

// loadWatchList reads the source watch list. With none configured the cell
// watches no source. One that is configured and cannot be read is fatal: a cell
// that started without it would look as though nothing needed watching.
func loadWatchList(cfg config.Config, log *slog.Logger) (watch.List, error) {
	if cfg.WatchList == "" {
		log.Warn("no source watch list configured; no official source is watched")
		return watch.List{}, nil
	}
	// #nosec G304 -- a path from this process's own configuration.
	b, err := os.ReadFile(cfg.WatchList)
	if err != nil {
		return watch.List{}, fmt.Errorf("watch list: %w", err)
	}
	l, err := watch.ParseList(b)
	if err != nil {
		return watch.List{}, err
	}
	log.Info("source watch list loaded", "pack", l.Pack, "sources", len(l.Sources), "approved", l.Approved)
	if !l.Approved {
		log.Warn("the source watch list is a placeholder: its limits and priorities are not approved", "pack", l.Pack)
	}
	return l, nil
}

// startSourceWatcher checks the watched sources on their schedule until ctx ends,
// when ZTAX_WATCH_AUTO turns it on. It reads the test website, or with
// ZTAX_WATCH_AUTO_OFFICIAL the official pages on the watch list. Every replica may
// run one: a source of the test website is read by one of them at a time, and the
// official websites are read by one server at a time, whatever the source. A
// site or tenant it cannot use stops the process, because a cell that started
// without the watcher it was told to run would only look watched.
func startSourceWatcher(ctx context.Context, cfg config.Config, list watch.List, svc *app.SourceWatchService, store *postgres.Store,
	clk clock.Clock, log *slog.Logger) error {
	if !cfg.WatchAuto {
		log.Info("automatic source watch is off; people check the sources")
		return nil
	}
	reader, err := sourceReader(cfg, list, clk)
	if err != nil {
		return err
	}
	auto := app.AutomaticWatch{Poll: cfg.WatchAutoInterval, TrialEvery: cfg.WatchAutoTrialEvery, Official: cfg.WatchAutoOfficial}
	for _, slug := range cfg.WatchAutoTenants {
		t, err := store.Tenants().BySlug(ctx, slug)
		if err != nil {
			return fmt.Errorf("ZTAX_WATCH_AUTO_TENANTS: tenant %q: %w", slug, err)
		}
		if !slices.Contains(auto.Tenants, t.ID) {
			auto.Tenants = append(auto.Tenants, t.ID)
		}
	}
	w := app.NewSourceWatcher(svc.WithAutomatic(auto), store.Tenants(), reader, cfg.Cell)
	if err := w.Ready(ctx); err != nil {
		return fmt.Errorf("ZTAX_WATCH_AUTO_TENANTS: %w", err)
	}
	if cfg.WatchAutoOfficial {
		go runSourceWatcher(ctx, oneServer(store, w.Work), cfg.WatchAutoInterval, log)
		log.Warn("automatic source watch is on; it READS THE OFFICIAL WEBSITES on the watch list", "pack", list.Pack,
			"sources", len(list.Sources), "tenants", len(auto.Tenants), "interval", cfg.WatchAutoInterval.String(),
			"hosted", cfg.WatchAutoOfficialHosted)
		return nil
	}
	go runSourceWatcher(ctx, w.Work, cfg.WatchAutoInterval, log)
	log.Warn("automatic source watch is on; it reads a test website only", "site", cfg.WatchAutoSite, "tenants", len(auto.Tenants),
		"interval", cfg.WatchAutoInterval.String(), "trial_every", cfg.WatchAutoTrialEvery.String())
	return nil
}

// sourceReader is what the watcher reads with: the official pages when that was
// asked for by name, and otherwise the test website.
func sourceReader(cfg config.Config, list watch.List, clk clock.Clock) (port.SourceReader, error) {
	if cfg.WatchAutoOfficial {
		r, err := officialsite.New(list, app.WatchPageLimit, clk)
		if err != nil {
			return nil, fmt.Errorf("ZTAX_WATCH_AUTO_OFFICIAL: %w", err)
		}
		return r, nil
	}
	r, err := testsite.New(cfg.WatchAutoSite, app.WatchPageLimit, testsite.Timeout)
	if err != nil {
		return nil, fmt.Errorf("ZTAX_WATCH_AUTO_SITE: %w", err)
	}
	return r, nil
}

// watchPass is one pass over the watched sources (app.SourceWatcher.Work).
type watchPass func(context.Context) (app.WatchPass, error)

// oneServer makes a pass only when no other server of this database is making one.
// Each server paces its own requests, so two of them would ask one official website
// at the same time. The one that finds the other at work tries again later.
func oneServer(store *postgres.Store, pass watchPass) watchPass {
	return func(ctx context.Context) (app.WatchPass, error) {
		var got app.WatchPass
		_, err := store.Alone(ctx, "official-websites", func() (err error) {
			got, err = pass(ctx)
			return err
		})
		return got, err
	}
}

func runSourceWatcher(ctx context.Context, work watchPass, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pass, err := work(ctx)
		if err != nil && ctx.Err() == nil {
			log.Warn("automatic source watch: some sources were not checked", "error", err.Error())
		}
		for outcome, n := range pass {
			log.Info("automatic source watch: checked", "outcome", string(outcome), "sources", n)
		}
	}
}

// loadMarketCatalogue reads the market research catalogue. With none
// configured the cell still starts, and the dashboard reports only the
// markets content covers: research is context, never a precondition.
func loadMarketCatalogue(cfg config.Config, log *slog.Logger) (market.Catalogue, error) {
	if cfg.MarketCatalogue == "" {
		log.Warn("no market research catalogue configured; coverage will list only markets with content")
		return market.Catalogue{}, nil
	}
	// #nosec G304 -- a path from this process's own configuration.
	b, err := os.ReadFile(cfg.MarketCatalogue)
	if err != nil {
		return market.Catalogue{}, fmt.Errorf("market catalogue: %w", err)
	}
	c, err := market.ParseCatalogue(b)
	if err != nil {
		return market.Catalogue{}, err
	}
	log.Info("market research catalogue loaded", "version", c.Version, "profiles", len(c.Markets))
	return c, nil
}

// contentInForce reads, at each call, the service families the active
// bundle covers per country at t. The bundle is swapped atomically, so the
// dashboard always reports the content a determination would use.
func contentInForce(h *rule.Holder) func(time.Time) map[string][]string {
	return func(t time.Time) map[string][]string {
		out := map[string][]string{}
		b := h.Current()
		if b == nil || b.Taxation() == nil {
			return out
		}
		for _, rg := range b.Taxation().Coverage(t) {
			out[rg.Country] = rg.Services
		}
		return out
	}
}

// wireSeals builds the period-seal service (ADR-0011 §2.4). A cell with the
// seal keyring verifies seals and proves inclusion; one that also has a
// signing key seals. With neither, the seal surface answers 503.
func wireSeals(cfg config.Config, store *postgres.Store, clk clock.Clock, ids idgen.Generator, log *slog.Logger) (*app.SealService, error) {
	if cfg.SealKeyring == "" {
		log.Warn("no seal keyring configured; the seal surface will refuse with 503")
		return nil, nil
	}
	// #nosec G304 -- a path from this process's own configuration.
	ringBytes, err := os.ReadFile(cfg.SealKeyring)
	if err != nil {
		return nil, fmt.Errorf("seal keyring: %w", err)
	}
	keyring, err := kms.ParseKeyring(ringBytes)
	if err != nil {
		return nil, err
	}
	objects, err := adapterevidence.NewFileStore(cfg.EvidenceDir)
	if err != nil {
		return nil, err
	}
	var signer kms.Signer
	if cfg.SealSigningKey != "" {
		notBefore, notAfter, ok := keyring.Window(cfg.SealKeyID)
		if !ok {
			return nil, fmt.Errorf("seal signing key %q is not in the seal keyring; its seals could not be verified", cfg.SealKeyID)
		}
		// #nosec G304 -- a path from this process's own configuration.
		pemBytes, err := os.ReadFile(cfg.SealSigningKey)
		if err != nil {
			return nil, fmt.Errorf("seal signing key: %w", err)
		}
		local, err := kms.NewLocalSigner(cfg.Environment, pemBytes, cfg.SealKeyID, notBefore, notAfter)
		if err != nil {
			return nil, err
		}
		signer = local
	}
	log.Info("seal surface enabled", "seal.keys", keyring.KeyIDs(), "seal.signing", signer != nil)
	return app.NewSealService(store.Decisions(), store.Seals(), objects, store, signer, keyring, clk, ids, cfg.Cell, 0), nil
}

// wireWebhooks builds the webhook administration service. A cell with no
// webhook key serves no webhooks: the key seals every signing secret, and a
// secret that cannot be sealed is not issued.
func wireWebhooks(cfg config.Config, store *postgres.Store, clk clock.Clock, ids idgen.Generator, log *slog.Logger) (*app.WebhookService, error) {
	if cfg.WebhookKeyRef == "" {
		log.Warn("no webhook key configured; the webhook surface will refuse with 503")
		return nil, nil
	}
	key, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.WebhookKeyRef)
	if err != nil {
		return nil, err
	}
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	log.Info("webhook surface enabled")
	return app.NewWebhookService(store.Webhooks(), box, store, clk, ids, cfg.WebhookAllowPrivate), nil
}

// wireMail builds the mailer and the services that send through it. A cell
// with no SMTP server sends nothing: invitations and resets answer 503, and so
// does the contact form, which also needs an inbox to deliver to.
func wireMail(cfg config.Config, store *postgres.Store, clk clock.Clock, ids idgen.Generator, log *slog.Logger) (*app.CredentialService, *app.ContactService, error) {
	if cfg.SMTPAddr == "" {
		log.Warn("no SMTP server configured; invitations, password resets and the contact form will refuse with 503")
		return nil, nil, nil
	}
	password, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.SMTPPasswordRef)
	if err != nil {
		return nil, nil, err
	}
	mail, err := mailer.NewSMTP(cfg.SMTPAddr, cfg.SMTPUsername, password, cfg.MailFrom)
	if err != nil {
		return nil, nil, err
	}
	credentials := app.NewCredentialService(store.Tenants(), store.Users(), store.Sessions(), store.CredentialTokens(),
		store.Audit(), store, clk, ids, mail, cfg.PublicURL)
	var contact *app.ContactService
	if cfg.ContactTo != "" {
		contact = app.NewContactService(mail, cfg.ContactTo)
	} else {
		log.Warn("no contact inbox configured; the contact form will refuse with 503")
	}
	log.Info("email enabled", "smtp.addr", cfg.SMTPAddr, "from", mail.From())
	return credentials, contact, nil
}

// wireModelGateway builds the Governed Model Gateway client (ADR-0006). A cell
// with no Gateway target gets a client over the Unconfigured transport: every
// AI call answers AI_GATEWAY_NOT_CONFIGURED, deterministic processing is
// unaffected, and the cell starts. A configured target is dialled lazily, so
// a Gateway that is down at start-up degrades AI assistance rather than
// stopping the cell.
func wireModelGateway(cfg config.Config, transfers port.AITransferLog, clk clock.Clock, ids idgen.Generator, log *slog.Logger) (*gateway.Client, func(), error) {
	transport := gateway.Transport(gateway.Unconfigured{})
	closeFn := func() {}
	// With no Gateway the policy is the zero one, which refuses everything. With
	// one, the registry file is loaded strictly now (a bad file stops the
	// process) and its kill switch is then followed on every call, with no
	// restart, failing closed if the file cannot be read.
	var policy gateway.PolicySource = gateway.StaticPolicy{}
	if cfg.AIGatewayTarget != "" {
		var err error
		if policy, err = gateway.NewFilePolicy(cfg.AIPolicyFile, log); err != nil {
			return nil, nil, err
		}
		gc := gateway.GRPCConfig{Target: cfg.AIGatewayTarget, InsecureLocal: cfg.AIGatewayInsecure}
		if cfg.AIGatewayTLSDir != "" {
			if gc.TLS, err = gateway.LoadMTLS(cfg.AIGatewayTLSDir); err != nil {
				return nil, nil, err
			}
		}
		g, err := gateway.NewGRPC(gc)
		if err != nil {
			return nil, nil, err
		}
		transport = g
		closeFn = func() { _ = g.Close() }
		log.Info("ai gateway configured", "target", cfg.AIGatewayTarget, "mtls", gc.TLS != nil)
	} else {
		log.Warn("no ai gateway configured; AI assistance will answer " + string(gateway.ReasonGatewayNotConfigured))
	}
	// With a Gateway, every crossing is written to the database before the
	// caller is answered, and a completed call whose record cannot be written
	// is not returned (ADR-0006 §2.7). With none, nothing crosses and the log
	// line is all there is, as before.
	var recorder gateway.TransferRecorder = gateway.SlogRecorder{Logger: log}
	if cfg.AIGatewayTarget != "" && transfers != nil {
		recorder = gateway.StoreRecorder{Log: transfers, IDs: ids, Logger: log}
	}
	client, err := gateway.New(gateway.Config{
		Transport: transport, Policy: policy,
		Recorder: recorder, Clock: clk, IDs: ids,
		Region: cfg.Region, Deadline: cfg.AIGatewayDeadline,
	})
	if err != nil {
		closeFn()
		return nil, nil, err
	}
	return client, closeFn, nil
}
