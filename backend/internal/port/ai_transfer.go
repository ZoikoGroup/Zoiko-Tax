package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
)

// AITransferRecord is the durable record of one crossing of the AI Gateway
// boundary (ADR-0006 §2.7): that a call was made or refused, and under what
// governance. It carries no input, no prompt, no model output and no subject
// reference.
//
// The gateway adapter builds it from its own Transfer; it is a separate type
// here so the store does not depend on the adapter.
type AITransferRecord struct {
	Tenant     id.TenantID
	TransferID uuid.UUID
	// Kind is the Gateway call kind, as the adapter names it.
	Kind        string
	UseCase     ai.AiUseCase
	Region      string
	DataClass   privacy.Class
	DataClasses []privacy.Class
	RiskTier    ai.RiskTier
	Authority   ai.AuthorityOutcome

	// Routing, known only once the Gateway has answered; empty on a refusal
	// before the call.
	ModelProfile    string
	ProviderProfile string
	PromptProfile   string
	AiTrainVersion  string

	// Outcome is COMPLETED, REFUSED, FAILED or DISCARDED. Reason is the refusal
	// or failure code, empty when completed.
	Outcome string
	Reason  string
	// InvocationID is the Gateway's ai_invocation_id, empty when the Go side was
	// not given one.
	InvocationID string
	RecordedAt   time.Time
}

// AITransferLog records AI Gateway crossings.
//
// Append-only by interface as well as by grant. Append returns an error when
// the record could not be written, and the Gateway client treats that as a
// reason not to return a completed call's output: a crossing that cannot be
// evidenced is not answered.
type AITransferLog interface {
	// Append writes one record under the tenant in ctx. The record's tenant must
	// be that tenant.
	Append(ctx context.Context, r AITransferRecord) error
	// List returns the tenant's records, newest first.
	List(ctx context.Context, limit int) ([]AITransferRecord, error)
}
