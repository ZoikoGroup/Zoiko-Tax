package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/idempotency"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// ---------------------------------------------------------------------------
// idempotency_record — ADR-0013
// ---------------------------------------------------------------------------
//
// This is the one table on the fiscal path the application may UPDATE and
// DELETE (000004's grant), and every statement that does so names the state it
// expects. A Complete that finds the record already settled, or a Release that
// finds it settled, changes nothing — so a settled record, once written, is as
// immutable here as a decision is by grant.

const (
	// ON CONFLICT DO NOTHING rather than catching 23505: the primary key
	// refusing the insert is the expected answer for every retry, and an
	// expected answer is not an error to classify.
	sqlIdempotencyInsert = `
		INSERT INTO ztax.idempotency_record (
			tenant_id, endpoint, idempotency_key, request_digest, state, created_at, expires_at,
			seller_scope, claim_token, lease_expires_at)
		VALUES ($1, $2, $3, $4, 'PENDING', $5, $6, $7, $8, $9)
		ON CONFLICT (tenant_id, endpoint, idempotency_key) DO NOTHING`

	sqlIdempotencyGet = `
		SELECT request_digest, state, response_status, response_body, response_digest, result_ref,
		       created_at, completed_at, expires_at, seller_scope, claim_token, lease_expires_at
		FROM   ztax.idempotency_record
		WHERE  tenant_id = $1 AND endpoint = $2 AND idempotency_key = $3`

	sqlIdempotencyComplete = `
		UPDATE ztax.idempotency_record
		SET    state = $4, response_status = $5, response_body = $6, response_digest = $7,
		       result_ref = $8, completed_at = $9
		WHERE  tenant_id = $1 AND endpoint = $2 AND idempotency_key = $3 AND state = 'PENDING'
		  AND  claim_token = $10`

	sqlIdempotencyRelease = `
		DELETE FROM ztax.idempotency_record
		WHERE  tenant_id = $1 AND endpoint = $2 AND idempotency_key = $3 AND state = 'PENDING'
		  AND  claim_token = $4`

	// A takeover names the token it found and requires the lease to have
	// lapsed, so of two concurrent retries reclaiming one stale claim exactly
	// one moves it.
	sqlIdempotencyReclaim = `
		UPDATE ztax.idempotency_record
		SET    claim_token = $5, lease_expires_at = $6, seller_scope = $7
		WHERE  tenant_id = $1 AND endpoint = $2 AND idempotency_key = $3 AND state = 'PENDING'
		  AND  claim_token = $4 AND lease_expires_at <= $8`

	sqlIdempotencyExpire = `
		DELETE FROM ztax.idempotency_record
		WHERE  tenant_id = $1 AND endpoint = $2 AND idempotency_key = $3 AND expires_at <= $4`
)

// IdempotencyRepo implements port.IdempotencyRepository.
type IdempotencyRepo struct{ s *Store }

// Idempotency returns the idempotency repository.
func (s *Store) Idempotency() *IdempotencyRepo { return &IdempotencyRepo{s: s} }

var _ port.IdempotencyRepository = (*IdempotencyRepo)(nil)

// scope checks the key's tenant against the one in the context.
func scope(ctx context.Context, key idempotency.Key) (id.TenantID, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return id.TenantID{}, err
	}
	if key.TenantID != tenant {
		return id.TenantID{}, errs.New(errs.CategoryPolicy, errs.ReasonTenantMismatch,
			"The idempotency key belongs to a tenant outside the caller's scope.")
	}
	return tenant, nil
}

