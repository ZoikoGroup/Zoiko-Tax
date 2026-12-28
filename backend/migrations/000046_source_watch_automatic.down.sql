-- Local development only. See 000004's header: production is forward-only.
-- It fails, and changes nothing, once the cell has recorded a check of its own:
-- there is no person to name on it.
ALTER TABLE ztax.source_watch_copy
  DROP CONSTRAINT source_watch_copy_replaced_by_person,
  ALTER COLUMN saved_by SET NOT NULL;
ALTER TABLE ztax.source_watch_alert_event
  DROP CONSTRAINT source_watch_alert_event_closed_by_person,
  ALTER COLUMN recorded_by SET NOT NULL;
ALTER TABLE ztax.source_watch_check
  DROP CONSTRAINT source_watch_check_by_person_or_cell,
  ALTER COLUMN checked_by SET NOT NULL;
