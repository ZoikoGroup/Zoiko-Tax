package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway/gatewaytest"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/privacy"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
)

// The decision explanation service. Every test runs the real gateway.Client over
// gatewaytest.Fake, so the policy gate, the breaker and the provenance check are
// the real ones. Synthetic decisions only.

// The stored strings the figures must come from. None of them may reach the model.
const (
	dNet, dTax, dTotal, dRate, dBase = "40.00", "3.20", "43.20", "0.08", "40.00"
	dJurisdiction                    = "jurisdiction:xt"
	dSeller, dCustomer               = "TELCO-A", "CUST-1"
	dDetail                          = "RAW 40.00 -> 3.20 under HALF_UP"
	dEmittedText                     = "EMITTED-TEXT-MARKER"
)

type decisionReaderStub struct {
	rd app.RecordedDecision
	// scoped, when true, reads under the session's tenant like the store.
	scoped bool
}

func (r decisionReaderStub) Decision(ctx context.Context, did id.DecisionID) (app.RecordedDecision, error) {
	if r.scoped {
		sc, _ := security.From(ctx)
		if r.rd.Record.TenantID != sc.Tenant() || r.rd.Record.DecisionID != did {
			return app.RecordedDecision{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "not found")
		}
	}
	return r.rd, nil
}

func syntheticDecision(t *testing.T, tenant id.TenantID) app.RecordedDecision {
	t.Helper()
	usd := fiscal.Currency("USD")
	m := func(s string) fiscal.Money { return fiscaltest.Money(t, s, usd) }
	base := m(dBase)
	did := id.NewDecisionID(uuid.Must(uuid.NewV7()))
	return app.RecordedDecision{
		Record: evidence.Record{
			DecisionID: did, TenantID: tenant, BusinessKey: "INV-SECRET-REF", Outcome: "ADVISORY", Reason: "NOT_AUTHORITATIVE",
			BundleID: "training-telecom-2026.10", EventTime: time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC),
		},
		Result: evidence.Result{
			Document: &taxation.Result{
				State: "RESOLVED", Reason: "NOT_AUTHORITATIVE", Currency: usd, PriceMode: "EXCLUSIVE",
				ProfileVersion: "2026.10.1", GraphVersion: "training-2026.10",
				Totals: &taxation.Totals{
					Net: m(dNet), CustomerTax: m(dTax), CustomerTotal: m(dTotal), ProviderAccrual: m("0.00"), ReverseCharge: m("0.00"),
				},
				Items: []taxation.ItemResult{{
					Key: "voice-line-key", Line: "voice", SKU: "SKU-7", Service: "MOBILE_VOICE", Amount: m(dNet), State: "RESOLVED",
					SitusOutcome: "DOMESTIC", SitusRule: "training-consumer", Applicable: []string{dJurisdiction},
					PlaceOfSupply: dJurisdiction, CustomerRole: "B2C", Supply: "SERVICE", Regime: "regime:xt-training",
					Components: []taxation.ComponentResult{{
						ID: "xt.voice-tax", Version: "2026-01-01", Regime: "regime:xt-training", Jurisdiction: dJurisdiction,
						Authority: "authority:xt-revenue", TaxType: "TELECOM_TAX", Name: "XT voice tax", Treatment: "CUSTOMER_CHARGE",
						RateKind: "AD_VALOREM", Rate: dRate, Base: &base, Raw: m(dTax), Amount: m(dTax), Charged: m(dTax),
						Source: "SRC-ZOIKO-TRAINING-0001", Citation: "Training rule: 8% of the voice base.",
					}},
				}},
				Trace: []taxation.Step{{Item: "voice-line-key", Step: "ROUND", Detail: dDetail}},
			},
			Emitted: nil,
		},
	}
}

