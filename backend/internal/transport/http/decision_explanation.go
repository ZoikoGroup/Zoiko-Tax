package http

import (
	"net/http"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/transport/http/gen"
)

// handleExplainDecision serves POST /v1/decisions/{decisionId}/explanation.
// There is no body: the tenant comes from the session and the decision from the
// store. It logs nothing about the answer.
func (rt *Router) handleExplainDecision(w http.ResponseWriter, r *http.Request) {
	if rt.DecisionExplanation == nil {
		writeProblem(w, r, rt.log, errs.New(errs.CategoryUnavailable, errs.ReasonUnavailable,
			"This cell is not configured for decision explanations."))
		return
	}
	decisionID, ok := rt.decisionID(w, r)
	if !ok {
		return
	}
	if rt.refuseIfOverTenantLimit(w, r, rt.limits.explainDecisionByTenant) {
		return
	}
	o, err := rt.DecisionExplanation.Explain(r.Context(), decisionID)
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	writeJSON(w, r, rt.log, http.StatusOK, toDecisionExplanation(o))
}

// handleGetDecisionExplanation serves GET /v1/decisions/{decisionId}/explanation.
// It reads what the cell holds and never calls the AI plane, so it has no
// per-tenant explanation limit.
func (rt *Router) handleGetDecisionExplanation(w http.ResponseWriter, r *http.Request) {
	if rt.DecisionExplanation == nil {
		writeProblem(w, r, rt.log, errs.New(errs.CategoryUnavailable, errs.ReasonUnavailable,
			"This cell is not configured for decision explanations."))
		return
	}
	decisionID, ok := rt.decisionID(w, r)
	if !ok {
		return
	}
	o, err := rt.DecisionExplanation.Held(r.Context(), decisionID)
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	writeJSON(w, r, rt.log, http.StatusOK, toDecisionExplanation(o))
}

func toDecisionExplanation(o app.DecisionExplanationOutcome) gen.DecisionExplanation {
	out := gen.DecisionExplanation{
		DecisionID: o.DecisionID.String(),
		Status:     gen.DecisionExplanationStatus(o.Status),
		CitedIds:   make([]gen.DecisionID, 0, len(o.CitedIDs)),
		// Advisory by type: there is no value of this field the service can
		// produce other than false (ADR-0006 §2.6).
		Authoritative: false,
	}
	out.CitedIds = append(out.CitedIds, o.CitedIDs...)
	if o.Status != app.ExplanationAnswered {
		reason := string(o.ReviewReason)
		out.ReviewReason = &reason
	} else {
		text := o.Explanation
		out.Explanation = &text
	}
	if o.ValidatorVersion != "" {
		v := o.ValidatorVersion
		out.ValidatorVersion = &v
	}
	if o.HasProvenance {
		prov := o.Provenance
		out.Provenance = &gen.AiProvenance{
			UseCase: string(prov.UseCase), ModelProfile: prov.ModelProfile, ProviderProfile: prov.ProviderProfile,
			PromptProfile: prov.PromptProfile, AiTrainVersion: prov.AiTrainVersion,
		}
		if prov.InvocationID != "" {
			out.Provenance.InvocationID = &prov.InvocationID
		}
	}
	return out
}
