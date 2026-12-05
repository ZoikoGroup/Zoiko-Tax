package app_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/idempotency"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
)

// ZTAX-EXC-2026-0017: a claim stranded by a crash is recovered by lease, a
// holder whose claim was taken over cannot settle it, and a key is bound to
// the seller it was claimed for.

func guardCall(seller, body string, exec func(context.Context) (app.Response, error)) app.Call {
	return app.Call{
		Key:       idempotency.Key{TenantID: tenantID, Endpoint: "test", Value: "k-1"},
		Digest:    canonical.SumBytes([]byte(body)),
		Retention: time.Hour,
		Seller:    seller,
		Execute:   exec,
		RenderFailure: func(err error) app.Response {
			return app.Response{Status: 400, Body: []byte(errs.ReasonOf(err))}
		},
	}
}

func respond(body string) func(context.Context) (app.Response, error) {
	return func(context.Context) (app.Response, error) { return app.Response{Status: 201, Body: []byte(body)}, nil }
}

// A crash between the claim and the effect's commit is the claim with no
// effect. The retry is refused while the lease runs and executes once it has
// lapsed, rather than for the life of the key.
func TestCommitCrashedClaimIsRecoveredAfterItsLease(t *testing.T) {
	// The first attempt's claim, captured while it executes: exactly what a
	// process that died at that instant would leave in the table.
	first := newHarness(t)
	entered, release := make(chan struct{}), make(chan struct{})
	in := commitInput(t, "k-1", "100.00")
	render := in.Render
	in.Render = func(d evidence.Decision) ([]byte, error) {
		close(entered)
		<-release
		return render(d)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = first.svc.Commit(as(security.RoleOperator), in)
	}()
	<-entered
	var stranded idempotency.Record
	for _, rec := range first.idem.rows {
		stranded = rec
	}
	close(release)
	wg.Wait()
	if stranded.State != idempotency.StatePending || stranded.ClaimToken == "" {
		t.Fatalf("captured claim: %+v", stranded)
	}

	// A cell in which that process crashed: the claim, and no decision.
	h := newHarness(t)
	h.idem.put(stranded)

	_, err := h.svc.Commit(as(security.RoleOperator), commitInput(t, "k-1", "100.00"))
	if errs.ReasonOf(err) != errs.ReasonRequestInProgress {
		t.Fatalf("a retry inside the lease: got %v, want REQUEST_IN_PROGRESS", err)
	}

	h.clock.Set(stranded.LeaseExpiresAt.Add(time.Second))
	settled, err := h.svc.Commit(as(security.RoleOperator), commitInput(t, "k-1", "100.00"))
	if err != nil || settled.Replayed || settled.Status != 201 {
		t.Fatalf("a retry after the lease: %+v, %v", settled, err)
	}
	again, err := h.svc.Commit(as(security.RoleOperator), commitInput(t, "k-1", "100.00"))
	if err != nil || !again.Replayed || string(again.Body) != string(settled.Body) {
		t.Fatalf("the retry after recovery did not replay: %+v, %v", again, err)
	}
	if h.rows() != 1 {
		t.Fatalf("recovery executed %d times, want once", h.rows())
	}
}

// A different body cannot reclaim a stale claim: reuse is reported first.
func TestStaleClaimIsNotReclaimedByADifferentBody(t *testing.T) {
	repo, clk := newMemIdempotency(), &settableClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	g := app.NewIdempotency(repo, noTx{}, clk)
	blocked := make(chan struct{})
	go func() {
		_, _ = g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "one", func(context.Context) (app.Response, error) {
			close(blocked)
			select {}
		}))
	}()
	<-blocked
	clk.Advance(idempotency.DefaultClaimLease + time.Second)
	_, err := g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "two", respond("two")))
	if errs.ReasonOf(err) != errs.ReasonIdempotencyKeyReuse {
		t.Fatalf("got %v, want IDEMPOTENCY_KEY_REUSE", err)
	}
}

// A holder that was only slow, and whose claim was taken over, neither
// settles nor releases the claim that replaced it: its effect must roll back.
func TestTakenOverHolderCannotSettleOrRelease(t *testing.T) {
	repo, clk := newMemIdempotency(), &settableClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	g := app.NewIdempotency(repo, noTx{}, clk)

	entered, release := make(chan struct{}), make(chan struct{})
	var slowErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, slowErr = g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "same", func(context.Context) (app.Response, error) {
			close(entered)
			<-release
			return app.Response{Status: 201, Body: []byte("slow")}, nil
		}))
	}()
	<-entered

	clk.Advance(idempotency.DefaultClaimLease + time.Second)
	fast, err := g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "same", respond("fast")))
	if err != nil || string(fast.Body) != "fast" {
		t.Fatalf("the retry after the lease: %+v, %v", fast, err)
	}

	close(release)
	wg.Wait()
	if !errs.IsCategory(slowErr, errs.CategoryUnavailable) {
		t.Fatalf("the taken-over holder: got %v, want UNAVAILABLE so its transaction rolls back", slowErr)
	}
	replay, err := g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "same", respond("third")))
	if err != nil || !replay.Replayed || string(replay.Body) != "fast" {
		t.Fatalf("the record is not the new holder's: %+v, %v", replay, err)
	}
}

// The same key and the same body for another seller is a reuse of the key,
// never a second execution and never a replay of the first seller's answer.
func TestKeyIsBoundToItsSeller(t *testing.T) {
	repo, clk := newMemIdempotency(), &settableClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	g := app.NewIdempotency(repo, noTx{}, clk)
	runs := 0
	exec := func(context.Context) (app.Response, error) {
		runs++
		return app.Response{Status: 201, Body: []byte("a")}, nil
	}
	if _, err := g.Do(as(security.RoleOperator), guardCall("legal-entity:a", "same", exec)); err != nil {
		t.Fatal(err)
	}
	_, err := g.Do(as(security.RoleOperator), guardCall("legal-entity:b", "same", exec))
	if errs.ReasonOf(err) != errs.ReasonIdempotencyKeyReuse {
		t.Fatalf("another seller under the key: got %v, want IDEMPOTENCY_KEY_REUSE", err)
	}
	if runs != 1 {
		t.Fatalf("executed %d times, want once", runs)
	}
}

// A transient failure releases only its own claim.
func TestReleaseNamesItsOwnClaim(t *testing.T) {
	repo := newMemIdempotency()
	key := idempotency.Key{TenantID: tenantID, Endpoint: "test", Value: "k-1"}
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	rec, err := idempotency.NewPending(key, canonical.SumBytes([]byte("x")), now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	held := rec.Claimed("s", "11111111-1111-4111-8111-111111111111", now, time.Minute)
	repo.put(held)
	other := rec.Claimed("s", "22222222-2222-4222-8222-222222222222", now, time.Minute)
	if err := repo.Release(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if repo.count() != 1 {
		t.Fatal("a release under another token deleted the claim")
	}
}
