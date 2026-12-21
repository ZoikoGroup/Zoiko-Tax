-- Levy responsibility for an exempted levy (ZTAX-OBL-001).
--
-- A levy that a verified exemption certificate removes is still recorded
-- with its five-role decision: the charge is zero, but the exempt supply is
-- still reported by someone, and the certificate is evidence of that. The
-- engine marks such a levy EXEMPT. 000027 accepted only the three charging
-- treatments, so committing a document whose certificate really applied
-- failed on this constraint and surfaced as INVALID_VALUE with no field.

ALTER TABLE ztax.levy_responsibility DROP CONSTRAINT IF EXISTS levy_responsibility_treatment_known;
ALTER TABLE ztax.levy_responsibility ADD CONSTRAINT levy_responsibility_treatment_known CHECK (
  treatment IN ('CUSTOMER_CHARGE', 'PROVIDER_COST', 'REVERSE_CHARGE', 'EXEMPT'));
