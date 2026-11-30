//go:build integration

package postgres_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// Migration 000040 against a real PostgreSQL (ADR-0018 §2.4 tier 3): the AI
// transfer log round-trips, is tenant-scoped by the repository and by row-level
// security, and is insert-only. It reuses the residency harness, which makes a
// tenant homed in a cell.

func aiTransfer(tenant id.TenantID, outcome, invocation string, at time.Time) port.AITransferRecord {
	return port.AITransferRecord{
		Tenant:     tenant,
		TransferID: uuid.Must(uuid.NewV7()),
		Kind:       "SUGGESTION", UseCase: "classification-review", Region: "eu-west-1",
		DataClass: privacy.P5, DataClasses: []privacy.Class{privacy.P0, privacy.P5},
		RiskTier: ai.RiskTierT2, Authority: ai.AuthorityOutcomeA1,
		ModelProfile: "model:m", ProviderProfile: "provider:p", PromptProfile: "prompt:q", AiTrainVersion: "ai-1",
		Outcome: outcome, InvocationID: invocation, RecordedAt: at,
	}
}

func TestIntegrationAITransferRoundTripsAndIsTenantScoped(t *testing.T) {
	c := openResidency(t)
	log := c.store.AITransfers()
	at := time.Now().UTC().Truncate(time.Microsecond)

	completed := aiTransfer(c.tenant, "COMPLETED", "0123456789abcdef0123456789abcdef", at)
	refused := aiTransfer(c.tenant, "REFUSED", "", at.Add(time.Second))
	refused.Reason = "AI_KILL_SWITCH_ENGAGED"
	refused.ModelProfile, refused.ProviderProfile, refused.PromptProfile, refused.AiTrainVersion = "", "", "", ""
	for _, r := range []port.AITransferRecord{completed, refused} {
		if err := log.Append(c.scoped(c.tenant), r); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := log.List(c.scoped(c.tenant), 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("list: %v, %d rows", err, len(rows))
	}
	// Newest first: the refusal, then the completed call.
	if rows[0].TransferID != refused.TransferID || rows[1].TransferID != completed.TransferID {
		t.Fatalf("order: %v then %v", rows[0].TransferID, rows[1].TransferID)
	}
	got := rows[1]
	if got.Outcome != "COMPLETED" || got.InvocationID != completed.InvocationID || got.Tenant != c.tenant ||
		got.UseCase != completed.UseCase || got.DataClass != privacy.P5 || len(got.DataClasses) != 2 ||
		got.ModelProfile != "model:m" || !got.RecordedAt.Equal(at) {
		t.Fatalf("round trip: got %+v, want %+v", got, completed)
	}
	// A refusal stores no invocation id as NULL, and no routing as empty.
	if rows[0].InvocationID != "" || rows[0].Reason != "AI_KILL_SWITCH_ENGAGED" || rows[0].ModelProfile != "" {
		t.Fatalf("refusal: %+v", rows[0])
	}
	var nulls int
	// The owner role, not the application's: row-level security shows the
	// application's pool nothing without a tenant scope, which is the point of it.
	if err := ownerPool(t).QueryRow(c.ctx, `SELECT count(*) FROM ztax.ai_transfer WHERE tenant_id = $1 AND invocation_id IS NULL`,
		c.tenant.UUID()).Scan(&nulls); err != nil {
		t.Fatal(err)
	}
	if nulls != 1 {
		t.Fatalf("rows with a NULL invocation id = %d, want 1", nulls)
	}

	// Another tenant sees none of it, and cannot write under this one.
	other := c.newHomedTenant(t, "eu-west-1")
	if rows, err := log.List(c.scoped(other), 10); err != nil || len(rows) != 0 {
		t.Fatalf("another tenant listed %d rows: %v", len(rows), err)
	}
	if err := log.Append(c.scoped(other), completed); !errs.IsCategory(err, errs.CategoryPolicy) {
		t.Fatalf("another tenant appended this tenant's record: %v", err)
	}
}

// With no tenant in the context the repository refuses, and the database
// refuses a row for a tenant that does not exist.
func TestIntegrationAITransferRefusesWhatItShould(t *testing.T) {
	c := openResidency(t)
	log := c.store.AITransfers()
	rec := aiTransfer(c.tenant, "COMPLETED", "x", time.Now().UTC())
	if err := log.Append(c.ctx, rec); !errs.IsCategory(err, errs.CategoryPolicy) {
		t.Fatalf("an append with no tenant in scope: %v", err)
	}

	ghost := id.NewTenantID(uuid.Must(uuid.NewV7()))
	if err := log.Append(c.scoped(ghost), aiTransfer(ghost, "COMPLETED", "", time.Now().UTC())); err == nil {
		t.Fatal("a record for a tenant that does not exist was stored")
	}
	// The same record twice is one crossing, not two.
	if err := log.Append(c.scoped(c.tenant), rec); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(c.scoped(c.tenant), rec); !errs.IsCategory(err, errs.CategoryConflict) {
		t.Fatalf("the same record twice: %v", err)
	}
}

// The table itself, for a writer that is not the adapter.
func TestIntegrationAITransferTableConstraints(t *testing.T) {
	c := openResidency(t)
	insert := func(outcome string, invocation any) error {
		_, err := ownerPool(t).Exec(c.ctx, `
			INSERT INTO ztax.ai_transfer (tenant_id, transfer_id, kind, use_case, region, data_class, data_classes,
				risk_tier, authority, outcome, invocation_id, recorded_at)
			VALUES ($1, $2, 'SUGGESTION', 'classification-review', 'eu-west-1', 'P0', ARRAY['P0'], 'T1', 'A1', $3, $4, now())`,
			c.tenant.UUID(), uuid.Must(uuid.NewV7()), outcome, invocation)
		return err
	}
	if err := insert("COMPLETED", nil); err != nil {
		t.Fatalf("a well-formed row: %v", err)
	}
	if err := insert("MAYBE", nil); err == nil {
		t.Fatal("the table accepted an outcome it does not know")
	}
	if err := insert("COMPLETED", ""); err == nil {
		t.Fatal("the table accepted an empty invocation id")
	}
	if err := insert("COMPLETED", strings.Repeat("a", 65)); err == nil {
		t.Fatal("the table accepted an invocation id of 65 characters")
	}
}

func TestIntegrationAITransferIsInsertOnly(t *testing.T) {
	c := openResidency(t)
	for _, tc := range []struct {
		privilege string
		want      bool
	}{
		{"INSERT", true}, {"SELECT", true}, {"UPDATE", false}, {"DELETE", false}, {"TRUNCATE", false},
	} {
		var got bool
		if err := c.pool.QueryRow(c.ctx, `SELECT has_table_privilege('ztax_app', 'ztax.ai_transfer', $1)`,
			tc.privilege).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("ztax_app %s on ai_transfer = %v, want %v", tc.privilege, got, tc.want)
		}
	}
}
