package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// ExplainDecisionUseCase is the governed AI use case that explains the rules a
// committed decision applied. It is registered in the AI-train registry both
// halves of the Gateway boundary load.
const ExplainDecisionUseCase ai.AiUseCase = "explain-decision-rules"

// DecisionReader reads one committed decision under the caller's tenant.
// *DeterminationService is the implementation: this service reads the decision
// the way GET /v1/decisions/{decisionId} does, and adds no store method. A
// quote is never explained: it is not stored.
type DecisionReader interface {
	Decision(ctx context.Context, decisionID id.DecisionID) (RecordedDecision, error)
}

// DecisionExplanationOutcome is the answer for one decision. It is advisory by
// construction: there is no field that could make it authoritative, and it is
// never written into the decision's result or its row.
type DecisionExplanationOutcome struct {
	DecisionID id.DecisionID
	Status     ExplanationStatus
	// ReviewReason is a fixed code of ours, set unless Status is ANSWERED. It
	// never holds text a model wrote.
	ReviewReason errs.ReasonCode
	// Explanation is set only when Status is ANSWERED. Every figure in it was
	// put there by this service from the stored decision, never by the model.
	Explanation string
	// CitedIDs is the decision id, set only when Status is ANSWERED.
	CitedIDs         []string
	ValidatorVersion string
	Provenance       ai.Provenance
	HasProvenance    bool
	// Source says whether the model was called for this outcome. It is the
	// service's own bookkeeping, not part of the API response.
	Source ai.ExplanationSource
}

// decisionField is one field of the decision that is sent to the model, named
// by the contract schema and property whose x-ztax-privacy tag gives its class.
// The test that reads the contract holds this table to P0: a field is added
// here only after its class has been read.
type decisionField struct {
	Schema   string
	Property string
	Class    privacy.Class
}

// decisionExplanationFields is the one table of what the explainer is sent.
// Nothing that is a Decimal (P5), a trace detail (P5), a jurisdiction (P4), a
// party reference (P2) or an emitted text (P4) is here, and none of them is
// ever sent: the figures reach the explanation only through placeholders that
// this service fills after the answer has passed its checks.
var decisionExplanationFields = []decisionField{
	{"Decision", "id", privacy.P0},
	{"Decision", "outcome", privacy.P0},
	{"Decision", "reasonCode", privacy.P0},
	{"BundleRef", "bundleId", privacy.P0},
	{"DocumentDetermination", "state", privacy.P0},
	{"DocumentDetermination", "priceMode", privacy.P0},
	{"DeterminationItem", "service", privacy.P0},
	{"DeterminationItem", "state", privacy.P0},
	{"DeterminationItem", "reasonCode", privacy.P0},
	{"DeterminationItem", "situsRule", privacy.P0},
	{"DeterminationItem", "situsOutcome", privacy.P0},
	{"DeterminationItem", "regime", privacy.P0},
	{"DeterminationItem", "customerRole", privacy.P0},
	{"DeterminationItem", "supply", privacy.P0},
	{"DeterminationItem", "neededEvidence", privacy.P0},
	{"TaxComponentResult", "id", privacy.P0},
	{"TaxComponentResult", "version", privacy.P0},
	{"TaxComponentResult", "regime", privacy.P0},
	{"TaxComponentResult", "authority", privacy.P0},
	{"TaxComponentResult", "taxType", privacy.P0},
	{"TaxComponentResult", "name", privacy.P0},
	{"TaxComponentResult", "treatment", privacy.P0},
	{"TaxComponentResult", "inclusive", privacy.P0},
	{"TaxComponentResult", "rateKind", privacy.P0},
	{"TaxComponentResult", "unit", privacy.P0},
	{"TaxComponentResult", "legalReason", privacy.P0},
}

// DecisionExplanationFields returns the table of fields the explainer is sent,
// as "Schema.property" with the class of each.
func DecisionExplanationFields() map[string]privacy.Class {
	out := make(map[string]privacy.Class, len(decisionExplanationFields))
	for _, f := range decisionExplanationFields {
		out[f.Schema+"."+f.Property] = f.Class
	}
	return out
}

