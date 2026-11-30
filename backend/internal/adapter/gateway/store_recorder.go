package gateway

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// StoreRecorder is the durable TransferRecorder: it writes each crossing to the
// AI transfer log, and logs the same line SlogRecorder does as well.
//
// Unlike SlogRecorder it can fail. A failed write is returned, and the Client
// then refuses to return a completed call's output (gateway.go, step 5), and
// joins the failure to the cause of any refusal or failure it was recording.
// That is the evidenced-transfer rule of ADR-0006 §2.7 with something behind it.
type StoreRecorder struct {
	// Log is the durable store. Required.
	Log port.AITransferLog
	// IDs names each record. Required.
	IDs interface{ NewUUID() (uuid.UUID, error) }
	// Logger receives the structured line and the one fixed error below. Nil is
	// the default logger.
	Logger *slog.Logger
}

var _ TransferRecorder = StoreRecorder{}

// RecordTransfer logs the crossing and appends it to the store.
func (r StoreRecorder) RecordTransfer(ctx context.Context, t Transfer) error {
	l := r.Logger
	if l == nil {
		l = slog.Default()
	}
	// The log line first, and whatever happens next: it is the record of last
	// resort, and it never fails.
	_ = SlogRecorder{Logger: l}.RecordTransfer(ctx, t)

	// A transfer with no tenant is not stored. It has none to be stored under:
	// the table is per tenant and refuses a row without one. And it is the
	// record of a call the gate has already refused as malformed (a call with no
	// security context never gets past it), so there is no output to hold back
	// and nothing the caller is owed. The line above is what remains. A fixed
	// text, with no content from the call.
	if t.Tenant.IsZero() {
		l.Error("ai transfer not stored: the call carried no tenant")
		return nil
	}

	tid, err := r.IDs.NewUUID()
	if err != nil {
		return fmt.Errorf("gateway: name transfer record: %w", err)
	}
	if err := r.Log.Append(ctx, port.AITransferRecord{
		Tenant:          t.Tenant,
		TransferID:      tid,
		Kind:            string(t.Kind),
		UseCase:         t.UseCase,
		Region:          t.Region,
		DataClass:       t.DataClass,
		DataClasses:     t.DataClasses,
		RiskTier:        t.RiskTier,
		Authority:       t.Authority,
		ModelProfile:    t.ModelProfile,
		ProviderProfile: t.ProviderProfile,
		PromptProfile:   t.PromptProfile,
		AiTrainVersion:  t.AiTrainVersion,
		Outcome:         string(t.Outcome),
		Reason:          string(t.Reason),
		InvocationID:    t.InvocationID,
		RecordedAt:      t.At,
	}); err != nil {
		return fmt.Errorf("gateway: store transfer record: %w", err)
	}
	return nil
}
