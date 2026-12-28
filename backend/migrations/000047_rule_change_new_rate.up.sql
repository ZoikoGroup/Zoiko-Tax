-- The rate a rate change sets, on the rule approval queue.
--
-- A proposal says what it changes in words, for the people who review it. These
-- two optional columns say it so that it can be compared: the component of the
-- rule content whose rate changes, and its new ad valorem rate as a fraction
-- (0.031 is 3.1%), from the proposal's effective_from.
--
-- They are what the running rules are compared with to say whether an approved
-- change is live. Nothing here stores that answer: it is worked out from the
-- rules in use each time it is asked. Proposals recorded before this migration
-- carry neither, and so are never said to be live.

ALTER TABLE ztax.content_rule_change
  ADD COLUMN new_rate_component text NULL,
  ADD COLUMN new_rate           text NULL,
  ADD CONSTRAINT content_rule_change_new_rate_whole CHECK ((new_rate_component IS NULL) = (new_rate IS NULL)
    AND (new_rate IS NULL OR change_type = 'RATE_CHANGE')),
  ADD CONSTRAINT content_rule_change_new_rate_shape CHECK (
    (new_rate_component IS NULL OR new_rate_component ~ '^[a-z0-9][a-z0-9._-]{0,199}$')
    AND (new_rate IS NULL OR new_rate ~ '^(0(\.[0-9]{1,12})?|1)$'));

-- The proposals made from one accepted recommendation are found by its hand-off
-- reference.
CREATE INDEX content_rule_change_origin ON ztax.content_rule_change (tenant_id, origin_ref)
  WHERE origin_ref IS NOT NULL;

COMMENT ON COLUMN ztax.content_rule_change.new_rate_component IS
  'The component of the rule content whose rate this change sets, as the content names it.';
COMMENT ON COLUMN ztax.content_rule_change.new_rate IS
  'Its new ad valorem rate as a fraction, from effective_from. Compared with the running rules; never applied to anything.';
