-- Local development only. See 000004's header: production is forward-only.
DROP INDEX IF EXISTS ztax.content_rule_change_origin;
ALTER TABLE ztax.content_rule_change
  DROP CONSTRAINT IF EXISTS content_rule_change_new_rate_shape,
  DROP CONSTRAINT IF EXISTS content_rule_change_new_rate_whole,
  DROP COLUMN IF EXISTS new_rate,
  DROP COLUMN IF EXISTS new_rate_component;
