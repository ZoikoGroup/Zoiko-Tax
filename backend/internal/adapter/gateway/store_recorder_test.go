package gateway_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// fakeTransferLog is an in-memory port.AITransferLog.
type fakeTransferLog struct {
	mu   sync.Mutex
	rows []port.AITransferRecord
	// err, when set, is returned by every Append and nothing is stored: a store
	// that is down.
	err error
}

func (f *fakeTransferLog) Append(_ context.Context, r port.AITransferRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.rows = append(f.rows, r)
	return nil
}

func (f *fakeTransferLog) List(context.Context, int) ([]port.AITransferRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]port.AITransferRecord(nil), f.rows...), nil
}

func (f *fakeTransferLog) all() []port.AITransferRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]port.AITransferRecord(nil), f.rows...)
}

// storeHarness is the shared harness with the durable recorder in place of the
// in-memory one.
func storeHarness(t *testing.T, store *fakeTransferLog) (*harness, *lockedBuffer) {
	t.Helper()
	buf := &lockedBuffer{}
	rec := gateway.StoreRecorder{
		Log: store, IDs: &idgen.Sequential{}, Logger: slog.New(slog.NewTextHandler(buf, nil)),
	}
	h := newHarness(t, func(c *gateway.Config) { c.Recorder = rec })
	return h, buf
}

func TestACompletedCallIsStoredWithItsInvocationId(t *testing.T) {
	store := &fakeTransferLog{}
	h, _ := storeHarness(t, store)
	reply := goodReply()
	reply.InvocationID = "0123456789abcdef0123456789abcdef"
	h.transport.Reply = reply

	if _, err := h.client.Suggest(tenantCtx(), invocation()); err != nil {
		t.Fatal(err)
	}
	rows := store.all()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.Outcome != "COMPLETED" || r.Reason != "" || r.InvocationID != reply.InvocationID {
		t.Fatalf("outcome %q reason %q invocation %q", r.Outcome, r.Reason, r.InvocationID)
	}
	if r.Tenant != tenant || r.Kind != string(gateway.KindSuggestion) || r.UseCase != classifyUC || r.Region != cell {
		t.Fatalf("governance not carried: %+v", r)
	}
	if r.ModelProfile != reply.ModelProfile || r.ProviderProfile != reply.ProviderProfile ||
		r.PromptProfile != reply.PromptProfile || r.AiTrainVersion != reply.AiTrainVersion {
		t.Fatalf("routing not carried: %+v", r)
	}
	if r.DataClass != privacy.P5 || len(r.DataClasses) != 2 || r.RiskTier != ai.RiskTierT2 || r.Authority != ai.AuthorityOutcomeA1 {
		t.Fatalf("classes, tier or authority not carried: %+v", r)
	}
	if r.TransferID.String() == "00000000-0000-0000-0000-000000000000" || r.RecordedAt.IsZero() {
		t.Fatalf("no id or time: %+v", r)
	}
}

func TestARefusedCallIsStoredWithItsReasonAndNoInvocationId(t *testing.T) {
	store := &fakeTransferLog{}
	h, _ := storeHarness(t, store)
	p := policy(t, []ai.AiUseCase{classifyUC})
	h.policy.p.Store(&p)

	_, err := h.client.Suggest(tenantCtx(), invocation())
	wantReason(t, err, ai.ReasonKillSwitchEngaged, errs.CategoryPolicy)
	rows := store.all()
	if len(rows) != 1 || rows[0].Outcome != "REFUSED" || rows[0].Reason != string(ai.ReasonKillSwitchEngaged) ||
		rows[0].InvocationID != "" || rows[0].ModelProfile != "" {
		t.Fatalf("rows = %+v", rows)
	}
	if len(h.transport.Calls()) != 0 {
		t.Fatal("a refused call reached the Gateway")
	}
}

// A call with no tenant is not stored, and the caller is not told the store
// failed: it was refused as malformed, and that is the answer.
func TestATransferWithNoTenantIsNotStored(t *testing.T) {
	store := &fakeTransferLog{err: errors.New("must not be called")}
	h, buf := storeHarness(t, store)

	_, err := h.client.Suggest(context.Background(), invocation())
	wantReason(t, err, ai.ReasonMalformedContext, errs.CategoryInternal)
	if len(store.all()) != 0 {
		t.Fatal("a transfer with no tenant was stored")
	}
	if got := buf.count("ai transfer not stored: the call carried no tenant"); got != 1 {
		t.Fatalf("the fixed error was logged %d times, want 1: %q", got, buf.String())
	}
	if strings.Contains(buf.String(), "must not be called") {
		t.Fatal("the store was called")
	}
	if len(h.transport.Calls()) != 0 {
		t.Fatal("a call with no tenant reached the Gateway")
	}
}

