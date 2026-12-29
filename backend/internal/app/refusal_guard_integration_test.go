//go:build integration

package app_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
)

// ZTAX-EXC-2026-0010 and ZTAX-US-CI-001 Part 3: a refused decision has no
// fiscal effect, held by the database as well as the service, so a direct
// write that skips the service is refused too (migration 000048).

// A fiscal document cannot present tax from a refused decision: the figures
// the evidence keeps from before the refusal are not billable.
func TestIntegrationADocumentCannotBillARefusedDecision(t *testing.T) {
	c := openFiscalCellWith(t, heldPack(t))
	d := c.mustCommit(t, "k-held-bill", "INV-HELD/BILL", "100.00", "3", nil)
	s, err := c.issue(t, c.documents(), "held-bill", c.docLine(t, d, "100.00", "21.00", ""))
	refused(t, s, err, errs.ReasonInvalidValue)
	if n := c.tenantRows(t, "fiscal_line_tax"); n != 0 {
		t.Fatalf("a refused decision's tax reached %d document line(s)", n)
	}
}

func TestIntegrationTheDatabaseRefusesEffectsOfARefusedDecision(t *testing.T) {
	c := openFiscalCellWith(t, heldPack(t))
	d := c.mustCommit(t, "k-held-db", "INV-HELD/DB", "100.00", "3", nil)
	owner := ownerPool(t)

	var postable bool
	if err := owner.QueryRow(c.ctx, `SELECT postable FROM ztax.tax_decision WHERE tenant_id = $1 AND decision_id = $2`,
		c.tenant.UUID(), d.UUID()).Scan(&postable); err != nil {
		t.Fatal(err)
	}
	if postable {
		t.Fatal("a refused decision is marked postable")
	}

	// A threshold crossing needs the contribution that caused it
	// (threshold_crossing_contribution_fk), so the contribution's guard holds
	// it too; 000048's key on it is the same rule stated directly.
	writes := []struct {
		name, constraint, sql string
	}{
		{"contribution", "contribution_event_decision_may_post",
			`INSERT INTO ztax.contribution_event (tenant_id, accumulator_key, seq, source_decision_id, amount, currency, event_time, recorded_at)
			 VALUES ($1, 'guard', 1, $2, 1, 'EUR', now(), now())`},
		{"assessment", "obligation_contribution_decision_may_post",
			`INSERT INTO ztax.obligation_contribution (tenant_id, business_key, decision_id, kind, amount, currency, recorded_at)
			 VALUES ($1, 'guard', $2, 'ASSESS', 1, 'EUR', now())`},
	}
	for _, w := range writes {
		_, err := owner.Exec(c.ctx, w.sql, c.tenant.UUID(), d.UUID())
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23503" || pg.ConstraintName != w.constraint {
			t.Errorf("%s for a refused decision: %v, want a foreign-key refusal on %s", w.name, err, w.constraint)
		}
	}

	// The column cannot be set false to dodge the key.
	_, err := owner.Exec(c.ctx, `INSERT INTO ztax.contribution_event
		(tenant_id, accumulator_key, seq, source_decision_id, amount, currency, event_time, recorded_at, decision_postable)
		VALUES ($1, 'guard', 2, $2, 1, 'EUR', now(), now(), false)`, c.tenant.UUID(), d.UUID())
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23514" {
		t.Errorf("decision_postable false: %v, want a check violation", err)
	}
}

// The control: the same direct write for a decision that may post is
// accepted, so the refusals above are the guard and not a malformed insert.
// And once an effect stands, its decision cannot be turned into a refusal.
func TestIntegrationTheDatabaseAcceptsEffectsOfAPostableDecision(t *testing.T) {
	c := openFiscalCell(t)
	d := c.mustCommit(t, "k-ok-db", "INV-OK/DB", "100.00", "3", nil)
	owner := ownerPool(t)
	if _, err := owner.Exec(c.ctx, `INSERT INTO ztax.obligation_contribution (tenant_id, business_key, decision_id, kind, amount, currency, recorded_at)
		VALUES ($1, 'guard', $2, 'ASSESS', 1, 'EUR', now())`, c.tenant.UUID(), d.UUID()); err != nil {
		t.Fatalf("an assessment for an advisory decision: %v", err)
	}
	if _, err := owner.Exec(c.ctx, `UPDATE ztax.tax_decision SET outcome = 'REVIEW_REQUIRED' WHERE tenant_id = $1 AND decision_id = $2`,
		c.tenant.UUID(), d.UUID()); err == nil {
		t.Fatal("a decision with effects was turned into a refusal")
	}
}
