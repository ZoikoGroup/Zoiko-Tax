//go:build integration

package postgres_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/outbox"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
)

// ZTAX-EXC-2026-0017 asks for outbox redelivery under crash. The relay claims,
// publishes and marks inside one transaction (cmd/ztax-outbox-relay drain), so
// a relay that dies mid-batch rolls its marks back. This proves the database
// half of that: the event is claimable again with the same id and content, a
// concurrent relay walks past it while it is held, and once marked it is never
// claimed again. At-least-once, deduplicable on the id (ADR-0014).
func TestIntegrationOutboxRedeliversAfterARelayCrash(t *testing.T) {
	c := openAccumulators(t)
	repo := c.store.Outbox()

	probe := uuid.NewString()
	ev := outbox.Event{
		ID: id.NewOutboxID(uuid.Must(uuid.NewV7())), TenantID: c.tenant, AggregateKey: "redelivery-test",
		Type: outbox.TypeNamespace + ".obligation.status-changed", SchemaRef: "ztax:events/obligation-status-changed/1.0.0",
		Payload: canonical.Object(canonical.F("probe", canonical.String(probe))), CreatedAt: time.Now().UTC(),
	}
	tx, txCtx, err := c.store.Begin(security.Into(c.ctx, security.System(c.tenant)))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Append(txCtx, ev); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(txCtx); err != nil {
		t.Fatal(err)
	}

	find := func(events []outbox.Event) *outbox.Event {
		for i := range events {
			if events[i].ID == ev.ID {
				return &events[i]
			}
		}
		return nil
	}

	// Pass 1 claims the event and dies before committing its mark.
	crashed, crashedCtx, err := c.store.Begin(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = crashed.Rollback(crashedCtx) }()
	first, err := repo.Claim(crashedCtx, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if find(first) == nil {
		t.Fatal("the committed event was not claimable")
	}
	if err := repo.MarkPublished(crashedCtx, ev.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// While it is held, a second relay walks past it rather than double-sending.
	other, otherCtx, err := c.store.Begin(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(otherCtx) }()
	during, err := repo.Claim(otherCtx, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if find(during) != nil {
		t.Fatal("a concurrent relay claimed an event another relay holds")
	}
	_ = other.Rollback(otherCtx)

	_ = crashed.Rollback(crashedCtx) // the crash

	// Pass 2 is redelivery: the same id and content.
	retry, retryCtx, err := c.store.Begin(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = retry.Rollback(retryCtx) }()
	second, err := repo.Claim(retryCtx, 10000)
	if err != nil {
		t.Fatal(err)
	}
	got := find(second)
	if got == nil {
		t.Fatal("the event was lost by a relay crash; it must be redelivered")
	}
	gotBytes, err := canonical.Encode(got.Payload)
	if err != nil {
		t.Fatal(err)
	}
	// The stored payload is jsonb, so its bytes are the database's rendering;
	// what must survive redelivery is the event's identity and content.
	if !bytes.Contains(gotBytes, []byte(probe)) {
		t.Fatalf("redelivered payload lost its content: %s", gotBytes)
	}
	if err := repo.MarkPublished(retryCtx, ev.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := retry.Commit(retryCtx); err != nil {
		t.Fatal(err)
	}

	// Pass 3: published means published.
	done, doneCtx, err := c.store.Begin(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = done.Rollback(doneCtx) }()
	third, err := repo.Claim(doneCtx, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if find(third) != nil {
		t.Fatal("a published event was claimed again")
	}
}
