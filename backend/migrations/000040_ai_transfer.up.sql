-- The durable record of every crossing of the AI Gateway boundary (ADR-0006 §2.7).
--
-- Until now the Go side logged each crossing to the process log and nothing
-- else (gateway.SlogRecorder). The Client refuses to return an output whose
-- crossing it could not record, but a log write cannot fail, so that rule never
-- had anything to enforce. This table is what it enforces: one row per
-- crossing, attempted or completed, written before the caller gets an answer.
--
-- A row says that a crossing happened and under what governance. It holds no
-- input, no prompt, no model output and no subject reference: the content is
-- fetched through an audited path when it is genuinely needed, and the Python
-- Gateway's own evidence record holds hashes of it. invocation_id is the
-- Gateway's ai_invocation_id (the ztax-invocation-id trailer), which is how this
-- row and the Gateway's record are put side by side. It is NULL where the Go
-- side was not given one: every call that did not complete, today.
--
-- The text columns the Gateway fills in (the model, provider and prompt
-- profiles, the train version) are empty on a refusal before the call, and the
-- reason is empty on a completed call. They are NOT NULL DEFAULT '' rather than
-- NULL, as the Go record carries them: an empty string means "not known at that
-- point", and one representation is one fewer thing to get wrong.
--
-- Deliberately few CHECKs. This is an audit record of a call that may itself
-- have been refused for being malformed, so a constraint on what the call
-- carried could make the record of a refusal fail, and a refusal that cannot be
-- recorded is a refusal the audit never sees. Only the outcome, which the code
-- sets and does not take from a caller, is constrained.
--
-- Insert-only, as cross_cell_transfer is, and for the same reason: evidence
-- that can be amended after the fact is not evidence.
CREATE TABLE ztax.ai_transfer (
  tenant_id        uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  transfer_id      uuid        NOT NULL,
  kind             text        NOT NULL,
  use_case         text        NOT NULL,
  region           text        NOT NULL,
  -- The highest PRIV-001 class present, and every class present.
  data_class       text        NOT NULL,
  data_classes     text[]      NOT NULL,
  risk_tier        text        NOT NULL,
  authority        text        NOT NULL,
  model_profile    text        NOT NULL DEFAULT '',
  provider_profile text        NOT NULL DEFAULT '',
  prompt_profile   text        NOT NULL DEFAULT '',
  ai_train_version text        NOT NULL DEFAULT '',
  outcome          text        NOT NULL,
  reason           text        NOT NULL DEFAULT '',
  invocation_id    text        NULL,
  recorded_at      timestamptz NOT NULL,

  PRIMARY KEY (tenant_id, transfer_id),
  CONSTRAINT ai_transfer_outcome_known CHECK (outcome IN ('COMPLETED', 'REFUSED', 'FAILED', 'DISCARDED')),
  CONSTRAINT ai_transfer_invocation_id_length CHECK (invocation_id IS NULL OR length(invocation_id) BETWEEN 1 AND 64)
);

CREATE INDEX ai_transfer_by_time
  ON ztax.ai_transfer (tenant_id, recorded_at DESC, transfer_id DESC);

CREATE INDEX ai_transfer_by_invocation
  ON ztax.ai_transfer (invocation_id)
  WHERE invocation_id IS NOT NULL;

-- Insert and select only, stated rather than implied (see 000008).
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.ai_transfer FROM ztax_app;

-- Row-level security: the second wall, as 000019 sets for every tenant table.
ALTER TABLE ztax.ai_transfer ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.ai_transfer
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

COMMENT ON TABLE ztax.ai_transfer IS
  'Evidence of every crossing of the AI Gateway boundary, attempted or completed (ADR-0006 §2.7). Insert-only; written before the caller is answered, and a completed call whose row cannot be written is not returned.';
