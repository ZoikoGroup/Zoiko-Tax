-- Local development only. See 000004's header: production is forward-only.
ALTER TABLE ztax.idempotency_record
  DROP CONSTRAINT IF EXISTS idempotency_pending_is_leased,
  DROP COLUMN IF EXISTS lease_expires_at,
  DROP COLUMN IF EXISTS claim_token,
  DROP COLUMN IF EXISTS seller_scope;