// Insert writes a PENDING record, reporting false when one already exists.
func (r *IdempotencyRepo) Insert(ctx context.Context, rec idempotency.Record) (bool, error) {
	tenant, err := scope(ctx, rec.Key)
	if err != nil {
		return false, err
	}
	if rec.State != idempotency.StatePending {
		return false, errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"An idempotency record is inserted PENDING and settled afterwards.")
	}
	token, err := claimToken(rec)
	if err != nil {
		return false, err
	}
	if rec.LeaseExpiresAt.IsZero() {
		return false, errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"An idempotency record is inserted with a claim lease.")
	}
	tag, err := r.s.db(ctx).Exec(ctx, sqlIdempotencyInsert,
		tenant.UUID(), rec.Key.Endpoint, rec.Key.Value, rec.RequestDigest.String(), rec.CreatedAt, rec.ExpiresAt,
		rec.Seller, token, rec.LeaseExpiresAt)
	if err != nil {
		return false, mapError(err, "insert idempotency record")
	}
	return tag.RowsAffected() == 1, nil
}

// Get reads a record, verifying a settled body against its digest.
func (r *IdempotencyRepo) Get(ctx context.Context, key idempotency.Key) (idempotency.Record, error) {
	tenant, err := scope(ctx, key)
	if err != nil {
		return idempotency.Record{}, err
	}
	var (
		requestDigest, state string
		status               *int32
		body                 []byte
		bodyDigest           *string
		resultRef            *uuid.UUID
		seller               *string
		token                *uuid.UUID
		lease                *time.Time
		rec                  = idempotency.Record{Key: key}
	)
	err = r.s.db(ctx).QueryRow(ctx, sqlIdempotencyGet, tenant.UUID(), key.Endpoint, key.Value).Scan(
		&requestDigest, &state, &status, &body, &bodyDigest, &resultRef,
		&rec.CreatedAt, &rec.CompletedAt, &rec.ExpiresAt, &seller, &token, &lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return idempotency.Record{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound,
			"No idempotency record exists for that key.")
	}
	if err != nil {
		return idempotency.Record{}, mapError(err, "read idempotency record")
	}

	if rec.RequestDigest, err = parseStoredDigest(requestDigest, "request_digest"); err != nil {
		return idempotency.Record{}, err
	}
	rec.State = idempotency.State(state)
	rec.CreatedAt, rec.ExpiresAt = rec.CreatedAt.UTC(), rec.ExpiresAt.UTC()
	if rec.CompletedAt != nil {
		at := rec.CompletedAt.UTC()
		rec.CompletedAt = &at
	}
	if resultRef != nil {
		ref := id.NewDecisionID(*resultRef)
		rec.ResultRef = &ref
	}
	if seller == nil {
		rec.SellerUnbound = true
	} else {
		rec.Seller = *seller
	}
	if token != nil {
		rec.ClaimToken = token.String()
	}
	if lease != nil {
		rec.LeaseExpiresAt = lease.UTC()
	}

	if rec.Settled() {
		if status == nil || bodyDigest == nil {
			return idempotency.Record{}, errs.New(errs.CategoryInternal, errs.ReasonEvidenceIntegrity,
				"A settled idempotency record carries no response to replay.")
		}
		want, err := parseStoredDigest(*bodyDigest, "response_digest")
		if err != nil {
			return idempotency.Record{}, err
		}
		// The replay is verbatim, so the bytes are checked before anyone is
		// handed them. A body that no longer matches its digest is not a
		// response; it is an integrity incident.
		if !canonical.SumBytes(body).Equal(want) {
			return idempotency.Record{}, errs.New(errs.CategoryInternal, errs.ReasonEvidenceIntegrity,
				"A stored idempotent response no longer matches its digest.")
		}
		rec.ResponseStatus = int(*status)
		rec.ResponseBody = body
	}
	return rec, nil
}

