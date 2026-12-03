-- Local development only. See 000004's header: production is forward-only.
-- Fails while any payment mandate is recorded, which is the point: the
-- narrower vocabulary cannot describe it.
ALTER TABLE ztax.customer_authorization DROP CONSTRAINT IF EXISTS customer_authorization_payment_mandate_only_pays;

ALTER TABLE ztax.customer_authorization DROP CONSTRAINT IF EXISTS customer_authorization_permissions_present;
ALTER TABLE ztax.customer_authorization ADD CONSTRAINT customer_authorization_permissions_present CHECK (cardinality(permissions) >= 1
  AND permissions <@ ARRAY['READ_INFO', 'PREPARE', 'SUBMIT', 'RECEIVE_NOTICE', 'REPRESENT', 'SIGN']::text[]);

ALTER TABLE ztax.customer_authorization DROP CONSTRAINT IF EXISTS customer_authorization_type_known;
ALTER TABLE ztax.customer_authorization ADD CONSTRAINT customer_authorization_type_known CHECK (auth_type IN ('CONTRACT',
  'DECLARATION', 'POA', 'TAX_INFORMATION', 'PORTAL_DELEGATION', 'FILING_MANDATE'));

COMMENT ON TABLE ztax.customer_authorization IS
  'A customer grant of authority to one authority. Immutable; its state is its event history.';
