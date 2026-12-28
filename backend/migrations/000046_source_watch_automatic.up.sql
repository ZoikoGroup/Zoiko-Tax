-- Automatic reading for the source watch: the cell may check a source itself.
--
-- A check the cell made, and the alert events and first copy that follow from
-- it, name nobody: checked_by, recorded_by and saved_by are NULL. The intake key
-- of such a check starts with 'automatic/', which the application refuses from a
-- person, so neither kind of check can pass for the other.
--
-- Only a person closes an alert, replaces a saved copy or pauses a source. The
-- constraints below hold that, whatever the application does.

ALTER TABLE ztax.source_watch_check
  ALTER COLUMN checked_by DROP NOT NULL,
  ADD CONSTRAINT source_watch_check_by_person_or_cell CHECK ((checked_by IS NULL) = starts_with(intake_key, 'automatic/'));

ALTER TABLE ztax.source_watch_alert_event
  ALTER COLUMN recorded_by DROP NOT NULL,
  ADD CONSTRAINT source_watch_alert_event_closed_by_person CHECK (recorded_by IS NOT NULL OR kind IN ('OPENED', 'CHECKED'));

ALTER TABLE ztax.source_watch_copy
  ALTER COLUMN saved_by DROP NOT NULL,
  ADD CONSTRAINT source_watch_copy_replaced_by_person CHECK (saved_by IS NOT NULL OR seq = 1);

COMMENT ON COLUMN ztax.source_watch_check.checked_by IS 'The person who looked. NULL when the cell read the source itself.';
COMMENT ON COLUMN ztax.source_watch_alert_event.recorded_by IS 'The person who acted. NULL for a check the cell made itself.';
COMMENT ON COLUMN ztax.source_watch_copy.saved_by IS 'The person whose check or decision saved it. NULL for a first copy the cell read itself.';
COMMENT ON TABLE ztax.source_watch_check IS
  'One look at a watched source, by a person or by the cell itself, and what it found. Append-only; a failed check is recorded as failed.';
