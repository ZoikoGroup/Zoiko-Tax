-- A refused decision has no fiscal effect, enforced by the database
-- (ZTAX-EXC-2026-0010; ZTAX-US-CI-001 Part 3; ZTAX-DET-REQ-0036).
--
-- The service already returns a refused decision before any contribution,
-- assessment or posting (app/fiscal_record.go). This is the second wall: a
-- row that carries a fiscal effect can only reference a decision whose
-- outcome may post. A direct insert, a future code path that forgets the
-- check, or a replayed batch all meet the same refusal.
--
-- The guard is an allowlist. postable is true for AUTHORITATIVE and ADVISORY
-- and false for every other outcome, so an outcome added to
-- tax_decision_outcome_known later is refused here until someone adds it.
--
-- Each guarded table carries decision_postable, always true (its CHECK), and
-- a foreign key on (tenant_id, decision, decision_postable) to
-- (tenant_id, decision_id, postable). The key can only be satisfied by a
-- decision whose postable is true. Inserts need no change: the column
-- defaults to true. Where the decision column is NULL (a journal line with no
-- source decision) the key is not checked, which is MATCH SIMPLE's rule.
--
-- tax_decision is append-only for ztax_app, so an outcome never changes
-- after the fact; were the owner to change one to a refusal, the referenced
-- key would change under its dependants and the update would be refused.
--
-- NOT VALID: the keys bind every row written from now on, but rows written
-- before the service guard are not checked by this migration, so it applies
-- on a cell that holds them. docs/tools/refused_decision_effects.sql lists
-- such rows; once they are reversed (never deleted), a later migration runs
-- VALIDATE CONSTRAINT on each key below.

ALTER TABLE ztax.tax_decision
  ADD COLUMN postable boolean GENERATED ALWAYS AS (outcome IN ('AUTHORITATIVE', 'ADVISORY')) STORED;
ALTER TABLE ztax.tax_decision
  ADD CONSTRAINT tax_decision_postable_key UNIQUE (tenant_id, decision_id, postable);

-- Accumulator contributions (ADR-0004).
ALTER TABLE ztax.contribution_event
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT contribution_event_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.contribution_event
  ADD CONSTRAINT contribution_event_decision_may_post
  FOREIGN KEY (tenant_id, source_decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Threshold crossings a contribution caused.
ALTER TABLE ztax.threshold_crossing
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT threshold_crossing_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.threshold_crossing
  ADD CONSTRAINT threshold_crossing_decision_may_post
  FOREIGN KEY (tenant_id, source_decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Obligation assessments and withdrawals.
ALTER TABLE ztax.obligation_contribution
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT obligation_contribution_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.obligation_contribution
  ADD CONSTRAINT obligation_contribution_decision_may_post
  FOREIGN KEY (tenant_id, decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Subledger journal lines. decision_id is NULL on lines no decision caused.
ALTER TABLE ztax.tcsl_journal_line
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT tcsl_journal_line_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.tcsl_journal_line
  ADD CONSTRAINT tcsl_journal_line_decision_may_post
  FOREIGN KEY (tenant_id, decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Who incurs, collects, reports and remits each levy of the decision.
ALTER TABLE ztax.levy_responsibility
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT levy_responsibility_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.levy_responsibility
  ADD CONSTRAINT levy_responsibility_decision_may_post
  FOREIGN KEY (tenant_id, decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Tax presented on a fiscal document line.
ALTER TABLE ztax.fiscal_line_tax
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT fiscal_line_tax_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.fiscal_line_tax
  ADD CONSTRAINT fiscal_line_tax_decision_may_post
  FOREIGN KEY (tenant_id, decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;

-- Refunds of tax a decision collected.
ALTER TABLE ztax.refund
  ADD COLUMN decision_postable boolean NOT NULL DEFAULT true,
  ADD CONSTRAINT refund_decision_postable CHECK (decision_postable);
ALTER TABLE ztax.refund
  ADD CONSTRAINT refund_decision_may_post
  FOREIGN KEY (tenant_id, decision_id, decision_postable)
  REFERENCES ztax.tax_decision (tenant_id, decision_id, postable) NOT VALID;
