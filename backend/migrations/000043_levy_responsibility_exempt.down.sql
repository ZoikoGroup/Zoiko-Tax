-- Local development only. See 000004's header: production is forward-only.
-- Fails while any EXEMPT responsibility is recorded, which is the point: the
-- narrower vocabulary cannot describe it.
ALTER TABLE ztax.levy_responsibility DROP CONSTRAINT IF EXISTS levy_responsibility_treatment_known;
ALTER TABLE ztax.levy_responsibility ADD CONSTRAINT levy_responsibility_treatment_known CHECK (
  treatment IN ('CUSTOMER_CHARGE', 'PROVIDER_COST', 'REVERSE_CHARGE'));
