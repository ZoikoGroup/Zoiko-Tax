//go:build integration

package app_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// TestTenantLifecycle provisions a tenant and takes it through every status,
// checking what its administrator can do at each step and what is recorded.
func TestTenantLifecycle(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := postgres.NewStore(pool)
	clk, ids := clock.System{}, idgen.V7{}
	admin := app.NewAdminService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store, clk, ids, "local").
		InCell("local-dev").WithLegalEntities(store.LegalEntities())
	auth := app.NewAuthService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store, clk, ids)

	const email, password = "admin@lifecycle.example", "a-long-enough-test-password"
	slug := "life-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	by := app.OperatorAct{Operator: "jsmith", Reason: "integration test", Channel: app.ChannelCLI}
	in := app.ProvisionTenantInput{Slug: slug, DisplayName: "Lifecycle", AdminEmail: email, AdminName: "Admin",
		AdminPasswordProvider: app.StaticPassword(password), By: &by}
	tenant, _, err := admin.ProvisionTenant(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.ProvisionTenant(ctx, in); !errs.IsCategory(err, errs.CategoryConflict) {
		t.Fatalf("a second tenant took the same handle: %v", err)
	}

	signIn := func() (app.SignInResult, error) {
		return auth.SignIn(ctx, app.SignInInput{TenantSlug: slug, Email: email, Password: password})
	}
	move := func(to identity.TenantStatus) {
		t.Helper()
		if _, err := admin.SetTenantStatus(ctx, slug, to, by); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(to identity.TenantStatus) {
		t.Helper()
		if _, err := admin.SetTenantStatus(ctx, slug, to, by); errs.ReasonOf(err) != errs.ReasonStateTransitionInvalid {
			t.Fatalf("to %s: got %v, want a refused transition", to, err)
		}
	}

	session, err := signIn()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.SetTenantStatus(ctx, slug, identity.TenantSuspended, app.OperatorAct{Operator: "jsmith", Channel: app.ChannelCLI}); errs.ReasonOf(err) != errs.ReasonMissingField {
		t.Fatalf("a suspension with no reason: %v", err)
	}
	refused(identity.TenantActive)
	move(identity.TenantSuspended)
	if _, err := signIn(); errs.ReasonOf(err) != errs.ReasonTenantSuspended {
		t.Fatalf("sign-in while suspended: %v", err)
	}
	if _, err := auth.Authenticate(ctx, session.Token.Cookie()); errs.ReasonOf(err) != errs.ReasonTenantSuspended {
		t.Fatalf("live session while suspended: %v", err)
	}
	move(identity.TenantActive)
	if _, err := signIn(); err != nil {
		t.Fatalf("sign-in after reactivation: %v", err)
	}

	// An operator still holding the old status loses to the one who moved it.
	if err := store.Tenants().SetStatus(ctx, tenant.ID, identity.TenantSuspended, identity.TenantActive, "stale", nil, time.Now()); errs.ReasonOf(err) != errs.ReasonStateTransitionInvalid {
		t.Fatalf("a stale status change: %v", err)
	}

	move(identity.TenantClosed)
	refused(identity.TenantActive)
	refused(identity.TenantSuspended)
	if _, err := signIn(); errs.ReasonOf(err) != errs.ReasonTenantSuspended {
		t.Fatalf("sign-in to a closed tenant: %v", err)
	}

	_, records, err := admin.TenantBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, r := range records {
		counts[r.Action]++
		if d := string(r.Detail); !strings.Contains(d, "jsmith") || !strings.Contains(d, "integration test") {
			t.Errorf("%s does not name its operator and reason: %s", r.Action, d)
		}
	}
	if len(counts) != 2 || counts["TENANT_PROVISIONED"] != 1 || counts["TENANT_STATUS_CHANGED"] != 3 {
		t.Errorf("audit records: %v", counts)
	}

	tenants, err := admin.ListTenants(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range tenants {
		if got.ID == tenant.ID && got.Status == identity.TenantClosed {
			return
		}
	}
	t.Error("the closed tenant is not in the list")
}
