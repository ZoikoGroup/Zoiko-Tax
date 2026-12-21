-- Decision explanations, and the templates they are filled from
-- (ZTAX-PRD-REQ-0037; ZTAX-AI-REQ-0056, -0057; ZTAX-DOM-REQ-0045).
--
-- A committed decision is explained after the fact, by a person's request or
-- by the cell's background explainer, never on the commit path. The model is
-- sent the decision's P0 labels and the names of the placeholders it may
-- write, never a figure. Two decisions with the same labels and placeholder
-- names send the model the same request but for the decision id, so one
-- checked answer serves both: it is held here once per tenant and shape, and
-- every later decision of that shape is explained without a model call.
--
-- Nothing here holds a figure. A template is the model's text with its
-- placeholders unfilled; the figures are filled in from the decision's own
-- sealed result each time it is read, and the text is checked again against
-- that decision first. Kept apart from tax_decision: an explanation is
-- advisory and never part of the decision or its evidence.
--
-- A template is found only under the prompt that wrote it: the shape digest
-- covers prompt_key (the AI train and a fingerprint of the prompt's id,
-- version and text), so a changed prompt writes new templates
-- (ZTAX-AIGOV-REQ-0023).
--
-- Append-only. A template is written once per tenant, use case and shape; an
-- attempt to explain a decision is never edited, and a retry is a new attempt.

CREATE TABLE ztax.explanation_template (
  tenant_id          uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  use_case           text        NOT NULL,
  shape_digest       text        NOT NULL,
  bundle_id          text        NOT NULL,
  template_text      text        NOT NULL,
  validator_version  text        NOT NULL,
  model_profile      text        NOT NULL,
  provider_profile   text        NOT NULL,
  prompt_profile     text        NOT NULL,
  prompt_key         text        NOT NULL,
  region             text        NOT NULL,
  data_class         text        NOT NULL,
  risk_tier          text        NOT NULL,
  authority_outcome  text        NOT NULL,
  ai_train_version   text        NOT NULL,
  source_decision_id uuid        NOT NULL,
  recorded_at        timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, use_case, shape_digest),
  FOREIGN KEY (tenant_id, source_decision_id) REFERENCES ztax.tax_decision (tenant_id, decision_id),
  CONSTRAINT explanation_template_shape_digest_shape CHECK (shape_digest LIKE 'zt1:%'),
  CONSTRAINT explanation_template_text_length CHECK (length(template_text) BETWEEN 1 AND 8000)
);

CREATE TABLE ztax.decision_explanation (
  tenant_id     uuid        NOT NULL REFERENCES ztax.tenant (tenant_id),
  decision_id   uuid        NOT NULL,
  attempt       integer     NOT NULL,
  use_case      text        NOT NULL,
  status        text        NOT NULL,
  review_reason text        NULL,
  source        text        NOT NULL,
  shape_digest  text        NULL,
  request_shape text        NULL,
  recorded_at   timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, decision_id, attempt),
  FOREIGN KEY (tenant_id, decision_id) REFERENCES ztax.tax_decision (tenant_id, decision_id),
  FOREIGN KEY (tenant_id, use_case, shape_digest) REFERENCES ztax.explanation_template (tenant_id, use_case, shape_digest),
  CONSTRAINT decision_explanation_attempt_positive CHECK (attempt >= 1),
  CONSTRAINT decision_explanation_status_known CHECK (status IN ('ANSWERED', 'ABSTAINED', 'REVIEW_REQUIRED')),
  CONSTRAINT decision_explanation_source_known CHECK (source IN ('MODEL', 'TEMPLATE', 'NONE')),
  CONSTRAINT decision_explanation_answered_has_template CHECK ((status = 'ANSWERED') = (shape_digest IS NOT NULL)),
  CONSTRAINT decision_explanation_answered_has_no_reason CHECK ((status = 'ANSWERED') = (review_reason IS NULL))
);

-- The model's unusable answers by request shape: the background explainer
-- stops paying for a shape the model keeps answering unusably under one prompt.
CREATE INDEX decision_explanation_unanswered
  ON ztax.decision_explanation (tenant_id, use_case, request_shape)
  WHERE source = 'MODEL' AND status <> 'ANSWERED';

REVOKE UPDATE, DELETE, TRUNCATE ON ztax.explanation_template FROM ztax_app;
REVOKE UPDATE, DELETE, TRUNCATE ON ztax.decision_explanation FROM ztax_app;

ALTER TABLE ztax.explanation_template ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.explanation_template
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

ALTER TABLE ztax.decision_explanation ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ztax.decision_explanation
  USING (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid)
  WITH CHECK (current_setting('ztax.scope', true) = 'cell'
         OR tenant_id = NULLIF(current_setting('ztax.tenant_id', true), '')::uuid);

COMMENT ON TABLE ztax.explanation_template IS
  'A checked model explanation of one decision rule shape, with its placeholders unfilled. Holds no figure. Append-only.';
COMMENT ON TABLE ztax.decision_explanation IS
  'Each attempt to explain a committed decision: its status and the template an answer is filled from. Advisory; apart from the decision. Append-only.';
