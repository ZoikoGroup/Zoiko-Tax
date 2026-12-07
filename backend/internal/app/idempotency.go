package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/idempotency"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// Idempotency runs a mutating request at most once per key (ADR-0013).
//
// It is shared by every endpoint §2.1 makes idempotent — commit today, adjust,
// refund and batches when they land — so the four outcomes of §2.4 are decided
// in one place rather than re-derived per handler.
//
// The sequence, and why each step is where it is:
//
//  1. A PENDING record is inserted and committed on its own. A concurrent
//     duplicate's insert then fails on the primary key and it is told the
//     request is in progress (§2.5); it never waits on, or races, the first.
//  2. The domain effect and the record's completion commit in one
//     transaction (§2.6). There is no instant at which a decision exists with
//     no binding to the key that created it.
//  3. A deterministic failure is completed FAILED and replayed; a transient
//     one releases the key so a retry is a genuine attempt (§2.7).
//  4. The claim is leased and fenced (ZTAX-EXC-2026-0017). A process that
//     crashes between steps 1 and 2 leaves a PENDING record and no effect;
//     once its lease lapses, the next identical request takes the claim over
//     under a new token instead of being refused until the record expires.
//     Completion and release name the token, so the old holder, if it was
//     only slow, cannot settle or delete the claim that replaced it.
//  5. The claim is bound to the seller the request acts for, so a key reused
//     for another seller is refused whatever its body.
type Idempotency struct {
	repo  port.IdempotencyRepository
	tx    port.TxManager
	clock clock.Clock
	lease time.Duration
	token func() (string, error)
}

// NewIdempotency wires the guard.
func NewIdempotency(repo port.IdempotencyRepository, tx port.TxManager, clk clock.Clock) *Idempotency {
	return &Idempotency{repo: repo, tx: tx, clock: clk, lease: idempotency.DefaultClaimLease, token: randomToken}
}

// WithLease sets how long a PENDING claim is held before a retry may take it
// over. It must exceed the longest a request may run.
func (g *Idempotency) WithLease(d time.Duration) *Idempotency {
	if d > 0 {
		g.lease = d
	}
	return g
}

