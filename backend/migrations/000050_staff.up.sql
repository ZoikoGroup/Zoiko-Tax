-- Staff accounts for the tenant console (ztax-console; ZTAX-SEC-REQ-0015,
-- -0017, ADR-0009 §2.6).
--
-- Staff are the people who run the estate. They are not users of any tenant:
-- they hold no tenant role, no tenant session, and no way into ztax-core. So
-- these tables carry no tenant_id, and their row-level policy admits only the
-- 'staff' scope, which the console and ztax-admin take by name. A statement
-- in ztax-core runs under a tenant's scope or the cell's, and sees nothing
-- here.

CREATE TABLE ztax.staff_user (
  -- username is the identity: it is what the audit trail of a tenant names as
  -- its operator, so it is never renamed and never reused.
  username          text        PRIMARY KEY,
  password_verifier text        NOT NULL,
  status            text        NOT NULL,
  created_at        timestamptz NOT NULL,
  CONSTRAINT staff_user_status_known CHECK (status IN ('ACTIVE', 'DISABLED')),
  CONSTRAINT staff_user_username_shape CHECK (username ~ '^[a-z0-9][a-z0-9._-]{1,62}$')
);

-- Append-only: who was given an account, by whom and why, and every sign-in.
CREATE TABLE ztax.staff_event (
  event_id    uuid        PRIMARY KEY,
  username    text        NOT NULL REFERENCES ztax.staff_user (username),
  action      text        NOT NULL,
  -- operator and reason are what was typed into ztax-admin; NULL on a sign-in.
  operator    text        NULL,
  reason      text        NULL,
  recorded_at timestamptz NOT NULL
);

CREATE INDEX staff_event_by_user ON ztax.staff_event (username, recorded_at DESC);

GRANT UPDATE (status, password_verifier) ON ztax.staff_user TO ztax_app;

ALTER TABLE ztax.staff_user ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_only ON ztax.staff_user
  USING (current_setting('ztax.scope', true) = 'staff')
  WITH CHECK (current_setting('ztax.scope', true) = 'staff');

ALTER TABLE ztax.staff_event ENABLE ROW LEVEL SECURITY;
CREATE POLICY staff_only ON ztax.staff_event
  USING (current_setting('ztax.scope', true) = 'staff')
  WITH CHECK (current_setting('ztax.scope', true) = 'staff');