// Complete settles a PENDING record.
func (r *IdempotencyRepo) Complete(ctx context.Context, rec idempotency.Record) error {
	tenant, err := scope(ctx, rec.Key)
	if err != nil {
		return err
	}
	if !rec.Settled() || rec.CompletedAt == nil || rec.ResponseBody == nil {
		return errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"An idempotency record is completed with a settled state, a response and a completion time.")
	}
	if rec.ResponseStatus < 100 || rec.ResponseStatus > 599 {
		return errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"An idempotency record is completed with an HTTP status.")
	}
	var ref *uuid.UUID
	if rec.ResultRef != nil {
		u := rec.ResultRef.UUID()
		ref = &u
	}
	token, err := claimToken(rec)
	if err != nil {
		return err
	}
	status := int32(rec.ResponseStatus) // #nosec G115 -- bounded to 100..599 above
	tag, err := r.s.db(ctx).Exec(ctx, sqlIdempotencyComplete,
		tenant.UUID(), rec.Key.Endpoint, rec.Key.Value,
		string(rec.State), status, rec.ResponseBody, canonical.SumBytes(rec.ResponseBody).String(),
		ref, *rec.CompletedAt, token)
	if err != nil {
		return mapError(err, "complete idempotency record")
	}
	if tag.RowsAffected() != 1 {
		// The record was not PENDING under this claim's token: its lease
		// lapsed and an identical retry took it over, which settles it in its
		// own transaction. This attempt's effect must not commit, and its
		// client may retry, which replays whatever the new holder settled.
		return lostClaim()
	}
	return nil
}

// Release deletes a PENDING record held under rec's claim token.
func (r *IdempotencyRepo) Release(ctx context.Context, rec idempotency.Record) error {
	tenant, err := scope(ctx, rec.Key)
	if err != nil {
		return err
	}
	token, err := claimToken(rec)
	if err != nil {
		return err
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlIdempotencyRelease, tenant.UUID(), rec.Key.Endpoint, rec.Key.Value, token)
	return mapError(err, "release idempotency record")
}

// Reclaim takes over a PENDING claim whose lease lapsed at or before now.
func (r *IdempotencyRepo) Reclaim(ctx context.Context, stale, fresh idempotency.Record, now time.Time) (bool, error) {
	tenant, err := scope(ctx, fresh.Key)
	if err != nil {
		return false, err
	}
	if stale.Key != fresh.Key {
		return false, errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"A claim is reclaimed under its own key.")
	}
	old, err := claimToken(stale)
	if err != nil {
		return false, err
	}
	next, err := claimToken(fresh)
	if err != nil {
		return false, err
	}
	tag, err := r.s.db(ctx).Exec(ctx, sqlIdempotencyReclaim,
		tenant.UUID(), fresh.Key.Endpoint, fresh.Key.Value, old, next, fresh.LeaseExpiresAt, fresh.Seller, now)
	if err != nil {
		return false, mapError(err, "reclaim idempotency record")
	}
	return tag.RowsAffected() == 1, nil
}

// claimToken parses a record's fencing token.
func claimToken(rec idempotency.Record) (uuid.UUID, error) {
	u, err := uuid.Parse(rec.ClaimToken)
	if err != nil {
		return uuid.UUID{}, errs.New(errs.CategoryInternal, errs.ReasonInternal,
			"An idempotency claim carries no valid claim token.")
	}
	return u, nil
}

// lostClaim is the answer to a holder whose claim was taken over. It is
// transient: nothing was applied, and a retry replays or proceeds.
func lostClaim() error {
	return errs.New(errs.CategoryUnavailable, errs.ReasonUnavailable,
		"This request's claim on its idempotency key lapsed and was taken over by a retry. The request was not applied. Retry it unchanged.")
}

// Expire deletes an expired record.
func (r *IdempotencyRepo) Expire(ctx context.Context, key idempotency.Key, now time.Time) (bool, error) {
	tenant, err := scope(ctx, key)
	if err != nil {
		return false, err
	}
	tag, err := r.s.db(ctx).Exec(ctx, sqlIdempotencyExpire, tenant.UUID(), key.Endpoint, key.Value, now)
	if err != nil {
		return false, mapError(err, "expire idempotency record")
	}
	return tag.RowsAffected() == 1, nil
}
