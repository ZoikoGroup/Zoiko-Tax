-- Idempotency: seller binding and claim leases (ZTAX-EXC-2026-0017;
-- ZTAX-INT-REQ-0001, ZTAX-DET-REQ-0027, -0028; ADR-0013).
--
-- Two defects in 000004's record:
--
--   1. The scope was (tenant_id, endpoint, idempotency_key); a seller was
--      covered only by the payload digest. seller_scope binds the claim to the
--      seller it was made for, and a retry for another seller is refused as a
--      reuse of the key. The primary key is deliberately unchanged: widening
--      it would let a retry whose seller resolved differently execute twice,
--      where binding fails closed.
--
--   2. A PENDING claim was committed before the effect ran and never swept,
--      so a process that crashed mid-request left the key answering
--      REQUEST_IN_PROGRESS until expires_at — ten years for a commit. A claim
--      now holds a lease and a fencing token: once lease_expires_at passes, an
--      identical retry takes the claim over under a new token, and completion
--      and release name the token so the old holder cannot settle or delete
--      the claim that replaced it. Taking over is safe because the effect and
--      the record's completion commit in one transaction: a crashed holder
--      left no effect.

ALTER TABLE ztax.idempotency_record
  ADD COLUMN seller_scope     text        NULL,
  ADD COLUMN claim_token      uuid        NULL,
  ADD COLUMN lease_expires_at timestamptz NULL;

-- Claims already PENDING get a token and a lease that has lapsed if they are
-- older than five minutes, so a key stranded before this migration is
-- recoverable by its next retry. Their seller stays NULL ("unbound"): there is
-- no record of whom they were made for, and the digest still covers the body.
UPDATE ztax.idempotency_record
SET    claim_token = gen_random_uuid(),
       lease_expires_at = created_at + interval '5 minutes'
WHERE  state = 'PENDING';

ALTER TABLE ztax.idempotency_record
  ADD CONSTRAINT idempotency_pending_is_leased CHECK (
    state <> 'PENDING' OR (claim_token IS NOT NULL AND lease_expires_at IS NOT NULL));