// DecisionExplanationDataClasses are the classes the call declares: every class
// in the table, in PRIV-001 order. With no amount in the table, this is P0 only.
func DecisionExplanationDataClasses() []privacy.Class {
	var out []privacy.Class
	for _, c := range privacy.Classes {
		for _, f := range decisionExplanationFields {
			if f.Class == c {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// unansweredShapeLimit is how many unusable model answers for one request shape
// the background explainer pays for before it stops asking for that shape.
const unansweredShapeLimit = 2

// maxExplainedComponents bounds the request: a document with more components
// than this is not explained, and the person reads the facts card.
const maxExplainedComponents = 24

// DecisionExplanationService asks the AI plane to explain the rules one
// committed decision applied.
//
// It is a service of its own, apart from DeterminationService: quote and commit
// hold no gateway and keep working when the AI plane is down (ai_independence_test.go).
// Everything it returns is advisory. The model writes a sentence with named
// placeholders and never sees a figure; this service refuses any digit outside
// a placeholder and any placeholder it did not offer, then fills each one from
// the stored decision's own canonical strings.
type DecisionExplanationService struct {
	models    port.ModelGateway
	decisions DecisionReader
	// store, when set, records every outcome and holds the templates that
	// let a decision of an already-explained shape skip the model.
	store port.ExplanationRepository
	clock clock.Clock
	// promptKey names the prompt in force (ExplanationPromptKey). It is part
	// of every shape, so a template written under another prompt is never
	// found.
	promptKey string
}

// NewDecisionExplanationService wires the service.
func NewDecisionExplanationService(models port.ModelGateway, decisions DecisionReader) *DecisionExplanationService {
	return &DecisionExplanationService{models: models, decisions: decisions}
}

// WithStore returns the service recording its outcomes and reusing checked
// templates. Without it every call goes to the model and nothing is kept.
func (s *DecisionExplanationService) WithStore(store port.ExplanationRepository, clk clock.Clock) *DecisionExplanationService {
	s.store, s.clock = store, clk
	return s
}

// WithPromptKey names the prompt in force; see ExplanationPromptKey.
func (s *DecisionExplanationService) WithPromptKey(key string) *DecisionExplanationService {
	s.promptKey = key
	return s
}

// Explain reads the decision under the caller's tenant and asks the Gateway to
// explain it. The use case, authority and risk tier are fixed here at the
// values the registry carries. When the AI plane cannot help, the outcome is
// REVIEW_REQUIRED with a fixed reason, not an error; a governance refusal is
// returned as the Gateway's error.
func (s *DecisionExplanationService) Explain(ctx context.Context, decisionID id.DecisionID) (DecisionExplanationOutcome, error) {
	sc, err := requireRoleOrSystem(ctx, security.RoleOperator, security.RoleAnalyst)
	if err != nil {
		return DecisionExplanationOutcome{}, err
	}
	rd, err := s.decisions.Decision(ctx, decisionID)
	if err != nil {
		return DecisionExplanationOutcome{}, err
	}
	// The store reads under the session's tenant already; this holds even if a
	// reader were wired that did not.
	if rd.Record.TenantID != sc.Tenant() {
		return DecisionExplanationOutcome{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound,
			"The referenced resource does not exist, or is outside the caller's tenant.")
	}
	out := DecisionExplanationOutcome{DecisionID: rd.Record.DecisionID, Source: ai.ExplanationFromNone}
	built, ok := buildDecisionExplanationInput(rd, s.promptKey)
	if !ok {
		out.Status, out.ReviewReason = ExplanationReviewRequired, ai.ReasonExplanationNotSupported
		return out, s.record(ctx, out, "")
	}

	// Without a model call when one is not needed: the decision's own answer
	// if it has one, then a template another decision of the same shape
	// earned. Either is re-checked against this decision before it is shown.
	if s.store != nil {
		if prior, found, err := s.store.Latest(ctx, rd.Record.DecisionID); err != nil {
			return DecisionExplanationOutcome{}, err
		} else if found && prior.Status == string(ExplanationAnswered) && prior.Template != nil {
			// The decision's own answer stands even under a new prompt, kept
			// as it was first written, for as long as it still passes this
			// service's checks against this decision. A prompt change that
			// makes an old wording fail a check (as the legal-reason wording
			// in checkAndFill does for text the old prompt could have written)
			// is what sends this decision back to the model; one that does
			// not never asks again.
			t := *prior.Template
			t.ShapeDigest = built.shape
			if o, ok := fromTemplate(rd, built, t, ai.ExplanationFromTemplate); ok {
				return o, nil
			}
		}
		t, found, err := s.store.Template(ctx, ExplainDecisionUseCase, built.shape)
		if err != nil {
			return DecisionExplanationOutcome{}, err
		}
		if found {
			if o, ok := fromTemplate(rd, built, t, ai.ExplanationFromTemplate); ok {
				return o, s.record(ctx, o, built.shape)
			}
			// A template that no longer passes this service's checks (they
			// were tightened since it was written) is not used, and the
			// model is asked afresh.
		}
		// The background explainer does not pay again for a shape the model
		// keeps answering unusably under this prompt (ZTAX-AIGOV-REQ-0066).
		// A person asking still reaches the model.
		if sc.Subject().IsZero() {
			n, err := s.store.Unanswered(ctx, ExplainDecisionUseCase, built.shape)
			if err != nil {
				return DecisionExplanationOutcome{}, err
			}
			if n >= unansweredShapeLimit {
				out.Status, out.ReviewReason = ExplanationReviewRequired, ai.ReasonExplanationShapeUnanswered
				return out, s.record(ctx, out, built.shape)
			}
		}
	}

	input, err := canonical.Encode(built.value)
	if err != nil {
		return DecisionExplanationOutcome{}, internal(err, "The explanation request could not be encoded.")
	}
	ext, err := s.models.Extract(ctx, ai.Invocation{
		UseCase:          ExplainDecisionUseCase,
		AuthorityOutcome: ai.AuthorityOutcome("A1"),
		RiskTier:         ai.RiskTier("T1"),
		DataClasses:      DecisionExplanationDataClasses(),
		SubjectRef:       rd.Record.DecisionID.String(),
		Input:            input,
	})
	if err != nil {
		if reason := errs.ReasonOf(err); slices.Contains(reviewWithoutAI, reason) {
			out.Status, out.ReviewReason = ExplanationReviewRequired, reason
			return out, nil
		}
		return DecisionExplanationOutcome{}, err
	}

	a := readExplanationAnswer(ext.Fields(), map[string]bool{rd.Record.DecisionID.String(): true})
	template := ""
	if a.status == ExplanationAnswered {
		filled, ok := checkAndFill(a.explanation, rd, built)
		if ok {
			template, a.explanation = a.explanation, filled
		} else {
			a = unusableAnswer()
		}
	}
	out.Status, out.ReviewReason = a.status, a.reason
	out.Explanation, out.CitedIDs, out.ValidatorVersion = a.explanation, a.cited, a.validator
	out.Provenance, out.HasProvenance = ext.Provenance(), true
	out.Source = ai.ExplanationFromModel

	if s.store == nil {
		return out, nil
	}
	if template == "" {
		// The model answered and nothing usable came of it. Recorded, so
		// that the background explainer does not pay for the same answer
		// again; a person asking again still reaches the model.
		return out, s.record(ctx, out, built.shape)
	}
	if err := s.store.AddTemplate(ctx, ai.ExplanationTemplate{
		UseCase: ExplainDecisionUseCase, ShapeDigest: built.shape, BundleID: rd.Record.BundleID,
		Text: template, ValidatorVersion: a.validator, Provenance: out.Provenance, PromptKey: s.promptKey,
		SourceDecision: rd.Record.DecisionID, RecordedAt: s.clock.Now().UTC(),
	}); err != nil {
		return DecisionExplanationOutcome{}, err
	}
	return out, s.record(ctx, out, built.shape)
}

// Held returns the explanation the cell holds for a decision, and never calls
// the AI plane: a screen may ask every time a decision is opened. An answered
// attempt is filled from this decision's figures and checked again, exactly as
// Explain does. Nothing held, or a held answer that no longer passes the
// checks, is not found: Explain asks the model.
func (s *DecisionExplanationService) Held(ctx context.Context, decisionID id.DecisionID) (DecisionExplanationOutcome, error) {
	sc, err := requireRoleOrSystem(ctx, security.RoleOperator, security.RoleAnalyst)
	if err != nil {
		return DecisionExplanationOutcome{}, err
	}
	if s.store == nil {
		return DecisionExplanationOutcome{}, errs.New(errs.CategoryUnavailable, errs.ReasonUnavailable,
			"This cell does not hold decision explanations.")
	}
	rd, err := s.decisions.Decision(ctx, decisionID)
	if err != nil {
		return DecisionExplanationOutcome{}, err
	}
	if rd.Record.TenantID != sc.Tenant() {
		return DecisionExplanationOutcome{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound,
			"The referenced resource does not exist, or is outside the caller's tenant.")
	}
	none := errs.New(errs.CategoryNotFound, errs.ReasonNotFound,
		"No explanation is held for this decision yet. Ask for one with POST on this path.")
	prior, found, err := s.store.Latest(ctx, rd.Record.DecisionID)
	if err != nil {
		return DecisionExplanationOutcome{}, err
	}
	if !found {
		return DecisionExplanationOutcome{}, none
	}
	if prior.Status != string(ExplanationAnswered) {
		return DecisionExplanationOutcome{
			DecisionID: rd.Record.DecisionID, Status: ExplanationStatus(prior.Status),
			ReviewReason: prior.ReviewReason, Source: ai.ExplanationFromNone,
		}, nil
	}
	built, ok := buildDecisionExplanationInput(rd, s.promptKey)
	if !ok || prior.Template == nil {
		return DecisionExplanationOutcome{}, none
	}
	// The held answer is served even if the prompt has changed since: it
	// was checked when written and is checked again now. Only a new answer
	// is keyed on the prompt in force.
	t := *prior.Template
	t.ShapeDigest = built.shape
	o, ok := fromTemplate(rd, built, t, ai.ExplanationFromTemplate)
	if !ok {
		return DecisionExplanationOutcome{}, none
	}
	return o, nil
}

// checkAndFill checks a model's text against the decision it is to explain and
// fills its placeholders from that decision's stored strings. The text passed
// the status, citation and length checks already. Now the text itself: no
// fabricated label, no advice wording, no digit outside a placeholder, no
// placeholder we did not offer, no raw code such as CUSTOMER_CHARGE, and no
// text that references no rule at all, and no rule the decision records as out
// of scope, zero rated or exempt said to be charged to the customer. Only then
// are the figures put in.
func checkAndFill(text string, rd RecordedDecision, built decisionExplanationInput) (string, bool) {
	labels := decisionLabels(rd)
	outside := placeholderRE.ReplaceAllString(text, " ")
	if hasFabricatedClaim(outside, labels) || hasAdviceWording(outside) || hasRawCode(outside, labels) || hasForeignID(outside, labels) ||
		hasChargeOnAZeroReasonRule(text, rd) {
		return "", false
	}
	filled, ok := fillPlaceholders(text, built.values)
	if !ok || hasEmptyClaim(text, labels) {
		return "", false
	}
	return filled, true
}

// fromTemplate explains a decision from a held template, with no model call.
// The template's shape matched, so the labels and placeholder names it was
// checked against are this decision's too; it is checked again all the same,
// and filled from this decision's figures only.
func fromTemplate(rd RecordedDecision, built decisionExplanationInput, t ai.ExplanationTemplate, source ai.ExplanationSource) (DecisionExplanationOutcome, bool) {
	if t.ShapeDigest != built.shape {
		return DecisionExplanationOutcome{}, false
	}
	filled, ok := checkAndFill(t.Text, rd, built)
	if !ok {
		return DecisionExplanationOutcome{}, false
	}
	return DecisionExplanationOutcome{
		DecisionID: rd.Record.DecisionID, Status: ExplanationAnswered, Explanation: filled,
		CitedIDs: []string{rd.Record.DecisionID.String()}, ValidatorVersion: t.ValidatorVersion,
		Provenance: t.Provenance, HasProvenance: true, Source: source,
	}, true
}

// record keeps an outcome as the decision's next attempt. An outcome the AI
// plane could not reach is not kept: it says nothing about the decision, and
// the next attempt should try again.
func (s *DecisionExplanationService) record(ctx context.Context, o DecisionExplanationOutcome, shape string) error {
	if s.store == nil || slices.Contains(reviewWithoutAI, o.ReviewReason) {
		return nil
	}
	e := ai.StoredExplanation{
		DecisionID: o.DecisionID, UseCase: ExplainDecisionUseCase, Status: string(o.Status), ReviewReason: o.ReviewReason,
		Source: o.Source, RequestShape: shape, RecordedAt: s.clock.Now().UTC(),
	}
	if o.Status == ExplanationAnswered {
		e.ShapeDigest = shape
	}
	return s.store.Append(ctx, e)
}

// decisionExplanationInput is the model's input and the values that fill the
// placeholders it may use.
type decisionExplanationInput struct {
	value  canonical.Value
	values map[string]string
	// shape is the digest of value with the decision id left out, and of
	// the prompt in force: every label and placeholder name the model is
	// sent, and which prompt it is sent under. Two decisions with one shape
	// send the model one request under one prompt.
	shape string
}

// decisionShapeVersion is part of every shape digest. Change it when what the
// input carries changes, so no template written for the old input is used.
const decisionShapeVersion = "decision-rules/1"

// buildDecisionExplanationInput builds the canonical JSON the model is given:
// the P0 labels of the decision's rules, and the NAMES of the placeholders it
// may write, never their values. The second result is false for a decision with
// no document, or one with too many components.
func buildDecisionExplanationInput(rd RecordedDecision, promptKey string) (decisionExplanationInput, bool) {
	doc := rd.Result.Document
	if doc == nil {
		return decisionExplanationInput{}, false
	}
	n := 0
	for _, it := range doc.Items {
		n += len(it.Components)
	}
	if n > maxExplainedComponents {
		return decisionExplanationInput{}, false
	}

	values := map[string]string{}
	set := func(name, v string) {
		if v != "" {
			values[name] = v
		}
	}
	// The stored strings, as the engine wrote them. No parsing, no arithmetic.
	set("currency", string(doc.Currency))
	set("bundle_id", rd.Record.BundleID)
	if t := doc.Totals; t != nil {
		set("net", t.Net.CanonicalString())
		set("customer_tax", t.CustomerTax.CanonicalString())
		set("customer_total", t.CustomerTotal.CanonicalString())
		set("provider_accrual", t.ProviderAccrual.CanonicalString())
		set("reverse_charge", t.ReverseCharge.CanonicalString())
	}

	var items []canonical.Value
	ref := 0
	for _, it := range doc.Items {
		var comps []canonical.Value
		for _, c := range it.Components {
			ref++
			p := fmt.Sprintf("c%d", ref)
			set(p+"_id", c.ID)
			// A rule's name is a label the model is sent anyway, but it can
			// hold a digit ("excise tax (§186-e)"), which the model may never
			// write. It names the rule by this placeholder instead.
			set(p+"_name", c.Name)
			set(p+"_version", c.Version)
			set(p+"_rate", c.Rate)
			if c.Base != nil {
				set(p+"_base", c.Base.CanonicalString())
			}
			set(p+"_amount", c.Amount.CanonicalString())
			set(p+"_charged", c.Charged.CanonicalString())
			f := []canonical.Field{canonical.F("ref", canonical.String(p))}
			f = labelField(f, "id", c.ID)
			f = labelField(f, "version", c.Version)
			f = labelField(f, "regime", c.Regime)
			f = labelField(f, "authority", c.Authority)
			f = labelField(f, "taxType", c.TaxType)
			f = labelField(f, "name", c.Name)
			f = labelField(f, "treatment", c.Treatment)
			f = append(f, canonical.F("inclusive", canonical.Bool(c.Inclusive)))
			f = labelField(f, "rateKind", c.RateKind)
			f = labelField(f, "unit", c.Unit)
			f = labelField(f, "legalReason", c.LegalReason)
			comps = append(comps, canonical.Object(f...))
		}
		f := []canonical.Field{}
		f = labelField(f, "service", it.Service)
		f = labelField(f, "state", it.State)
		f = labelField(f, "reasonCode", it.Reason)
		f = labelField(f, "situsRule", it.SitusRule)
		f = labelField(f, "situsOutcome", it.SitusOutcome)
		f = labelField(f, "regime", it.Regime)
		f = labelField(f, "customerRole", it.CustomerRole)
		f = labelField(f, "supply", it.Supply)
		if len(it.NeededEvidence) > 0 {
			ev := make([]canonical.Value, len(it.NeededEvidence))
			for i, e := range it.NeededEvidence {
				ev[i] = canonical.String(e)
			}
			f = append(f, canonical.F("neededEvidence", canonical.Array(ev...)))
		}
		f = append(f, canonical.F("components", canonical.Array(comps...)))
		items = append(items, canonical.Object(f...))
	}

	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	ph := make([]canonical.Value, len(names))
	for i, name := range names {
		ph[i] = canonical.String(name)
	}

	var row []canonical.Field
	row = labelField(row, "outcome", string(rd.Record.Outcome))
	row = labelField(row, "reasonCode", string(rd.Record.Reason))
	row = labelField(row, "bundleId", rd.Record.BundleID)
	row = labelField(row, "state", doc.State)
	row = labelField(row, "priceMode", doc.PriceMode)
	row = append(row,
		canonical.F("items", canonical.Array(items...)),
		canonical.F("placeholders", canonical.Array(ph...)),
	)
	shape, err := canonical.Sum(canonical.Object(
		canonical.F("shape", canonical.String(decisionShapeVersion)),
		canonical.F("prompt", canonical.String(promptKey)),
		canonical.F("row", canonical.Object(row...)),
	))
	if err != nil {
		return decisionExplanationInput{}, false
	}
	withID := append([]canonical.Field{canonical.F("id", canonical.String(rd.Record.DecisionID.String()))}, row...)
	return decisionExplanationInput{
		value: canonical.Object(
			canonical.F("kind", canonical.String("decision-rules")),
			canonical.F("rows", canonical.Array(canonical.Object(withID...))),
		),
		values: values,
		shape:  shape.String(),
	}, true
}

// labelField adds a P0 label to a row when it has one.
func labelField(fields []canonical.Field, name, value string) []canonical.Field {
	if value == "" {
		return fields
	}
	return append(fields, canonical.F(name, canonical.String(value)))
}

// decisionLabels extracts the lowercased label values present in the decision:
// outcome, reason, bundleId, state, priceMode, and every field the model is
// sent from items and components.
func decisionLabels(rd RecordedDecision) map[string]bool {
	labels := map[string]bool{}
	add := func(v string) {
		if v != "" {
			labels[strings.ToLower(v)] = true
		}
	}
	add(string(rd.Record.Outcome))
	add(string(rd.Record.Reason))
	add(rd.Record.BundleID)
	doc := rd.Result.Document
	if doc == nil {
		return labels
	}
	add(doc.State)
	add(doc.PriceMode)
	for _, it := range doc.Items {
		add(it.Service)
		add(it.State)
		add(it.Reason)
		add(it.SitusRule)
		add(it.SitusOutcome)
		add(it.CustomerRole)
		add(it.Supply)
		add(it.Regime)
		for _, ne := range it.NeededEvidence {
			add(ne)
		}
		for _, c := range it.Components {
			add(c.ID)
			add(c.Version)
			add(c.Regime)
			add(c.Authority)
			add(c.TaxType)
			add(c.Name)
			add(c.Treatment)
			add(c.RateKind)
			add(c.Unit)
			add(c.LegalReason)
		}
	}
	return labels
}
