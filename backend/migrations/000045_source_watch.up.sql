-- Manual source watch (ZTAX-CONT-REQ-0018, -0019): a person looks at the
-- official pages behind the tax rules, and what they found is recorded here.
--
--   source_watch_page              a page kept for comparison, by its SHA-256.
--   source_watch_check             one look at one source: its outcome, and the
--                                  page when it is a first copy or may have
--                                  changed. A failed check is recorded as
--                                  CHECK_FAILED, never as no change.
--   source_watch_copy              the saved copy later checks are compared
--                                  with. The first is the first page read; each
--                                  later one belongs to an alert, and an alert
--                                  gives at most one.
--   source_watch_alert(_event)     an alert and its history: opened by a check,
--                                  added to by later ones, and closed once, by a
--                                  recorded regulatory change or by a dismissal
--                                  with its reason.
--   source_watch_suspension_event  a person taking a source out of use, or
--                                  putting it back, with the reason.
--
-- What is watched is content/watch/<pack>.json; only what was found is here. The
-- state of a source (HEALTHY, DEGRADED, STALE, UNKNOWN, SUSPENDED) is worked out
-- when it is read, because it changes with time and not with a write.
--
-- Per tenant, append-only. Nothing here references a tax decision, a rule or
-- content: a check changes no tax result.

CREATE TABLE ztax.source_watch_page (
  tenant_id  uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  sha256     text        NOT NULL,
  body       bytea       NOT NULL,
  stored_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, sha256),
  -- The body is the page its key says it is.
  CONSTRAINT source_watch_page_is_its_digest CHECK (sha256 = encode(sha256(body), 'hex')),
  CONSTRAINT source_watch_page_size CHECK (octet_length(body) BETWEEN 1 AND 2097152)
);

CREATE TABLE ztax.source_watch_check (
  tenant_id        uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  check_id         uuid        NOT NULL,
  pack_id          text        NOT NULL,
  source_id        text        NOT NULL,
  source_url       text        NOT NULL,
  outcome          text        NOT NULL,
  reason           text        NOT NULL,
  received_sha256  text        NULL,
  page_sha256      text        NULL,
  old_text         text        NULL,
  new_text         text        NULL,
  checked_at       timestamptz NOT NULL,
  checked_by       uuid        NOT NULL,
  intake_key       text        NOT NULL,
  intake_hash      text        NOT NULL,
  PRIMARY KEY (tenant_id, check_id),
  FOREIGN KEY (tenant_id, page_sha256) REFERENCES ztax.source_watch_page (tenant_id, sha256),
  CONSTRAINT source_watch_check_outcome_known CHECK (outcome IN ('FIRST_COPY', 'UNCHANGED', 'LAYOUT_ONLY',
    'POSSIBLE_CHANGE', 'REMOVED', 'CHECK_FAILED')),
  -- A page was read only if there was one, and it is kept exactly when it is
  -- the first copy or may have changed.
  CONSTRAINT source_watch_check_read_a_page CHECK (outcome IN ('REMOVED', 'CHECK_FAILED') OR received_sha256 IS NOT NULL),
  CONSTRAINT source_watch_check_keeps_page CHECK ((outcome IN ('FIRST_COPY', 'POSSIBLE_CHANGE')) = (page_sha256 IS NOT NULL)
    AND (page_sha256 IS NULL OR page_sha256 = received_sha256)),
  CONSTRAINT source_watch_check_shows_difference CHECK ((outcome = 'POSSIBLE_CHANGE') = (old_text IS NOT NULL)
    AND (old_text IS NULL) = (new_text IS NULL)),
  CONSTRAINT source_watch_check_digests CHECK ((received_sha256 IS NULL OR received_sha256 ~ '^[0-9a-f]{64}$')
    AND intake_hash ~ '^zt1:[0-9a-f]{64}$'),
  CONSTRAINT source_watch_check_text_length CHECK (length(pack_id) BETWEEN 1 AND 100 AND length(source_id) BETWEEN 1 AND 100
    AND length(source_url) BETWEEN 9 AND 2048 AND length(reason) BETWEEN 1 AND 500
    AND (old_text IS NULL OR (length(old_text) <= 8000 AND length(new_text) <= 8000))
    AND length(intake_key) BETWEEN 1 AND 255)
);
CREATE UNIQUE INDEX source_watch_check_intake_once ON ztax.source_watch_check (tenant_id, intake_key);
CREATE INDEX source_watch_check_recent ON ztax.source_watch_check (tenant_id, pack_id, source_id, checked_at DESC, check_id DESC);

CREATE TABLE ztax.source_watch_alert (
  tenant_id  uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  alert_id   uuid        NOT NULL,
  pack_id    text        NOT NULL,
  source_id  text        NOT NULL,
  opened_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, alert_id),
  CONSTRAINT source_watch_alert_text_length CHECK (length(pack_id) BETWEEN 1 AND 100 AND length(source_id) BETWEEN 1 AND 100)
);
CREATE INDEX source_watch_alert_recent ON ztax.source_watch_alert (tenant_id, pack_id, opened_at DESC, alert_id DESC);

