//go:build integration

package app_test

import (
	"sync"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/idempotency"
)

// ZTAX-EXC-2026-0017 against PostgreSQL: a process that dies after its claim
// committed and before its effect did leaves a PENDING row and no decision.
// A panic inside the effect is that crash, faithfully: the effect's
// transaction rolls back on unwind and nothing releases the claim.
func crashCommit(t *testing.T, c *cell, key string) {
	t.Helper()
	in := commitInput(t, key, "100.00")
	in.Render = func(evidence.Decision) ([]byte, error) { panic("process killed") }
	func() {
		defer func() { _ = recover() }()
		_, _ = c.guarded().Commit(c.ctx, in)
	}()
}

func TestIntegrationCrashedCommitIsRecoveredOnceAfterItsLease(t *testing.T) {
	c := openCell(t)
	crashCommit(t, c, "k-crash")

	if _, err := c.guarded().Commit(c.ctx, commitInput(t, "k-crash", "100.00")); errs.ReasonOf(err) != errs.ReasonRequestInProgress {
		t.Fatalf("a retry inside the lease: got %v, want REQUEST_IN_PROGRESS", err)
	}
	history, err := c.store.Decisions().History(c.ctx, "INV-0001/1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 0 {
		t.Fatalf("the crashed attempt left %d decisions; its effect must have rolled back", len(history))
	}

	// Every retry after the lease races to reclaim; exactly one executes.
	c.clock.Advance(idempotency.DefaultClaimLease + time.Second)
	const callers = 8
	var (
		wg                       sync.WaitGroup
		mu                       sync.Mutex
		executed, replayed, busy int
		unexpected               []error
	)
	// One guarded service, built before the race: guarded() wires the service,
	// so calling it per goroutine would race on the wiring.
	svc := c.guarded()
	start := make(chan struct{})
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			settled, err := svc.Commit(c.ctx, commitInput(t, "k-crash", "100.00"))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && !settled.Replayed:
				executed++
			case err == nil:
				replayed++
			case errs.ReasonOf(err) == errs.ReasonRequestInProgress:
				busy++
			default:
				unexpected = append(unexpected, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(unexpected) > 0 {
		t.Fatalf("unexpected failures: %v", unexpected)
	}
	if executed != 1 {
		t.Fatalf("executed %d, replayed %d, in progress %d; exactly one may execute", executed, replayed, busy)
	}
	if history, err = c.store.Decisions().History(c.ctx, "INV-0001/1"); err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("recovery recorded %d decisions, want 1", len(history))
	}

	again, err := c.guarded().Commit(c.ctx, commitInput(t, "k-crash", "100.00"))
	if err != nil || !again.Replayed || *again.ResultRef != history[0].DecisionID {
		t.Fatalf("the retry after recovery did not replay the recovered decision: %+v, %v", again, err)
	}
}
