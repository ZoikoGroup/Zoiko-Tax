ALTER TABLE ztax.refund DROP CONSTRAINT IF EXISTS refund_decision_may_post;
ALTER TABLE ztax.refund DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.fiscal_line_tax DROP CONSTRAINT IF EXISTS fiscal_line_tax_decision_may_post;
ALTER TABLE ztax.fiscal_line_tax DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.levy_responsibility DROP CONSTRAINT IF EXISTS levy_responsibility_decision_may_post;
ALTER TABLE ztax.levy_responsibility DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.tcsl_journal_line DROP CONSTRAINT IF EXISTS tcsl_journal_line_decision_may_post;
ALTER TABLE ztax.tcsl_journal_line DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.obligation_contribution DROP CONSTRAINT IF EXISTS obligation_contribution_decision_may_post;
ALTER TABLE ztax.obligation_contribution DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.threshold_crossing DROP CONSTRAINT IF EXISTS threshold_crossing_decision_may_post;
ALTER TABLE ztax.threshold_crossing DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.contribution_event DROP CONSTRAINT IF EXISTS contribution_event_decision_may_post;
ALTER TABLE ztax.contribution_event DROP COLUMN IF EXISTS decision_postable;

ALTER TABLE ztax.tax_decision DROP CONSTRAINT IF EXISTS tax_decision_postable_key;
ALTER TABLE ztax.tax_decision DROP COLUMN IF EXISTS postable;