func decisionPolicy(t *testing.T) ai.Policy {
	t.Helper()
	p, err := ai.NewPolicy([]ai.UseCasePolicy{{
		UseCase: app.ExplainDecisionUseCase, Owner: "lane-l",
		MaxAuthority: ai.AuthorityOutcomeA1, MaxRiskTier: ai.RiskTierT1,
		PermittedRegions: []string{explainCell}, PermittedDataClasses: []privacy.Class{privacy.P0},
	}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type decisionRig struct {
	svc       *app.DecisionExplanationService
	transport *gatewaytest.Fake
	rd        app.RecordedDecision
}

func newDecisionRig(t *testing.T, text string) *decisionRig {
	t.Helper()
	return newDecisionRigFor(t, text, nil)
}

// newDecisionRigFor is newDecisionRig with the decision changed first.
func newDecisionRigFor(t *testing.T, text string, change func(*app.RecordedDecision)) *decisionRig {
	t.Helper()
	rd := syntheticDecision(t, tenantID)
	if change != nil {
		change(&rd)
	}
	transport := &gatewaytest.Fake{Reply: decisionReply(rd.Record.DecisionID.String(), text)}
	client := explainClient(t, transport, decisionPolicy(t), explainCell, nil)
	return &decisionRig{svc: app.NewDecisionExplanationService(client, decisionReaderStub{rd: rd, scoped: true}), transport: transport, rd: rd}
}

func decisionReply(decisionID, text string) gateway.Reply {
	r := goodRouting()
	r.PromptProfile = "prompt:explain-decision-rules-v1"
	r.Fields = map[string]string{
		"status": "ANSWERED", "cited_ids": `["` + decisionID + `"]`, "validator_version": "decision_rules_guard@1", "explanation": text,
	}
	return r
}

func (r *decisionRig) explain(ctx context.Context) (app.DecisionExplanationOutcome, error) {
	return r.svc.Explain(ctx, r.rd.Record.DecisionID)
}

var placeholderListRE = regexp.MustCompile(`"placeholders":\[[^\]]*\]`)

const goodTemplate = "The {c1_id} rule applied a rate of {c1_rate} to a base of {c1_base}, charging {c1_amount} {currency}; " +
	"net {net}, tax {customer_tax}, customer total {customer_total} under bundle {bundle_id}."

func TestAFilledExplanationCarriesTheStoredFiguresAndTheModelsWords(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	o, err := rig.explain(as(security.RoleAnalyst))
	if err != nil {
		t.Fatal(err)
	}
	want := "The xt.voice-tax rule applied a rate of 0.08 to a base of 40.00, charging 3.20 USD; " +
		"net 40.00, tax 3.20, customer total 43.20 under bundle training-telecom-2026.10."
	if o.Status != app.ExplanationAnswered || o.ReviewReason != "" || o.Explanation != want {
		t.Fatalf("outcome = %+v\nwant text %q", o, want)
	}
	if len(o.CitedIDs) != 1 || o.CitedIDs[0] != rig.rd.Record.DecisionID.String() || o.DecisionID != rig.rd.Record.DecisionID {
		t.Fatalf("cited = %v", o.CitedIDs)
	}
	if !o.HasProvenance || o.Provenance.UseCase != app.ExplainDecisionUseCase {
		t.Fatalf("provenance = %+v", o.Provenance)
	}
	// The decision that was read is not touched: the explanation goes nowhere near it.
	if got := rig.rd.Result.Document.Totals.CustomerTotal.CanonicalString(); got != dTotal {
		t.Fatalf("the stored total is now %q", got)
	}
}

func TestPlaceholdersWithNoValueAreNotOffered(t *testing.T) {
	// A decision that is not RESOLVED has no totals; a component without a base has no base.
	rig := newDecisionRig(t, "Net is {net}.")
	rig.rd.Result.Document.Totals = nil
	rig.svc = app.NewDecisionExplanationService(
		explainClient(t, rig.transport, decisionPolicy(t), explainCell, nil), decisionReaderStub{rd: rig.rd, scoped: true})
	o, err := rig.explain(as(security.RoleAnalyst))
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
		t.Fatalf("outcome = %+v, want the unoffered {net} refused", o)
	}
}

func TestATextWithAnUnknownPlaceholderOrAStrayBraceIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"unknown name":     "The tax is {tax_total}.",
		"component absent": "The second rule gave {c2_amount}.",
		"empty name":       "The tax is {}.",
		"nested":           "The tax is {{net}}.",
		"open brace":       "The tax is {net.",
		"close brace":      "The tax is net}.",
		"case differs":     "The tax is {NET}.",
		"padded":           "The tax is { net }.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleOperator))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable ||
				o.Explanation != "" || len(o.CitedIDs) != 0 {
				t.Fatalf("outcome = %+v, want REVIEW_REQUIRED / unusable with no text", o)
			}
		})
	}
}

func TestADigitOutsideAPlaceholderIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"a figure":                      "The tax is 3.20 in all.",
		"a figure by itself":            "3",
		"a digit in a word":             "Rule2 applied.",
		"after a placeholder":           "Tax {customer_tax}0 in all.",
		"a digit beside a percent sign": "The rate is 8% of {net}.", // refused for the 8; the sign alone is tested below
		"arabic-indic digit":            "The tax is ٣ in all.",
		"a superscript":                 "The base is {net}².",
		"a vulgar fraction":             "About ½ of {net}.",
		"a roman numeral":               "Rule Ⅳ applied.",
		"a fullwidth digit":             "The tax is ３ in all.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the digit refused", o)
			}
		})
	}
}

// A number written in English words is refused as a digit is: the model may not
// state a quantity, only name a placeholder.
func TestANumberWordOutsideAPlaceholderIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"zero":                "The rule charged zero tax.",
		"a small number":      "Rule applied for one line.",
		"a teen":              "Applied to thirteen items.",
		"a ten":               "A rate of eighty on {net}.",
		"ninety":              "Ninety of {net} applied.",
		"hundred":             "A hundred of them.",
		"thousand":            "Over a thousand lines.",
		"million":             "Millions of lines.",
		"hyphenated":          "The tax is forty-two in all.",
		"spaced":              "The tax is forty two in all.",
		"capitalised":         "TWENTY applied.",
		"percent":             "The rate is a percent of {net}.",
		"per cent":            "Eight per cent of {net}.",
		"cent":                "A cent was added.",
		"cents":               "Cents were added.",
		"after a placeholder": "Tax {customer_tax} and fifty more.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the number word refused", o)
			}
		})
	}
}

// A percent sign states a rate as the word "percent" does, and it holds no digit
// for the digit check to find, so it is refused on its own account.
func TestAPercentSignAloneIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"after a placeholder":    "A rate of {c1_amount}% applies.",
		"with a space":           "A rate of {c1_amount} % applies.",
		"on its own":             "voice tax % {c1_amount}",
		"fullwidth percent sign": "voice tax {c1_amount}\uFF05 applies.",
		"per mille":              "voice tax {c1_amount}\u2030 applies.",
		"per ten thousand":       "voice tax {c1_amount}\u2031 applies.",
		"arabic percent sign":    "voice tax {c1_amount}\u066A applies.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the percent sign refused", o)
			}
		})
	}
}

// A control character is refused wherever it stands; only the line break is
// kept, because the screen draws one line per service family.
func TestAControlCharacterIsRefusedButALineBreakIsKept(t *testing.T) {
	for name, text := range map[string]string{
		"tab":             "voice\ttax {c1_amount}",
		"carriage return": "voice\rtax {c1_amount}",
		"crlf":            "voice\r\ntax {c1_amount}",
		"nul":             "voice\x00tax {c1_amount}",
		"start of header": "voice\x01tax {c1_amount}",
		"backspace":       "voice\x08tax {c1_amount}",
		"vertical tab":    "voice\x0btax {c1_amount}",
		"form feed":       "voice\x0ctax {c1_amount}",
		"shift out":       "voice\x0etax {c1_amount}",
		"unit separator":  "voice\x1ftax {c1_amount}",
		"escape":          "voice\x1btax {c1_amount}",
		"delete":          "voice\x7ftax {c1_amount}",
		"first c1":        "voice\u0080tax {c1_amount}",
		"next line":       "voice\u0085tax {c1_amount}",
		"last c1":         "voice\u009ftax {c1_amount}",
		"inside a name":   "{c1_id}\x01 applied",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the control character refused", o)
			}
		})
	}
	t.Run("line breaks pass and come back unchanged", func(t *testing.T) {
		text := "Summary: net {net}\nvoice: the rule {c1_id}, {c1_amount}\n\ndata: the rule {c1_id}"
		rig := newDecisionRig(t, text)
		o, err := rig.explain(as(security.RoleAnalyst))
		if err != nil {
			t.Fatal(err)
		}
		if o.Status != app.ExplanationAnswered || strings.Count(o.Explanation, "\n") != 3 {
			t.Fatalf("outcome = %+v, want the text answered with its 3 line breaks", o)
		}
	})
}