CREATE TABLE ztax.source_watch_alert_event (
  tenant_id    uuid        NOT NULL,
  alert_id     uuid        NOT NULL,
  seq          integer     NOT NULL,
  kind         text        NOT NULL,
  check_id     uuid        NULL,
  change_id    uuid        NULL,
  reason       text        NULL,
  recorded_at  timestamptz NOT NULL,
  recorded_by  uuid        NOT NULL,
  PRIMARY KEY (tenant_id, alert_id, seq),
  FOREIGN KEY (tenant_id, alert_id) REFERENCES ztax.source_watch_alert (tenant_id, alert_id),
  FOREIGN KEY (tenant_id, check_id) REFERENCES ztax.source_watch_check (tenant_id, check_id),
  FOREIGN KEY (tenant_id, change_id) REFERENCES ztax.regulatory_change (tenant_id, change_id),
  CONSTRAINT source_watch_alert_event_kind_known CHECK (kind IN ('OPENED', 'CHECKED', 'CHANGE_RECORDED', 'DISMISSED')),
  CONSTRAINT source_watch_alert_event_opened_first CHECK ((kind = 'OPENED') = (seq = 1)),
  CONSTRAINT source_watch_alert_event_check CHECK ((kind IN ('OPENED', 'CHECKED')) = (check_id IS NOT NULL)),
  CONSTRAINT source_watch_alert_event_change CHECK ((kind = 'CHANGE_RECORDED') = (change_id IS NOT NULL)),
  CONSTRAINT source_watch_alert_event_reason_given CHECK (kind <> 'DISMISSED' OR reason IS NOT NULL),
  CONSTRAINT source_watch_alert_event_text_length CHECK (reason IS NULL OR length(reason) BETWEEN 1 AND 2000)
);
-- An alert closes once.
CREATE UNIQUE INDEX source_watch_alert_event_closed_once ON ztax.source_watch_alert_event (tenant_id, alert_id)
  WHERE kind IN ('CHANGE_RECORDED', 'DISMISSED');

CREATE TABLE ztax.source_watch_copy (
  tenant_id  uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  pack_id    text        NOT NULL,
  source_id  text        NOT NULL,
  seq        integer     NOT NULL,
  sha256     text        NOT NULL,
  alert_id   uuid        NULL,
  saved_at   timestamptz NOT NULL,
  saved_by   uuid        NOT NULL,
  PRIMARY KEY (tenant_id, pack_id, source_id, seq),
  FOREIGN KEY (tenant_id, sha256) REFERENCES ztax.source_watch_page (tenant_id, sha256),
  FOREIGN KEY (tenant_id, alert_id) REFERENCES ztax.source_watch_alert (tenant_id, alert_id),
  -- Only the first copy is saved without an alert.
  CONSTRAINT source_watch_copy_replaced_by_alert CHECK (seq >= 1 AND (seq = 1) = (alert_id IS NULL)),
  CONSTRAINT source_watch_copy_text_length CHECK (length(pack_id) BETWEEN 1 AND 100 AND length(source_id) BETWEEN 1 AND 100)
);
CREATE UNIQUE INDEX source_watch_copy_once_per_alert ON ztax.source_watch_copy (tenant_id, alert_id) WHERE alert_id IS NOT NULL;

CREATE TABLE ztax.source_watch_suspension_event (
  tenant_id    uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  pack_id      text        NOT NULL,
  source_id    text        NOT NULL,
  seq          integer     NOT NULL,
  suspended    boolean     NOT NULL,
  reason       text        NOT NULL,
  recorded_at  timestamptz NOT NULL,
  recorded_by  uuid        NOT NULL,
  PRIMARY KEY (tenant_id, pack_id, source_id, seq),
  -- A source starts in use, so its first event suspends it.
  CONSTRAINT source_watch_suspension_event_alternates CHECK (seq >= 1 AND suspended = (seq % 2 = 1)),
  CONSTRAINT source_watch_suspension_event_text_length CHECK (length(pack_id) BETWEEN 1 AND 100
    AND length(source_id) BETWEEN 1 AND 100 AND length(reason) BETWEEN 1 AND 2000)
);

REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_page FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_check FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_copy FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_alert FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_alert_event FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.source_watch_suspension_event FROM ztax_app;

ALTER TABLE ztax.source_watch_page ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_page
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.source_watch_check ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_check
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.source_watch_copy ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_copy
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.source_watch_alert ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_alert
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.source_watch_alert_event ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_alert_event
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.source_watch_suspension_event ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.source_watch_suspension_event
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

COMMENT ON TABLE ztax.source_watch_page IS
  'A page kept to compare a watched source with, by its SHA-256. Append-only.';
COMMENT ON TABLE ztax.source_watch_check IS
  'One look at a watched source by a person, and what it found. Append-only; a failed check is recorded as failed.';
COMMENT ON TABLE ztax.source_watch_copy IS
  'The saved copies of a watched source, in order; the last is compared with. Replaced only on a closed alert. Append-only.';
COMMENT ON TABLE ztax.source_watch_alert IS
  'An alert that a watched source needs a person. Immutable; its status is its event history.';
COMMENT ON TABLE ztax.source_watch_alert_event IS
  'The checks an alert rests on, and the recorded change or dismissal that closed it, in order. Append-only.';
COMMENT ON TABLE ztax.source_watch_suspension_event IS
  'A watched source taken out of use or put back, with the reason, in order. Append-only.';