// The store is down. A completed call is not returned: the model was called,
// but its output is held back, and the caller gets the unavailable answer.
func TestACompletedCallWhoseRecordCannotBeStoredIsNotReturned(t *testing.T) {
	store := &fakeTransferLog{err: errors.New("database is down")}
	h, _ := storeHarness(t, store)

	s, err := h.client.Suggest(tenantCtx(), invocation())
	wantReason(t, err, gateway.ReasonGatewayUnavailable, errs.CategoryUnavailable)
	if s.Text() != "" {
		t.Fatalf("the output was returned: %q", s.Text())
	}
	if len(h.transport.Calls()) != 1 {
		t.Fatalf("calls = %d, want 1: the Gateway was called, and its output is what was held back", len(h.transport.Calls()))
	}
}

// The same through ProposeClassification, which is what the screens call.
func TestAClassificationProposalWhoseRecordCannotBeStoredIsNotReturned(t *testing.T) {
	store := &fakeTransferLog{err: errors.New("database is down")}
	h, _ := storeHarness(t, store)

	p, err := h.client.ProposeClassification(tenantCtx(), invocation())
	wantReason(t, err, gateway.ReasonGatewayUnavailable, errs.CategoryUnavailable)
	if p.ProposedCode() != "" {
		t.Fatalf("a proposal was returned: %q", p.ProposedCode())
	}
}

// A refusal or a failure keeps its own reason when the store is down: the
// caller learns why the call did not go, not that the store failed.
func TestARefusalOrAFailureKeepsItsOwnReasonWhenTheStoreIsDown(t *testing.T) {
	t.Run("refusal", func(t *testing.T) {
		store := &fakeTransferLog{err: errors.New("database is down")}
		h, _ := storeHarness(t, store)
		p := policy(t, []ai.AiUseCase{classifyUC})
		h.policy.p.Store(&p)
		_, err := h.client.Suggest(tenantCtx(), invocation())
		wantReason(t, err, ai.ReasonKillSwitchEngaged, errs.CategoryPolicy)
		if !strings.Contains(err.Error(), "database is down") {
			t.Fatalf("the store failure was dropped: %v", err)
		}
	})
	t.Run("failure", func(t *testing.T) {
		store := &fakeTransferLog{err: errors.New("database is down")}
		h, _ := storeHarness(t, store)
		h.transport.Err = errors.New("connection refused")
		_, err := h.client.Suggest(tenantCtx(), invocation())
		wantReason(t, err, gateway.ReasonGatewayUnavailable, errs.CategoryUnavailable)
		if !strings.Contains(err.Error(), "database is down") {
			t.Fatalf("the store failure was dropped: %v", err)
		}
	})
}

// A completed call whose record cannot be written does not open the breaker:
// the Client tells the breaker the Gateway worked before it records. That is
// the existing order, and this pins it so a change to it is a decision.
func TestAStoreOutageDoesNotOpenTheBreaker(t *testing.T) {
	store := &fakeTransferLog{err: errors.New("database is down")}
	buf := &lockedBuffer{}
	rec := gateway.StoreRecorder{Log: store, IDs: &idgen.Sequential{}, Logger: slog.New(slog.NewTextHandler(buf, nil))}
	h := newHarness(t, func(c *gateway.Config) {
		c.Recorder = rec
		c.Breaker = gateway.NewBreaker(2, 30*time.Second)
	})
	for i := 0; i < 5; i++ {
		_, err := h.client.Suggest(tenantCtx(), invocation())
		wantReason(t, err, gateway.ReasonGatewayUnavailable, errs.CategoryUnavailable)
	}
	if got := len(h.transport.Calls()); got != 5 {
		t.Fatalf("the Gateway was called %d times, want 5: the breaker opened on a store outage", got)
	}
}

// The structured log line is still written, and carries the invocation id.
func TestTheLogLineIsStillWritten(t *testing.T) {
	store := &fakeTransferLog{}
	h, buf := storeHarness(t, store)
	reply := goodReply()
	reply.InvocationID = "abc123"
	h.transport.Reply = reply
	if _, err := h.client.Suggest(tenantCtx(), invocation()); err != nil {
		t.Fatal(err)
	}
	if buf.count("ai.gateway.transfer") != 1 || buf.count("invocation_id=abc123") != 1 {
		t.Fatalf("log: %q", buf.String())
	}
}