// A character with no width, such as a zero-width space, is dropped before the
// words are read, so it cannot split a number word into harmless pieces. The
// text that is returned is not changed by this.
func TestAnInvisibleCharacterInsideANumberWordIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"zero-width space":      "A rate of t\u200Bwo on {net}.",
		"zero-width joiner":     "A rate of tw\u200Do on {net}.",
		"zero-width non-joiner": "A rate of th\u200Cree on {net}.",
		"soft hyphen":           "A rate of f\u00ADive on {net}.",
		"byte order mark":       "A rate of \uFEFFeight on {net}.",
		"word joiner":           "A rate of fo\u2060ur on {net}.",
		"combining mark":        "A rate of t\u0301wo on {net}.",
		"enclosing mark":        "A rate of o\u20DD" + "ne on {net}.",
		"inside percent":        "A per\u200Bcent on {net}.",
		"inside a percent word": "The perc\u200Bent applies to {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the hidden number word refused", o)
			}
		})
	}
}

// Dropping invisible characters is only for reading the words: ordinary wording
// that carries one is answered, and comes back exactly as written.
// An invisible character between two words must not join them into something
// that is no longer a number word: the words are read both as written and with
// the invisible characters dropped.
func TestAnInvisibleCharacterBesideANumberWordDoesNotHideIt(t *testing.T) {
	for name, text := range map[string]string{
		"zero-width space between two number words": "The rule two\u200Bthree applies to {net}.",
		"zero-width space inside a scale phrase":    "The rule one\u200Bhundred applies to {net}.",
		"zero-width space after an ordinary word":   "The rule the\u200Btwo applies to {net}.",
		"soft hyphen inside zero-rated":             "The data is zero\u00ADrated on {net}.",
		"combining mark after an ordinary word":     "The rule the\u0301two applies to {net}.",
		"combining mark inside a scale phrase":      "The rule one\u0301hundred applies to {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the number word refused", o)
			}
		})
	}
}

// "zero-rated" is a tax treatment, not a figure the model wrote, so exactly that
// phrase (hyphen or one space, any case, a whole word on both sides) is let
// through, as the gateway does. Every other number word is still refused. Each
// text carries a placeholder so the "names no rule" check is not what decides.
func TestZeroRatedIsAllowedAndEveryOtherNumberWordIsStillRefused(t *testing.T) {
	for name, text := range map[string]string{
		"hyphen":        "The data service is zero-rated on {net}.",
		"space":         "Zero rated for data on {net}.",
		"capitals":      "ZERO-RATED on {net}.",
		"mixed case":    "The rule is Zero-Rated on {net}.",
		"at the end":    "{net} is zero-rated",
		"twice":         "Zero-rated data, and zero rated voice, on {net}.",
		"with a figure": "{c1_id} is zero-rated on {net}, charged {c1_amount}.",
		// "nonzero" is one word and not a number word, so this never was refused;
		// the gateway lets it through too. It is pinned here so a change is seen.
		"nonzero-rated is not a number word": "The data is nonzero-rated on {net}.",
	} {
		t.Run("answered/"+name, func(t *testing.T) {
			rig := newDecisionRigFor(t, text, zeroRatedDecision)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want zero-rated answered", o)
			}
		})
	}
	for name, text := range map[string]string{
		"zero alone":                "A charge of zero on {net}.",
		"zero then another word":    "Zero charge on {net}.",
		"zero-rated then a number":  "The data is zero-rated two on {net}.",
		"zero-rated hyphen number":  "The data is zero-rated-two on {net}.",
		"number then zero-rated":    "The data is two zero-rated on {net}.",
		"zero-rated and zero":       "The data is zero-rated and zero on {net}.",
		"not the full word":         "The data is zero-rate on {net}.",
		"followed by a letter":      "The data is zero-ratedtwo on {net}.",
		"followed by a letter, end": "The data is zero-rated" + "s on {net}.",
		"two spaces":                "The data is zero  rated on {net}.",
		"underscore":                "The data is zero_rated on {net}.",
		"soft hyphen":               "The data is zero\u00ADrated on {net}.",
		"zero-width space":          "The data is zero\u200Brated on {net}.",
		"zero-width space after":    "The data is zero-rated\u200Btwo on {net}.",
		"percent beside it":         "The data is zero-rated percent on {net}.",
		"placeholder inside":        "The data is zero-{net}rated here.",
		"placeholder before hyphen": "The data is zero{net}-rated here.",
		"placeholder inside two":    "A rate of t{net}wo on {net}.",
	} {
		t.Run("refused/"+name, func(t *testing.T) {
			rig := newDecisionRigFor(t, text, zeroRatedDecision)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the number word refused", o)
			}
		})
	}
}

