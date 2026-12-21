//go:build integration

package postgres_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
)

// Migration 000043 against a real PostgreSQL: every treatment the engine can
// give a levy is one levy_responsibility accepts. A verified exemption gives
// EXEMPT, and before 000043 committing it failed on this constraint.
func TestIntegrationLevyResponsibilityAcceptsEveryTreatment(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer pool.Close()

	var def string
	if err := pool.QueryRow(ctx, `
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'levy_responsibility_treatment_known'
		  AND conrelid = 'ztax.levy_responsibility'::regclass`).Scan(&def); err != nil {
		t.Fatalf("read constraint: %v", err)
	}
	for _, treatment := range []string{
		taxation.TreatmentCustomerCharge, taxation.TreatmentProviderCost,
		taxation.TreatmentReverseCharge, taxation.TreatmentExempt,
	} {
		if !strings.Contains(def, "'"+treatment+"'") {
			t.Errorf("levy_responsibility_treatment_known does not admit %s: %s", treatment, def)
		}
	}
}
