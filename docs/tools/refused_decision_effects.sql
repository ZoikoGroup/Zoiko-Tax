-- Fiscal effects of refused decisions already on disk (ZTAX-EXC-2026-0010;
-- ZTAX-US-CI-001 Part 3, steps 3 and 5).
--
-- Read-only. Run as the owner role, which reads every tenant, after migration
-- 000045 (it reads tax_decision.postable):
--
--   psql "$ZTAX_MIGRATE_DATABASE_URL" -f docs/tools/refused_decision_effects.sql
--
-- One row per guarded table: how many rows reference a decision that may not
-- post, their summed amount by currency, and how many tenants and decisions
-- they touch. No rows back means none were found; report that too. Rows found
-- here are corrected by linked reversals agreed with Finance, never deleted
-- or edited; then a migration runs VALIDATE CONSTRAINT on each
-- *_decision_may_post key 000045 added NOT VALID.

WITH effects AS (
  SELECT 'contribution_event' AS table_name, e.tenant_id, e.source_decision_id AS decision_id, e.amount, e.currency
    FROM ztax.contribution_event e
  UNION ALL
  SELECT 'threshold_crossing', e.tenant_id, e.source_decision_id, e.running_total, e.currency
    FROM ztax.threshold_crossing e
  UNION ALL
  SELECT 'obligation_contribution', e.tenant_id, e.decision_id, e.amount, e.currency
    FROM ztax.obligation_contribution e
  UNION ALL
  SELECT 'tcsl_journal_line', e.tenant_id, e.decision_id,
         CASE e.side WHEN 'DEBIT' THEN e.amount ELSE -e.amount END, e.currency
    FROM ztax.tcsl_journal_line e WHERE e.decision_id IS NOT NULL
  UNION ALL
  SELECT 'levy_responsibility', e.tenant_id, e.decision_id, NULL::numeric, NULL::text
    FROM ztax.levy_responsibility e
  UNION ALL
  SELECT 'fiscal_line_tax', e.tenant_id, e.decision_id, e.amount, NULL::text
    FROM ztax.fiscal_line_tax e
  UNION ALL
  SELECT 'refund', e.tenant_id, e.decision_id, e.amount, e.currency
    FROM ztax.refund e
)
SELECT f.table_name,
       f.currency,
       count(*)                      AS rows_found,
       sum(f.amount)                 AS amount,
       count(DISTINCT f.tenant_id)   AS tenants,
       count(DISTINCT f.decision_id) AS decisions,
       string_agg(DISTINCT d.outcome, ', ') AS outcomes
  FROM effects f
  JOIN ztax.tax_decision d ON d.tenant_id = f.tenant_id AND d.decision_id = f.decision_id
 WHERE NOT d.postable
 GROUP BY f.table_name, f.currency
 ORDER BY f.table_name, f.currency;