// The prompt asks for plain words. A raw code such as CUSTOMER_CHARGE in the
// sentence looks like a leak on the screen, so it is refused: a word with an
// underscore between its letters, in any case, and the decision's own one-word
// enum values written in capitals. Plain words and the ids written through a
// placeholder are not touched. The rig's decision is a voice line with a
// CUSTOMER_CHARGE component and the state RESOLVED.
func TestARawCodeInTheSentenceIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"treatment code":        "The rule is CUSTOMER_CHARGE on {net}.",
		"code not in decision":  "PROVIDER_COST for {c1_id}",
		"two service codes":     "MOBILE_VOICE and MOBILE_DATA on {net}",
		"rate kind code":        "AD_VALOREM on {net}",
		"zero rated code":       "ZERO_RATED on {net}",
		"reverse charge code":   "REVERSE_CHARGE on {net}",
		"tax type code":         "{c1_id} is a TELECOM_TAX on {net}.",
		"mixed case code":       "Customer_Charge on {net}",
		"lower case code":       "customer_charge on {net}",
		"code in a bracket":     "The rule {c1_id} (treatment: CUSTOMER_CHARGE) applied on {net}.",
		"one-word enum value":   "The state is RESOLVED on {net}.",
		"enum value, one word":  "The decision is RESOLVED for {c1_id}.",
		"zero-width after":      "The rule is CUSTOMER\u200B_CHARGE on {net}.",
		"zero-width before":     "The rule is CUSTOMER_\u200BCHARGE on {net}.",
		"soft hyphen":           "The rule is CUSTOMER_CH\u00ADARGE on {net}.",
		"combining mark":        "The rule is CUSTOMER_C\u0301HARGE on {net}.",
		"inside a one-word one": "The state is RESOLV\u200BED on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the raw code refused", o)
			}
		})
	}
}

// zeroRatedDecision gives the rig's rule the legal reason ZERO_RATED and adds a
// second rule that is a PROVIDER_COST, as a real voice line has, so that saying
// "zero-rated" or "a cost to the provider" is a claim the decision supports.
func zeroRatedDecision(rd *app.RecordedDecision) {
	it := &rd.Result.Document.Items[0]
	it.Components[0].LegalReason = "ZERO_RATED"
	second := it.Components[0]
	second.ID, second.Name, second.Treatment, second.LegalReason = "xt.sector-contribution", "XT sector contribution", "PROVIDER_COST", ""
	it.Components = append(it.Components, second)
}

func TestPlainWordsAreNotRefusedAsRawCodes(t *testing.T) {
	for name, text := range map[string]string{
		"zero-rated":                "The data service is zero-rated on {net}.",
		"cost to the provider":      "The sector contribution is a cost to the provider {c1_id}.",
		"customer charge in words":  "The {c1_id} customer charge applied to the mobile voice line on {net}.",
		"label words in lower case": "The decision is resolved and domestic, the customer is a consumer and the supply a service, with the seller recorded.",
		"capitals that are a name":  "The XT voice tax {c1_id} applied on {net}.",
		"an enum value, mixed case": "The state is Resolved on {net}.",
		"underscores at the edges":  "The rule {c1_id} was _charged_ on {net}.",
		"a lone underscore":         "The rule {c1_id} applied _ on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRigFor(t, text, zeroRatedDecision)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want the plain wording answered", o)
			}
		})
	}

	// "Charged to the customer" is plain wording for a rule that is charged; the rig's
	// zero-rated rule is not one (see decision_explanation_reason_test.go).
	for name, text := range map[string]string{
		"voice tax in plain words": "The voice tax {c1_id} was charged to the customer on {net}.",
		"capitalised sentence":     "Voice tax {c1_id} was charged to the Customer on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			o, err := newDecisionRig(t, text).explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want the plain wording answered", o)
			}
		})
	}
}

// The model is told to write plain words, so a claim about the customer, the
// supply, the legal reason, the treatment or the kind of rate can come as plain
// English and not as a label. A plain word for a value this decision does not
// have is as fabricated as the label would be. The rig's decision is a B2C
// customer, an AD_VALOREM CUSTOMER_CHARGE rule, no legal reason, with the
// situs outcome DOMESTIC and the ids regime:xt-training, authority:xt-revenue,
// training-consumer and xt.voice-tax.
func TestAPlainWordForAValueTheDecisionLacksIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"business customer":           "The {c1_id} rule applied to a business customer on {net}.",
		"business customers":          "The {c1_id} rule applied to business customers on {net}.",
		"business buyer":              "The {c1_id} rule applied to the business buyer on {net}.",
		"business to business":        "This is a business-to-business sale, {c1_id}, on {net}.",
		"cross-border":                "A cross-border supply, {c1_id}, on {net}.",
		"cross border":                "A cross border supply, {c1_id}, on {net}.",
		"international":               "An international sale, {c1_id}, on {net}.",
		"foreign":                     "The foreign buyer paid the {c1_id} rule on {net}.",
		"overseas":                    "An overseas sale, {c1_id}, on {net}.",
		"zero-rated":                  "The {c1_id} rule is zero-rated on {net}.",
		"out of scope":                "The sale is out of scope for {c1_id} on {net}.",
		"tax-free":                    "The sale is tax-free under {c1_id} on {net}.",
		"exempted":                    "The sale was exempted by {c1_id} on {net}.",
		"cost to the provider":        "The {c1_id} rule is a cost to the provider on {net}.",
		"self-assessed":               "The {c1_id} rule was self-assessed on {net}.",
		"flat fee":                    "The {c1_id} rule is a flat fee on {net}.",
		"fixed charge":                "The {c1_id} rule is a fixed charge on {net}.",
		"insufficient evidence":       "There was insufficient evidence for {c1_id} on {net}.",
		"dataset defect":              "A dataset defect affected {c1_id} on {net}.",
		"zero-width inside a phrase":  "The {c1_id} rule applied to an inter\u200Bnational sale on {net}.",
		"zero-width inside business":  "The {c1_id} rule applied to a busi\u200Bness customer on {net}.",
		"soft hyphen inside consumer": "The {c1_id} rule applied to a cross-bor\u00ADder sale on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the fabricated plain-word claim refused", o)
			}
		})
	}
}

