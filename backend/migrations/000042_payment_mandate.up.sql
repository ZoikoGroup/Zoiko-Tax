-- Payment mandates (ZTAX-REM-REQ-0001; ZTAX-EXC-2026-0018).
--
-- A payment is submitted only on the customer's PAYMENT_MANDATE: a customer
-- authorization, recorded like any other grant, from one legal entity to one
-- payee authority, naming the operating modes it covers. PAY_INSTRUCT covers
-- the modes in which ZoikoTax prepares an instruction that the customer, its
-- bank, treasury platform or local partner executes; PAY_DIRECT_DEBIT and
-- PAY_MANAGED_ORCHESTRATION are each granted explicitly, because in those
-- modes money moves on an initiative other than the customer's own release.
--
-- No new table. The mandate is a customer_authorization, immutable, with its
-- grant, revocation and supersession history in customer_authorization_event,
-- read by the remittance service at submission. What changes is the
-- vocabulary the table accepts, and the rule that payment permissions are
-- granted only by a payment mandate and a payment mandate grants nothing
-- else: filing authority and payment authority are separate grants.
--
-- The grants on these tables (insert and select only) are unchanged.

ALTER TABLE ztax.customer_authorization DROP CONSTRAINT customer_authorization_type_known;
ALTER TABLE ztax.customer_authorization ADD CONSTRAINT customer_authorization_type_known CHECK (auth_type IN ('CONTRACT',
  'DECLARATION', 'POA', 'TAX_INFORMATION', 'PORTAL_DELEGATION', 'FILING_MANDATE', 'PAYMENT_MANDATE'));

ALTER TABLE ztax.customer_authorization DROP CONSTRAINT customer_authorization_permissions_present;
ALTER TABLE ztax.customer_authorization ADD CONSTRAINT customer_authorization_permissions_present CHECK (cardinality(permissions) >= 1
  AND permissions <@ ARRAY['READ_INFO', 'PREPARE', 'SUBMIT', 'RECEIVE_NOTICE', 'REPRESENT', 'SIGN',
    'PAY_INSTRUCT', 'PAY_DIRECT_DEBIT', 'PAY_MANAGED_ORCHESTRATION']::text[]);

ALTER TABLE ztax.customer_authorization ADD CONSTRAINT customer_authorization_payment_mandate_only_pays CHECK (
  (auth_type = 'PAYMENT_MANDATE') = (permissions && ARRAY['PAY_INSTRUCT', 'PAY_DIRECT_DEBIT', 'PAY_MANAGED_ORCHESTRATION']::text[])
  AND (auth_type <> 'PAYMENT_MANDATE'
       OR permissions <@ ARRAY['PAY_INSTRUCT', 'PAY_DIRECT_DEBIT', 'PAY_MANAGED_ORCHESTRATION']::text[]));

COMMENT ON TABLE ztax.customer_authorization IS
  'A customer grant of authority to one authority: to file, represent or, as a PAYMENT_MANDATE, to instruct payment. Immutable; its state is its event history.';
