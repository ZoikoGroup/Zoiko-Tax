package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// ---------------------------------------------------------------------------
// ai_transfer — ADR-0006 §2.7; migration 000040
// ---------------------------------------------------------------------------

const (
	sqlAITransferColumns = `tenant_id, transfer_id, kind, use_case, region, data_class, data_classes,
		risk_tier, authority, model_profile, provider_profile, prompt_profile, ai_train_version,
		outcome, reason, invocation_id, recorded_at`

	sqlAITransferInsert = `
		INSERT INTO ztax.ai_transfer (` + sqlAITransferColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`

	sqlAITransferList = `SELECT ` + sqlAITransferColumns + `
		FROM ztax.ai_transfer WHERE tenant_id = $1
		ORDER BY recorded_at DESC, transfer_id DESC LIMIT $2`
)

// AITransferRepo implements port.AITransferLog.
type AITransferRepo struct{ s *Store }

// AITransfers returns the AI Gateway transfer log.
func (s *Store) AITransfers() *AITransferRepo { return &AITransferRepo{s: s} }

var _ port.AITransferLog = (*AITransferRepo)(nil)

// Append records one crossing. The tenant is the one in ctx, as in every
// repository, and the record must name the same one: a record for another
// tenant is refused here before the database's row-level security would refuse
// it. An error is returned as it happens, because the Gateway client relies on
// it to refuse a completed call's output when its crossing could not be written.
func (r *AITransferRepo) Append(ctx context.Context, rec port.AITransferRecord) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if rec.Tenant != tenant {
		return errs.New(errs.CategoryPolicy, errs.ReasonTenantMismatch,
			"The AI transfer belongs to a tenant outside the caller's scope.")
	}
	classes := make([]string, len(rec.DataClasses))
	for i, c := range rec.DataClasses {
		classes[i] = string(c)
	}
	// An empty invocation id is stored as NULL, not as an empty string: "not
	// given" and "given and empty" are not the same, and the table's CHECK
	// refuses an empty one.
	var invocation *string
	if rec.InvocationID != "" {
		invocation = &rec.InvocationID
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlAITransferInsert,
		tenant.UUID(), rec.TransferID, rec.Kind, string(rec.UseCase), rec.Region,
		string(rec.DataClass), classes, string(rec.RiskTier), string(rec.Authority),
		rec.ModelProfile, rec.ProviderProfile, rec.PromptProfile, rec.AiTrainVersion,
		rec.Outcome, rec.Reason, invocation, rec.RecordedAt)
	return mapError(err, "insert ai transfer")
}

// List returns the tenant's records, newest first.
func (r *AITransferRepo) List(ctx context.Context, limit int) ([]port.AITransferRecord, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlAITransferList, tenant.UUID(), capLimit(limit))
	if err != nil {
		return nil, mapError(err, "list ai transfers")
	}
	defer rows.Close()
	var out []port.AITransferRecord
	for rows.Next() {
		var (
			tenantUUID, transferUUID                uuid.UUID
			useCase, dataClass, riskTier, authority string
			classes                                 []string
			invocation                              *string
			recordedAt                              time.Time
			rec                                     port.AITransferRecord
		)
		if err := rows.Scan(&tenantUUID, &transferUUID, &rec.Kind, &useCase, &rec.Region, &dataClass, &classes,
			&riskTier, &authority, &rec.ModelProfile, &rec.ProviderProfile, &rec.PromptProfile, &rec.AiTrainVersion,
			&rec.Outcome, &rec.Reason, &invocation, &recordedAt); err != nil {
			return nil, mapError(err, "scan ai transfer")
		}
		rec.Tenant = id.NewTenantID(tenantUUID)
		rec.TransferID = transferUUID
		rec.UseCase, rec.DataClass = ai.AiUseCase(useCase), privacy.Class(dataClass)
		rec.RiskTier, rec.Authority = ai.RiskTier(riskTier), ai.AuthorityOutcome(authority)
		rec.RecordedAt = recordedAt.UTC()
		if invocation != nil {
			rec.InvocationID = *invocation
		}
		rec.DataClasses = make([]privacy.Class, len(classes))
		for i, c := range classes {
			rec.DataClasses[i] = privacy.Class(c)
		}
		out = append(out, rec)
	}
	return out, mapError(rows.Err(), "list ai transfers")
}