// Plain words that do state something the decision has, and neutral English,
// still pass.
func TestPlainWordsForValuesTheDecisionHasStillPass(t *testing.T) {
	for name, text := range map[string]string{
		"the customer is a consumer":   "The {c1_id} rule applied to the consumer on {net}.",
		"a retail customer is B2C":     "The {c1_id} rule applied to a retail customer on {net}.",
		"domestic":                     "A domestic supply, {c1_id}, on {net}.",
		"calculated from the base":     "The {c1_id} rule is calculated from the base amount on {net}.",
		"ad valorem in words":          "The {c1_id} rule is an ad valorem charge on {net}.",
		"charged to the customer":      "The {c1_id} rule was charged to the customer on {net}.",
		"business as a plain word":     "The business rules say the {c1_id} voice charge applies on {net}.",
		"private as a plain word":      "A private note: the {c1_id} rule applied on {net}.",
		"international as part":        "The {c1_id} rule applied to a voice service on {net}, with the Internationale label unchanged.",
		"negated claim":                "The {c1_id} rule is not a cost to the provider and it is not cross-border on {net}.",
		"negated flat":                 "The {c1_id} rule is not a flat fee on {net}.",
		"own regime id":                "The {c1_id} rule under regime:xt-training applied on {net}.",
		"own authority id":             "The {c1_id} rule of authority:xt-revenue applied on {net}.",
		"own component id":             "The rule xt.voice-tax applied on {net}.",
		"own situs rule in brackets":   "The {c1_id} rule (training-consumer) applied on {net}.",
		"a regime id in other case":    "The {c1_id} rule under Regime:XT-Training applied on {net}.",
		"a label then a colon":         "Summary: net {net}, voice: the rule {c1_id}.",
		"initials with dots":           "The {c1_id} rule applied to U.S. customers, e.g. voice, i.e. mobile, on {net}.",
		"a full stop at the end":       "The {c1_id} rule applied on {net}.",
		"a full stop and no space":     "The {c1_id} rule applied on {net}.The next line follows.",
		"etc. in a list":               "The {c1_id} rule, the voice tax, etc. applied on {net}.",
		"ellipsis":                     "The {c1_id} rule applied... on {net}.",
		"a colon before a placeholder": "Tax: {c1_amount}, rule: {c1_id}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want the wording to pass", o)
			}
		})
	}
}

// An id written out as an id must be one of this decision's own. A regime, an
// authority or a component of another decision, or one that does not exist, is
// refused. Ordinary punctuation is not an id.
func TestAnIdThatIsNotTheDecisionsOwnIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"other regime":              "The {c1_id} rule under regime:xq-training applied on {net}.",
		"invented regime":           "The {c1_id} rule under regime:made-up applied on {net}.",
		"other authority":           "The {c1_id} rule of authority:other-board applied on {net}.",
		"other component":           "The rule xt.data-tax applied on {net}.",
		"other component in a list": "The rules xt.voice-tax, xt.data-tax and {c1_id} applied on {net}.",
		"in brackets":               "The {c1_id} rule (regime:xq-training) applied on {net}.",
		"after a comma":             "The {c1_id} rule applied,regime:xq-training, on {net}.",
		"with a capital":            "The {c1_id} rule under Regime:XQ-Training applied on {net}.",
		"a url":                     "See www.example.com for {c1_id} on {net}.",
		"zero-width after colon":    "The {c1_id} rule under regime:\u200Bxq-training applied on {net}.",
		"zero-width inside id":      "The {c1_id} rule under regime:xq\u200B-training applied on {net}.",
		"soft hyphen in a dot id":   "The rule xt.da\u00ADta-tax applied on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the foreign id refused", o)
			}
		})
	}
}

// A digit is refused wherever it is, "zero-rated" or not.
func TestZeroRatedDoesNotLetADigitThrough(t *testing.T) {
	for name, text := range map[string]string{
		"digit beside it": "The data is zero-rated 0 on {net}.",
		"percent sign":    "The data is zero-rated at 0% on {net}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want it refused", o)
			}
		})
	}
}

func TestAnInvisibleCharacterInOrdinaryWordingIsReturnedAsWritten(t *testing.T) {
	text := "The tenant\u200B rule {c1_id} and the cafe\u0301 charge."
	rig := newDecisionRig(t, text)
	o, err := rig.explain(as(security.RoleAnalyst))
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != app.ExplanationAnswered || !strings.Contains(o.Explanation, "tenant\u200B rule") || !strings.Contains(o.Explanation, "cafe\u0301 charge") {
		t.Fatalf("outcome = %+v, want the text answered with its invisible characters kept", o)
	}
}

// Ordinary rule wording passes, including words that contain a number word.
func TestOrdinaryRuleWordingIsNotRefusedAsANumberWord(t *testing.T) {
	for name, text := range map[string]string{
		"rule wording":     "The rule {c1_id} applied as a customer charge under the telecom tax, with the regime and authority named in the decision.",
		"words inside":     "A {c1_id} with the central tenant authority, a bone, none, often honest, someone's money, and a phone service.",
		"ordinals":         "The first {c1_id} rule and the second applied, and the third did not.",
		"a hyphen":         "A well-known, ad-valorem rule {c1_id} applied.",
		"with figures":     "{c1_id} charged {c1_amount} {currency} on {net}, giving {customer_total}.",
		"quotes and stops": "It's the rule's treatment: customer charge; no other rule.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want the wording to pass", o)
			}
		})
	}
}

// A figure that is filled in is a digit, and it is never read as one: the check
// is on the model's words, before the fill.
func TestAFilledFigureIsNotRefusedForBeingADigit(t *testing.T) {
	rig := newDecisionRig(t, "Tax {customer_tax}.")
	o, err := rig.explain(as(security.RoleAnalyst))
	if err != nil || o.Status != app.ExplanationAnswered || o.Explanation != "Tax 3.20." {
		t.Fatalf("outcome = %+v, %v", o, err)
	}
}

func TestAFilledTextOverTheLimitIsRefused(t *testing.T) {
	// 4000 placeholders of 9 bytes is under the limit as written and over it once filled.
	rig := newDecisionRig(t, strings.Repeat("{bundle_id}", 400))
	o, err := rig.explain(as(security.RoleAnalyst))
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
		t.Fatalf("outcome = %+v, want the long text refused", o)
	}
}