// randomToken is a claim's fencing token. It is random rather than drawn from
// the request, because two attempts at the same request must hold different
// tokens.
func randomToken() (string, error) {
	u, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// Response is what a request answered, as the bytes a retry is given.
type Response struct {
	Status int
	Body   []byte
	// ResultRef names what the request created, where it created something
	// (§2.8).
	ResultRef *id.DecisionID
}

// Settled is a response and whether it was replayed rather than produced now.
type Settled struct {
	Response
	Replayed bool
}

// Call is one idempotent request.
type Call struct {
	Key       idempotency.Key
	Digest    canonical.Digest
	Retention time.Duration
	// Seller is the seller scope the request acts for (sellerScope). It is
	// bound to the key when claimed, and a retry under another seller is
	// refused as a reuse of the key.
	Seller string
	// Execute applies the effect inside the transaction that settles the
	// record, and returns the response. Everything it writes through the
	// context's transaction commits with the record or not at all.
	Execute func(ctx context.Context) (Response, error)
	// RenderFailure renders a deterministic failure as the response that is
	// recorded and replayed. It is the transport's, because the bytes a retry
	// receives must be the bytes the first caller received.
	RenderFailure func(error) Response
}

// Do runs the call.
//
// A nil error means a response exists — produced now or replayed — and the
// caller writes it as given. An error means nothing was executed and nothing
// was recorded: the key was reused, is in progress, or the attempt failed
// transiently.
func (g *Idempotency) Do(ctx context.Context, c Call) (Settled, error) {
	pending, err := idempotency.NewPending(c.Key, c.Digest, g.clock.Now(), c.Retention)
	if err != nil {
		return Settled{}, err
	}
	token, err := g.token()
	if err != nil {
		return Settled{}, internal(err, "The request could not be claimed.")
	}
	pending = pending.Claimed(c.Seller, token, g.clock.Now(), g.lease)
	existing, err := g.claim(ctx, pending)
	if err != nil {
		return Settled{}, err
	}
	if existing != nil {
		return Settled{Replayed: true, Response: Response{
			Status: existing.ResponseStatus, Body: existing.ResponseBody, ResultRef: existing.ResultRef,
		}}, nil
	}

	resp, err := g.execute(ctx, pending, c.Execute)
	if err == nil {
		return Settled{Response: resp}, nil
	}
	if !recordable(err) {
		// A released key is the whole point of a transient failure, so a
		// failure to release is reported with it: the client's retry will be
		// told the request is in progress until the claim's lease lapses.
		if rerr := g.repo.Release(ctx, pending); rerr != nil {
			return Settled{}, errors.Join(err, rerr)
		}
		return Settled{}, err
	}

	failure := c.RenderFailure(err)
	if serr := g.settle(ctx, pending.Complete(failure.Status, failure.Body, nil, g.clock.Now())); serr != nil {
		if rerr := g.repo.Release(ctx, pending); rerr != nil {
			return Settled{}, errors.Join(err, serr, rerr)
		}
		return Settled{}, err
	}
	return Settled{Response: failure}, nil
}

// claim inserts the PENDING record, or classifies the one already there.
// It returns a settled record to replay, nil to proceed, or the refusal.
func (g *Idempotency) claim(ctx context.Context, pending idempotency.Record) (*idempotency.Record, error) {
	// Three times at most: once for the key as it stands, once more if the
	// record found was expired, or vanished between the insert and the read
	// because a transient failure released it, and once more if a stale claim
	// was reclaimed by a concurrent retry first.
	for range 3 {
		inserted, err := g.repo.Insert(ctx, pending)
		if err != nil {
			return nil, err
		}
		if inserted {
			return nil, nil
		}
		existing, err := g.repo.Get(ctx, pending.Key)
		if errs.IsCategory(err, errs.CategoryNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !existing.ExpiresAt.After(g.clock.Now()) {
			if _, err := g.repo.Expire(ctx, pending.Key, g.clock.Now()); err != nil {
				return nil, err
			}
			continue
		}
		disposition, err := idempotency.DecideFor(&existing, pending, g.clock.Now())
		switch disposition {
		case idempotency.Replay:
			return &existing, nil
		case idempotency.Reclaim:
			taken, err := g.repo.Reclaim(ctx, existing, pending, g.clock.Now())
			if err != nil {
				return nil, err
			}
			if taken {
				return nil, nil
			}
			// Someone settled, released or reclaimed it first; look again.
			continue
		}
		return nil, err
	}
	return nil, errs.New(errs.CategoryConflict, errs.ReasonRequestInProgress,
		"A request with this idempotency key is still being processed. The request was not applied. Retry after the interval given in Retry-After.")
}

// execute runs the effect and settles the record in one transaction.
func (g *Idempotency) execute(ctx context.Context, pending idempotency.Record, fn func(context.Context) (Response, error)) (Response, error) {
	tx, txCtx, err := g.tx.Begin(ctx)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = tx.Rollback(txCtx) }()

	resp, err := fn(txCtx)
	if err != nil {
		return Response{}, err
	}
	if err := g.repo.Complete(txCtx, pending.Complete(resp.Status, resp.Body, resp.ResultRef, g.clock.Now())); err != nil {
		return Response{}, err
	}
	if err := tx.Commit(txCtx); err != nil {
		return Response{}, err
	}
	return resp, nil
}

// settle records a deterministic failure in a transaction of its own; the
// effect's transaction has already rolled back.
func (g *Idempotency) settle(ctx context.Context, rec idempotency.Record) error {
	tx, txCtx, err := g.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(txCtx) }()
	if err := g.repo.Complete(txCtx, rec); err != nil {
		return err
	}
	return tx.Commit(txCtx)
}

// recordable reports whether a failure is deterministic — the same request
// would fail the same way — and so is recorded FAILED and replayed (§2.7).
//
// It is narrower than "not transient". A defect is not recorded: a 500 replayed
// for the life of the key would make a bug that has since been fixed
// permanently unfixable for every client that met it. Neither is a policy
// refusal, which depends on who is asking rather than on what was asked.
func recordable(err error) bool {
	switch errs.CategoryOf(err) {
	case errs.CategoryValidation, errs.CategoryNotFound, errs.CategoryConflict, errs.CategoryUnsupported:
		return true
	}
	return false
}
