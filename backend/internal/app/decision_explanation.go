package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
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
}

// NewDecisionExplanationService wires the service.
func NewDecisionExplanationService(models port.ModelGateway, decisions DecisionReader) *DecisionExplanationService {
	return &DecisionExplanationService{models: models, decisions: decisions}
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
	out := DecisionExplanationOutcome{DecisionID: rd.Record.DecisionID}
	built, ok := buildDecisionExplanationInput(rd)
	if !ok {
		out.Status, out.ReviewReason = ExplanationReviewRequired, ai.ReasonExplanationNotSupported
		return out, nil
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
	if a.status == ExplanationAnswered {
		// The answer passed the status, citation and length checks. Now the
		// text itself: no digit outside a placeholder, no placeholder we did
		// not offer. Only then are the figures put in.
		filled, ok := fillPlaceholders(a.explanation, built.values)
		if !ok {
			a = unusableAnswer()
		} else {
			a.explanation = filled
		}
	}
	out.Status, out.ReviewReason = a.status, a.reason
	out.Explanation, out.CitedIDs, out.ValidatorVersion = a.explanation, a.cited, a.validator
	out.Provenance, out.HasProvenance = ext.Provenance(), true
	return out, nil
}

// decisionExplanationInput is the model's input and the values that fill the
// placeholders it may use.
type decisionExplanationInput struct {
	value  canonical.Value
	values map[string]string
}

// buildDecisionExplanationInput builds the canonical JSON the model is given:
// the P0 labels of the decision's rules, and the NAMES of the placeholders it
// may write, never their values. The second result is false for a decision with
// no document, or one with too many components.
func buildDecisionExplanationInput(rd RecordedDecision) (decisionExplanationInput, bool) {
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

	row := []canonical.Field{canonical.F("id", canonical.String(rd.Record.DecisionID.String()))}
	row = labelField(row, "outcome", string(rd.Record.Outcome))
	row = labelField(row, "reasonCode", string(rd.Record.Reason))
	row = labelField(row, "bundleId", rd.Record.BundleID)
	row = labelField(row, "state", doc.State)
	row = labelField(row, "priceMode", doc.PriceMode)
	row = append(row,
		canonical.F("items", canonical.Array(items...)),
		canonical.F("placeholders", canonical.Array(ph...)),
	)
	return decisionExplanationInput{
		value: canonical.Object(
			canonical.F("kind", canonical.String("decision-rules")),
			canonical.F("rows", canonical.Array(canonical.Object(row...))),
		),
		values: values,
	}, true
}

// labelField adds a P0 label to a row when it has one.
func labelField(fields []canonical.Field, name, value string) []canonical.Field {
	if value == "" {
		return fields
	}
	return append(fields, canonical.F(name, canonical.String(value)))
}

var placeholderRE = regexp.MustCompile(`\{([^{}]*)\}`)

// fillPlaceholders returns the model's text with each {name} replaced by its
// stored value, and false when the text cannot be used: a placeholder that was
// not offered, a stray brace, or any digit outside a placeholder. The check is
// on the text as the model wrote it; the values go in afterwards and are never
// scanned again. Numbers written in English words are refused too (see
// hasNumberWord); a number in another language is not caught, which is why the
// text is advisory and sits beneath the exact figures.
func fillPlaceholders(text string, values map[string]string) (string, bool) {
	for _, m := range placeholderRE.FindAllStringSubmatch(text, -1) {
		if _, ok := values[m[1]]; !ok {
			return "", false
		}
	}
	outside := placeholderRE.ReplaceAllString(text, "")
	if strings.ContainsAny(outside, "{}") {
		return "", false
	}
	for _, r := range outside {
		// Any numeric character, not only 0-9: other scripts' digits,
		// superscripts and vulgar fractions are numbers too.
		if unicode.IsNumber(r) {
			return "", false
		}
	}
	if hasNumberWord(outside) {
		return "", false
	}
	filled := placeholderRE.ReplaceAllStringFunc(text, func(m string) string { return values[m[1:len(m)-1]] })
	if len(filled) > maxExplanationBytes {
		return "", false
	}
	return filled, true
}

// numberWords are the English words that state a quantity: zero to twenty, the
// tens, and the scale words, with their plurals, plus the words for a share
// ("percent", "per cent" -- its "cent" -- and "cents"). A compound such as
// "forty-two" or "forty two" is caught by its parts. Whole words only, so
// "central" and "tenant" are not flagged.
var numberWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`zero one two three four five six seven eight nine ten eleven twelve thirteen
		fourteen fifteen sixteen seventeen eighteen nineteen twenty thirty forty fifty sixty seventy eighty ninety
		hundred hundreds thousand thousands million millions billion billions percent percentage cent cents`) {
		m[w] = true
	}
	return m
}()

// hasNumberWord reports whether text, with its placeholders already removed,
// contains a number word. Words are runs of letters, so a hyphen or an
// apostrophe ends one.
func hasNumberWord(text string) bool {
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if numberWords[strings.ToLower(w)] {
			return true
		}
	}
	return false
}