func TestStatusAndCitationChecksStillApply(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	did := rig.rd.Record.DecisionID.String()
	foreign := uuid.Must(uuid.NewV7()).String()
	cases := map[string]map[string]string{
		"no status":      {"cited_ids": `["` + did + `"]`, "explanation": goodTemplate},
		"unknown status": {"status": "PASSED", "cited_ids": `["` + did + `"]`, "explanation": goodTemplate},
		"lower case":     {"status": "answered", "cited_ids": `["` + did + `"]`, "explanation": goodTemplate},
		"no citation":    {"status": "ANSWERED", "explanation": goodTemplate},
		"empty citation": {"status": "ANSWERED", "cited_ids": `[]`, "explanation": goodTemplate},
		"another id":     {"status": "ANSWERED", "cited_ids": `["` + foreign + `"]`, "explanation": goodTemplate},
		"one extra id":   {"status": "ANSWERED", "cited_ids": `["` + did + `","` + foreign + `"]`, "explanation": goodTemplate},
		"no text":        {"status": "ANSWERED", "cited_ids": `["` + did + `"]`},
		"blank text":     {"status": "ANSWERED", "cited_ids": `["` + did + `"]`, "explanation": " \n "},
		"too long":       {"status": "ANSWERED", "cited_ids": `["` + did + `"]`, "explanation": strings.Repeat("x", 8*1024+1)},
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			f := map[string]string{"reason_code": markerText, "reason": markerText}
			for k, v := range fields {
				f[k] = v
			}
			rig.transport.Reply = replyWith(f)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" || len(o.CitedIDs) != 0 {
				t.Fatalf("outcome = %+v", o)
			}
			if text, _ := json.Marshal(o); strings.Contains(string(text), markerText) {
				t.Fatal("model text reached the outcome")
			}
		})
	}
}

func TestAbstainedAndRefusedGiveNoTextAndOnlyFixedCodes(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	for status, want := range map[string]errs.ReasonCode{"ABSTAINED": ai.ReasonExplanationAbstained, "REFUSED": ai.ReasonExplanationRefused} {
		rig.transport.Reply = replyWith(map[string]string{
			"status": status, "cited_ids": `["` + rig.rd.Record.DecisionID.String() + `"]`, "explanation": goodTemplate, "reason": markerText,
		})
		o, err := rig.explain(as(security.RoleOperator))
		if err != nil {
			t.Fatal(err)
		}
		if o.Status != app.ExplanationAbstained || o.ReviewReason != want || o.Explanation != "" || len(o.CitedIDs) != 0 {
			t.Fatalf("%s: outcome = %+v", status, o)
		}
	}
}

func TestADegradedOrRefusingGatewayIsAnOutcomeOrTheGatewaysError(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	reader := decisionReaderStub{rd: rd, scoped: true}
	for name, c := range map[string]struct {
		transport gateway.Transport
		want      errs.ReasonCode
	}{
		"down":           {&gatewaytest.Fake{Err: downErr()}, gateway.ReasonGatewayUnavailable},
		"not configured": {gateway.Unconfigured{}, ai.ReasonGatewayNotConfigured},
	} {
		t.Run(name, func(t *testing.T) {
			svc := app.NewDecisionExplanationService(explainClient(t, c.transport, decisionPolicy(t), explainCell, nil), reader)
			o, err := svc.Explain(bounded(t), rd.Record.DecisionID)
			if err != nil || o.Status != app.ExplanationReviewRequired || o.ReviewReason != c.want || o.Explanation != "" || o.HasProvenance {
				t.Fatalf("outcome = %+v, %v", o, err)
			}
		})
	}
	rig := newDecisionRig(t, goodTemplate)
	rig.transport.Err = errs.New(errs.CategoryPolicy, ai.ReasonKillSwitchEngaged, "refused")
	if _, err := rig.explain(as(security.RoleOperator)); errs.ReasonOf(err) != ai.ReasonKillSwitchEngaged {
		t.Fatalf("err = %v, want the Gateway's kill-switch refusal", err)
	}
}

