package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// explanation_template, decision_explanation — migration 000044

const (
	sqlTemplateColumns = `use_case, shape_digest, bundle_id, template_text, validator_version,
		model_profile, provider_profile, prompt_profile, prompt_key, region, data_class, risk_tier, authority_outcome,
		ai_train_version, source_decision_id, recorded_at`

	// The first template for a shape is kept: two replicas explaining two
	// decisions of one shape at once both succeed, and either text serves.
	sqlTemplateInsert = `
		INSERT INTO ztax.explanation_template (tenant_id, ` + sqlTemplateColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		ON CONFLICT (tenant_id, use_case, shape_digest) DO NOTHING`

	sqlTemplateGet = `
		SELECT ` + sqlTemplateColumns + `
		FROM ztax.explanation_template
		WHERE tenant_id = $1 AND use_case = $2 AND shape_digest = $3`

	// The next attempt number is taken in the insert itself. Two attempts
	// racing for one number leave the first; the second is dropped rather
	// than failing a person's request over bookkeeping.
	sqlExplanationAppend = `
		INSERT INTO ztax.decision_explanation
		  (tenant_id, decision_id, attempt, use_case, status, review_reason, source, shape_digest, request_shape, recorded_at)
		SELECT $1, $2, COALESCE(MAX(attempt), 0) + 1, $3, $4, $5, $6, $7, $8, $9
		FROM ztax.decision_explanation
		WHERE tenant_id = $1 AND decision_id = $2
		ON CONFLICT (tenant_id, decision_id, attempt) DO NOTHING`

	sqlExplanationUnanswered = `
		SELECT count(*) FROM ztax.decision_explanation
		WHERE tenant_id = $1 AND use_case = $2 AND request_shape = $3
		  AND source = 'MODEL' AND status <> 'ANSWERED'`

	sqlExplanationLatest = `
		SELECT e.attempt, e.use_case, e.status, e.review_reason, e.source, e.shape_digest, e.recorded_at,
		       t.use_case, t.shape_digest, t.bundle_id, t.template_text, t.validator_version,
		       t.model_profile, t.provider_profile, t.prompt_profile, t.prompt_key, t.region, t.data_class, t.risk_tier,
		       t.authority_outcome, t.ai_train_version, t.source_decision_id, t.recorded_at
		FROM ztax.decision_explanation e
		LEFT JOIN ztax.explanation_template t
		  ON t.tenant_id = e.tenant_id AND t.use_case = e.use_case AND t.shape_digest = e.shape_digest
		WHERE e.tenant_id = $1 AND e.decision_id = $2
		ORDER BY e.attempt DESC
		LIMIT 1`

	// Cell-wide: committed decisions of any tenant with no attempt yet,
	// oldest first. A superseded decision is still explained: it is still a
	// decision a person may open.
	sqlExplanationPending = `
		SELECT d.tenant_id, d.decision_id
		FROM ztax.tax_decision d
		WHERE d.recorded_at >= $1
		  AND NOT EXISTS (
		    SELECT 1 FROM ztax.decision_explanation e
		    WHERE e.tenant_id = d.tenant_id AND e.decision_id = d.decision_id)
		ORDER BY d.recorded_at, d.decision_id
		LIMIT $2`
)

// ExplanationRepo implements port.ExplanationRepository.
type ExplanationRepo struct{ s *Store }

// Explanations returns the decision explanation repository.
func (s *Store) Explanations() *ExplanationRepo { return &ExplanationRepo{s: s} }

var _ port.ExplanationRepository = (*ExplanationRepo)(nil)

// Template reads the caller's tenant's template for a shape.
func (r *ExplanationRepo) Template(ctx context.Context, useCase ai.AiUseCase, shape string) (ai.ExplanationTemplate, bool, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return ai.ExplanationTemplate{}, false, err
	}
	var (
		t        ai.ExplanationTemplate
		uc       string
		src      uuid.UUID
		recorded time.Time
	)
	err = r.s.db(ctx).QueryRow(ctx, sqlTemplateGet, tenant.UUID(), string(useCase), shape).Scan(
		&uc, &t.ShapeDigest, &t.BundleID, &t.Text, &t.ValidatorVersion,
		&t.Provenance.ModelProfile, &t.Provenance.ProviderProfile, &t.Provenance.PromptProfile, &t.PromptKey, &t.Provenance.Region,
		&t.Provenance.DataClass, (*string)(&t.Provenance.RiskTier), (*string)(&t.Provenance.AuthorityOutcome),
		&t.Provenance.AiTrainVersion, &src, &recorded)
	if errors.Is(err, pgx.ErrNoRows) {
		return ai.ExplanationTemplate{}, false, nil
	}
	if err != nil {
		return ai.ExplanationTemplate{}, false, mapError(err, "read explanation template")
	}
	t.UseCase = ai.AiUseCase(uc)
	t.Provenance.UseCase = t.UseCase
	t.SourceDecision = id.NewDecisionID(src)
	t.RecordedAt = recorded.UTC()
	return t, true, nil
}

// AddTemplate records a template; one already held for the shape is kept.
func (r *ExplanationRepo) AddTemplate(ctx context.Context, t ai.ExplanationTemplate) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	p := t.Provenance
	_, err = r.s.db(ctx).Exec(ctx, sqlTemplateInsert, tenant.UUID(),
		string(t.UseCase), t.ShapeDigest, t.BundleID, t.Text, t.ValidatorVersion,
		p.ModelProfile, p.ProviderProfile, p.PromptProfile, t.PromptKey, p.Region, p.DataClass, string(p.RiskTier),
		string(p.AuthorityOutcome), p.AiTrainVersion, t.SourceDecision.UUID(), t.RecordedAt.UTC())
	return mapError(err, "insert explanation template")
}

// Append records an attempt as the decision's next one.
func (r *ExplanationRepo) Append(ctx context.Context, e ai.StoredExplanation) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	var reason, shape, request *string
	if e.RequestShape != "" {
		request = &e.RequestShape
	}
	if e.ReviewReason != "" {
		s := string(e.ReviewReason)
		reason = &s
	}
	if e.ShapeDigest != "" {
		shape = &e.ShapeDigest
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlExplanationAppend, tenant.UUID(), e.DecisionID.UUID(),
		string(e.UseCase), e.Status, reason, string(e.Source), shape, request, e.RecordedAt.UTC())
	return mapError(err, "insert decision explanation")
}

// Unanswered counts the tenant's unusable model answers for a request shape.
func (r *ExplanationRepo) Unanswered(ctx context.Context, useCase ai.AiUseCase, shape string) (int, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = r.s.db(ctx).QueryRow(ctx, sqlExplanationUnanswered, tenant.UUID(), string(useCase), shape).Scan(&n)
	return n, mapError(err, "count unanswered explanation shapes")
}

// Latest reads a decision's current attempt, with its template when answered.
func (r *ExplanationRepo) Latest(ctx context.Context, decision id.DecisionID) (ai.StoredExplanation, bool, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return ai.StoredExplanation{}, false, err
	}
	var (
		e                                                 ai.StoredExplanation
		reason, shape                                     *string
		source, eUseCase                                  string
		recorded                                          time.Time
		tUseCase, tShape, tBundle, tText, tValidator      *string
		tModel, tProvider, tPrompt, tKey, tRegion, tClass *string
		tRisk, tAuthority, tTrain                         *string
		tSource                                           *uuid.UUID
		tRecorded                                         *time.Time
	)
	err = r.s.db(ctx).QueryRow(ctx, sqlExplanationLatest, tenant.UUID(), decision.UUID()).Scan(
		&e.Attempt, &eUseCase, &e.Status, &reason, &source, &shape, &recorded,
		&tUseCase, &tShape, &tBundle, &tText, &tValidator,
		&tModel, &tProvider, &tPrompt, &tKey, &tRegion, &tClass, &tRisk,
		&tAuthority, &tTrain, &tSource, &tRecorded)
	if errors.Is(err, pgx.ErrNoRows) {
		return ai.StoredExplanation{}, false, nil
	}
	if err != nil {
		return ai.StoredExplanation{}, false, mapError(err, "read decision explanation")
	}
	e.DecisionID = decision
	e.UseCase = ai.AiUseCase(eUseCase)
	e.Source = ai.ExplanationSource(source)
	e.RecordedAt = recorded.UTC()
	if reason != nil {
		e.ReviewReason = errs.ReasonCode(*reason)
	}
	if shape != nil {
		e.ShapeDigest = *shape
	}
	if tShape != nil {
		uc := ai.AiUseCase(*tUseCase)
		e.Template = &ai.ExplanationTemplate{
			UseCase: uc, ShapeDigest: *tShape, BundleID: *tBundle, Text: *tText, ValidatorVersion: *tValidator, PromptKey: *tKey,
			Provenance: ai.Provenance{
				UseCase: uc, ModelProfile: *tModel, ProviderProfile: *tProvider, PromptProfile: *tPrompt,
				Region: *tRegion, DataClass: *tClass, RiskTier: ai.RiskTier(*tRisk),
				AuthorityOutcome: ai.AuthorityOutcome(*tAuthority), AiTrainVersion: *tTrain,
			},
			SourceDecision: id.NewDecisionID(*tSource), RecordedAt: tRecorded.UTC(),
		}
	}
	return e, true, nil
}

// Unexplained lists, across the cell, committed decisions with no attempt.
func (r *ExplanationRepo) Unexplained(ctx context.Context, since time.Time, limit int) ([]ai.PendingExplanation, error) {
	ctx = CellScope(ctx)
	rows, err := r.s.db(ctx).Query(ctx, sqlExplanationPending, since.UTC(), limit)
	if err != nil {
		return nil, mapError(err, "list unexplained decisions")
	}
	defer rows.Close()
	var out []ai.PendingExplanation
	for rows.Next() {
		var t, d uuid.UUID
		if err := rows.Scan(&t, &d); err != nil {
			return nil, mapError(err, "read unexplained decision")
		}
		out = append(out, ai.PendingExplanation{Tenant: id.NewTenantID(t), Decision: id.NewDecisionID(d)})
	}
	return out, mapError(rows.Err(), "list unexplained decisions")
}