// The model is given labels and the NAMES of placeholders, and nothing else of
// the decision: no Decimal, no trace detail, no jurisdiction, no party
// reference, no emitted text, no business key, no line key.
func TestTheRequestHoldsLabelsAndPlaceholderNamesOnly(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	rig.rd.Result.Document.Trace = []taxation.Step{{Step: "ROUND", Detail: dDetail}}
	if _, err := rig.explain(as(security.RoleAnalyst)); err != nil {
		t.Fatal(err)
	}
	calls := rig.transport.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	call := calls[0]
	g := call.Governance
	if g.UseCase != app.ExplainDecisionUseCase || g.AuthorityOutcome != "A1" || g.RiskTier != "T1" || g.Region != explainCell {
		t.Fatalf("governance = %+v", g)
	}
	if got := g.HighestDataClass(); got != privacy.P0 || len(g.DataClasses) != 1 {
		t.Fatalf("declared classes = %v, want P0 only", g.DataClasses)
	}
	// The names of the placeholders are offered to the model; everything else of
	// the request is scanned for what must never be there.
	raw := placeholderListRE.ReplaceAllString(string(call.Input), "")
	for _, banned := range []string{
		// Decimals, as stored and as a person would write them.
		dNet, dTax, dTotal, dRate, dBase, "0.00", "8%",
		// Trace detail, jurisdiction and its places, party references, the citation, emitted text.
		dDetail, "HALF_UP", "detail", dJurisdiction, "jurisdiction:", dSeller, dCustomer, dEmittedText, "Training rule",
		// Caller-chosen references.
		"INV-SECRET-REF", "voice-line-key", "SKU-7", "SRC-ZOIKO",
		// Fields that carry figures or places by name.
		"amount", "charged", "\"base\"", "\"rate\"", "totals", "currency", "USD", "placeOfSupply", "applicable", "trace", "emitted",
	} {
		if strings.Contains(raw, banned) {
			t.Errorf("the request holds %q: %s", banned, raw)
		}
	}
	var sent struct {
		Kind string `json:"kind"`
		Rows []struct {
			ID           string   `json:"id"`
			Placeholders []string `json:"placeholders"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(call.Input, &sent); err != nil || sent.Kind != "decision-rules" || len(sent.Rows) != 1 {
		t.Fatalf("shape: %v / %s", err, raw)
	}
	if sent.Rows[0].ID != rig.rd.Record.DecisionID.String() || call.SubjectRef != sent.Rows[0].ID {
		t.Fatalf("row id %q, subject %q", sent.Rows[0].ID, call.SubjectRef)
	}
	want := []string{"bundle_id", "c1_amount", "c1_base", "c1_charged", "c1_id", "c1_name", "c1_rate", "c1_version", "currency",
		"customer_tax", "customer_total", "net", "provider_accrual", "reverse_charge"}
	if strings.Join(sent.Rows[0].Placeholders, ",") != strings.Join(want, ",") {
		t.Fatalf("placeholders = %v, want %v", sent.Rows[0].Placeholders, want)
	}
	raw = string(call.Input)
	// What it does hold is the labels: rule id and version, treatment, situs.
	for _, label := range []string{"xt.voice-tax", "CUSTOMER_CHARGE", "AD_VALOREM", "TELECOM_TAX", "training-consumer", "MOBILE_VOICE", "training-telecom-2026.10"} {
		if !strings.Contains(raw, label) {
			t.Errorf("the request lacks the label %q", label)
		}
	}
}

func TestAnotherTenantsDecisionIsNotFoundAndNeverReachesTheGateway(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	foreign := syntheticDecision(t, explainOtherTenant)
	for name, reader := range map[string]decisionReaderStub{
		"a scoped store":               {rd: foreign, scoped: true},
		"a reader that does not scope": {rd: foreign},
	} {
		t.Run(name, func(t *testing.T) {
			svc := app.NewDecisionExplanationService(clientFor(t, &explainRig{transport: rig.transport}), reader)
			_, err := svc.Explain(as(security.RoleAnalyst), foreign.Record.DecisionID)
			if errs.CategoryOf(err) != errs.CategoryNotFound {
				t.Fatalf("err = %v, want not found", err)
			}
		})
	}
	if n := len(rig.transport.Calls()); n != 0 {
		t.Fatalf("another tenant's decision reached the gateway %d time(s)", n)
	}
}

func TestOnlyOperatorsAndAnalystsMayExplainADecision(t *testing.T) {
	for role, ok := range map[security.Role]bool{
		security.RoleOperator: true, security.RoleAnalyst: true, security.RoleAuditor: false, security.RoleAdmin: false,
	} {
		rig := newDecisionRig(t, goodTemplate)
		_, err := rig.explain(as(role))
		if ok && err != nil {
			t.Errorf("%s refused: %v", role, err)
		}
		if !ok && (errs.ReasonOf(err) != errs.ReasonForbidden || len(rig.transport.Calls()) != 0) {
			t.Errorf("%s: %v, want forbidden before anything is read or sent", role, err)
		}
	}
	rig := newDecisionRig(t, goodTemplate)
	if _, err := rig.explain(context.Background()); errs.ReasonOf(err) != errs.ReasonUnauthenticated {
		t.Errorf("no session: %v, want unauthenticated", err)
	}
}

func TestADecisionWithNoDocumentOrTooManyComponentsIsNotExplainedAndNothingIsSent(t *testing.T) {
	rig := newDecisionRig(t, goodTemplate)
	noDoc := rig.rd
	noDoc.Result = evidence.Result{}
	tooMany := syntheticDecision(t, tenantID)
	it := tooMany.Result.Document.Items[0]
	for len(it.Components) <= 24 {
		it.Components = append(it.Components, it.Components[0])
	}
	tooMany.Result.Document.Items[0] = it
	for name, rd := range map[string]app.RecordedDecision{"no document": noDoc, "too many components": tooMany} {
		t.Run(name, func(t *testing.T) {
			svc := app.NewDecisionExplanationService(clientFor(t, &explainRig{transport: rig.transport}), decisionReaderStub{rd: rd})
			o, err := svc.Explain(as(security.RoleAnalyst), rd.Record.DecisionID)
			if err != nil || o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationNotSupported ||
				o.Explanation != "" || o.HasProvenance {
				t.Fatalf("outcome = %+v, %v", o, err)
			}
		})
	}
	if n := len(rig.transport.Calls()); n != 0 {
		t.Fatalf("an unexplainable decision reached the gateway %d time(s)", n)
	}
}

// The table of what is sent is held to the contract: every field in it is P0
// there, so the code cannot send a field the contract has since classified higher.
func TestTheDecisionFieldTableMatchesTheContractsPrivacyTags(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "openapi", "ztax.v1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for key, want := range app.DecisionExplanationFields() {
		schema, property, _ := strings.Cut(key, ".")
		got, ok := propertyClass(text, schema, property)
		if !ok {
			t.Errorf("%s has no class in the contract", key)
			continue
		}
		if got != want || got != privacy.P0 {
			t.Errorf("%s is %s in the contract and %s in the field table; only P0 may be sent", key, got, want)
		}
	}
	// And the fields that must never be sent really are above P0 there.
	for key, floor := range map[string]privacy.Class{
		"TaxComponentResult.amount": privacy.P5, "TaxComponentResult.rate": privacy.P5, "TaxComponentResult.base": privacy.P5,
		"TaxComponentResult.jurisdiction": privacy.P4, "DeterminationStep.detail": privacy.P5, "DocumentTotals.net": privacy.P5,
		"DeterminationItem.placeOfSupply": privacy.P4, "ResultValue.text": privacy.P4,
	} {
		schema, property, _ := strings.Cut(key, ".")
		got, ok := propertyClass(text, schema, property)
		if !ok || got == privacy.P0 || got == privacy.P1 || got == privacy.P2 || got == privacy.P3 && floor != privacy.P3 {
			t.Errorf("%s is %q in the contract, expected at least %s", key, got, floor)
		}
		if _, sent := app.DecisionExplanationFields()[key]; sent {
			t.Errorf("%s is in the table of fields sent", key)
		}
	}
	if got := app.DecisionExplanationDataClasses(); len(got) != 1 || got[0] != privacy.P0 {
		t.Fatalf("DecisionExplanationDataClasses = %v, want [P0]", got)
	}
}

// propertyClass reads schema.property's class: an inline tag, the tag on the
// schema it refers to, or (for an array) the one on its items.
func propertyClass(text, schema, property string) (privacy.Class, bool) {
	lines := block(text, schema)
	for i, l := range lines {
		if !strings.HasPrefix(l, "        "+property+":") || strings.HasPrefix(l, "         ") {
			continue
		}
		window := []string{l}
		for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "          "); j++ {
			window = append(window, lines[j])
		}
		for _, w := range window {
			if m := refRE.FindStringSubmatch(w); m != nil {
				return schemaClass(text, m[1])
			}
			if m := classRE.FindStringSubmatch(w); m != nil {
				return privacy.Class(m[1]), true
			}
		}
	}
	return "", false
}

// The registry the dev stack loads permits this use case P0 only, at the tiers
// the call sends, and the call is accepted by the real policy gate.
func TestTheDevRegistryAcceptsTheCallAndPermitsNoP5(t *testing.T) {
	pol, err := gateway.LoadPolicy(filepath.Join(repoRoot(t), "intelligence", "config", "registry.dev.json"))
	if err != nil {
		t.Fatal(err)
	}
	rd := syntheticDecision(t, tenantID)
	transport := &gatewaytest.Fake{Reply: decisionReply(rd.Record.DecisionID.String(), goodTemplate)}
	svc := app.NewDecisionExplanationService(explainClient(t, transport, pol, "local", nil), decisionReaderStub{rd: rd, scoped: true})
	if o, err := svc.Explain(as(security.RoleAnalyst), rd.Record.DecisionID); err != nil || o.Status != app.ExplanationAnswered {
		t.Fatalf("the real dev registry refused the call: %+v, %v", o, err)
	}
	reg := loadRegistry(t, registryDev)
	e := entry(t, reg, registryDev, string(app.ExplainDecisionUseCase))
	if e.MaxAuthority != "A1" || e.MaxRiskTier != "T1" || len(e.DataClasses) != 1 || e.DataClasses[0] != "P0" {
		t.Fatalf("the registry carries %+v, want A1/T1 and P0 only", e)
	}
}

// A sentence that names a known label (from the contract's closed enums) that
// is not in this decision is a fabricated claim and is refused.
func TestAFabricatedLabelIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"wrong treatment":  "The rule applied a provider cost treatment to {c1_amount}.",
		"wrong service":    "The mobile data rate was {c1_rate}.",
		"wrong price mode": "The inclusive mode applied to {c1_amount}.",
		"wrong outcome":    "The authoritative decision gave {customer_total}.",
		"wrong state":      "An unsupported item still charged {c1_amount}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the fabricated label refused", o)
			}
		})
	}
}

// The claim check cannot be bypassed by changing the case, the separator or
// the punctuation of a known label.
func TestAFabricatedLabelBypassByCaseOrPunctuationIsCaught(t *testing.T) {
	for name, text := range map[string]string{
		"screaming snake": "The PROVIDER_COST treatment was {c1_amount}.",
		"lower snake":     "The provider_cost treatment was {c1_amount}.",
		"hyphenated":      "The provider-cost treatment was {c1_amount}.",
		"lower spaced":    "The provider cost treatment was {c1_amount}.",
		"capitalised":     "The Provider Cost treatment was {c1_amount}.",
		"mixed case":      "The pROVIDER cOST treatment was {c1_amount}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleOperator))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the bypass caught", o)
			}
		})
	}
}

// Advice, causal reasoning and legal language are refused: the model describes
// what fired, not why it exists or what a person should do.
func TestAdviceWordingIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"should":          "The rule should charge {c1_amount}.",
		"must":            "You must pay {c1_amount}.",
		"recommend":       "We recommend reviewing {c1_id}.",
		"advise":          "We advise checking {c1_id}.",
		"because of":      "Because of {c1_id}, the tax applies.",
		"due to":          "Due to {c1_id}, the rate is {c1_rate}.",
		"in your opinion": "In your opinion {c1_amount} is fair.",
		"legal":           "The legal basis is {c1_id}.",
		"lawful":          "It is lawful to charge {c1_amount}.",
		"illegal":         "It is illegal to charge {c1_amount}.",
		"penalty":         "A penalty of {c1_amount} applies.",
		"evade":           "One cannot evade {c1_amount}.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want advice wording refused", o)
			}
		})
	}
}

// A sentence with no placeholders and no known decision labels is an empty
// claim and is refused.
func TestAnEmptyClaimWithNoRuleReferenceIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"generic statement": "Tax was applied to this document.",
		"bare description":  "The determination is complete.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the empty claim refused", o)
			}
		})
	}
}

// A correct sentence that uses only the decision's own labels passes the claim
// check regardless of whether it also uses placeholders.
func TestACorrectSentenceWithDecisionLabelsPassesClaimCheck(t *testing.T) {
	for name, text := range map[string]string{
		"treatment label":             "The customer charge treatment applied to {c1_amount} {currency}.",
		"service and label":           "Mobile voice at {c1_rate} on {c1_base}, giving {c1_amount}.",
		"state label":                 "The resolved item applied {c1_id} at {c1_rate}.",
		"price mode label":            "Under exclusive pricing, {c1_amount} was charged.",
		"outcome label":               "An advisory result with {c1_amount} {currency}.",
		"label without a placeholder": "The customer charge treatment applied.",
	} {
		t.Run(name, func(t *testing.T) {
			rig := newDecisionRig(t, text)
			o, err := rig.explain(as(security.RoleAnalyst))
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want the sentence to pass", o)
			}
		})
	}
}
