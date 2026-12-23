package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway/gatewaytest"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
)

// A rule the engine recorded as out of scope, zero rated or exempt charges the
// customer nothing, so a text that says it was "charged to the customer" says
// the opposite of the decision. The check works rule by rule: a line that names
// a charged rule and an out-of-scope rule is judged on each.

// withReason gives the rig's rule a legal reason (and a treatment).
func withReason(reason, treatment string) func(*app.RecordedDecision) {
	return func(rd *app.RecordedDecision) {
		c := &rd.Result.Document.Items[0].Components[0]
		c.LegalReason = reason
		if treatment != "" {
			c.Treatment = treatment
		}
	}
}

// threeRules is the rig's rule, a second rule of the same kind that the
// engine recorded as out of scope, and a cost to the provider.
func threeRules(rd *app.RecordedDecision) {
	it := &rd.Result.Document.Items[0]
	second := it.Components[0]
	second.ID, second.Name, second.LegalReason = "xt.untaxed", "XT untaxed", "OUT_OF_SCOPE"
	third := it.Components[0]
	third.ID, third.Name, third.Treatment = "xt.sector-contribution", "XT sector contribution", "PROVIDER_COST"
	it.Components = append(it.Components, second, third)
}

func answered(t *testing.T, text string, change func(*app.RecordedDecision)) app.DecisionExplanationOutcome {
	t.Helper()
	o, err := newDecisionRigFor(t, text, change).explain(as(security.RoleAnalyst))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestARuleRecordedAsChargingNothingIsNeverSaidToBeChargedToTheCustomer(t *testing.T) {
	const charged = "The rule {c1_name} ({c1_id}) {c1_charged}, charged to the customer."
	// The same sentence on a rule with no such reason is the ordinary wording.
	if o := answered(t, charged, nil); o.Status != app.ExplanationAnswered {
		t.Fatalf("control = %+v, want the ordinary wording answered", o)
	}
	for name, change := range map[string]func(*app.RecordedDecision){
		"out of scope":                    withReason("OUT_OF_SCOPE", ""),
		"zero rated":                      withReason("ZERO_RATED", ""),
		"exempt":                          withReason("EXEMPT", ""),
		"exempt by treatment":             withReason("EXEMPT", "EXEMPT"),
		"out of scope, on an exempt rule": withReason("OUT_OF_SCOPE", "EXEMPT"),
	} {
		t.Run(name, func(t *testing.T) {
			o := answered(t, charged, change)
			if o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
				t.Fatalf("outcome = %+v, want the contradicted wording refused", o)
			}
		})
	}
}

func TestTheWordingForARuleThatChargesNothingIsAnswered(t *testing.T) {
	for name, tc := range map[string]struct {
		text   string
		change func(*app.RecordedDecision)
	}{
		"out of scope": {"The rule {c1_name} ({c1_id}), out of scope and not taxed.", withReason("OUT_OF_SCOPE", "")},
		"zero rated":   {"The rule {c1_name} ({c1_id}), zero rated.", withReason("ZERO_RATED", "")},
		"exempted":     {"The rule {c1_name} ({c1_id}), exempted.", withReason("EXEMPT", "EXEMPT")},
		// "not charged to the customer" is a negation, not the phrase.
		"a negation": {"The rule {c1_name} ({c1_id}) was not charged to the customer, out of scope.", withReason("OUT_OF_SCOPE", "")},
	} {
		t.Run(name, func(t *testing.T) {
			o := answered(t, tc.text, tc.change)
			if o.Status != app.ExplanationAnswered || o.Explanation == "" {
				t.Fatalf("outcome = %+v, want it answered", o)
			}
		})
	}
}

func TestALineIsJudgedRuleByRule(t *testing.T) {
	// c1 is charged, c2 is out of scope, c3 is a cost to the provider.
	for name, tc := range map[string]struct {
		text string
		ok   bool
	}{
		"each rule in its own words": {
			"{c1_name} ({c1_id}) {c1_charged}, charged to the customer; {c2_name} ({c2_id}), out of scope and not taxed; " +
				"{c3_name} ({c3_id}) {c3_amount}, a cost to the provider.", true,
		},
		"the charged rule last":                     {"{c2_name} ({c2_id}), out of scope; {c1_name} ({c1_id}) {c1_charged}, charged to the customer.", true},
		"the out-of-scope one is charged":           {"{c1_name} ({c1_id}) {c1_charged}, charged to the customer; {c2_name} ({c2_id}) {c2_charged}, charged to the customer.", false},
		"on a second line":                          {"{c1_name} ({c1_id}) {c1_charged}, charged to the customer.\n{c2_name} ({c2_id}) {c2_charged}, charged to the customer.", false},
		"a cost to the provider is not in question": {"{c2_name} ({c2_id}), out of scope; {c3_name} ({c3_id}) {c3_amount}, a cost to the provider that is not charged to the customer.", true},
		// The phrase can sit before the flagged rule's own placeholder, in the same clause.
		"the phrase comes before the flagged rule's placeholder": {
			"Note: charged to the customer, {c2_name} ({c2_id}), out of scope and not taxed.", false,
		},
		"the phrase comes before, with a charged rule earlier in its own clause": {
			"{c1_name} ({c1_id}) {c1_charged}, charged to the customer; and charged to the customer, {c2_name} ({c2_id}), out of scope.", false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := answered(t, tc.text, threeRules)
			if got := o.Status == app.ExplanationAnswered; got != tc.ok {
				t.Fatalf("answered = %v for %+v, want %v", got, o, tc.ok)
			}
		})
	}
}

// An answer stored before the prompt used the legal reason is not shown again:
// it no longer passes the checks, so the model is asked afresh.
func TestAnOldStoredAnswerThatContradictsTheRecordedReasonIsNotShownAgain(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	reader := decisionsReader{rd.Record.DecisionID: rd}
	store := newMemExplanations()
	text := "The rule {c1_name} ({c1_id}) {c1_charged}, charged to the customer."
	transport := &gatewaytest.Fake{Respond: func(_ context.Context, call gateway.Call) (gateway.Reply, error) {
		return decisionReply(call.SubjectRef, text), nil
	}}
	svc := app.NewDecisionExplanationService(explainClient(t, transport, decisionPolicy(t), explainCell, nil), reader).
		WithStore(store, clock.Fixed{Instant: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)})
	ctx := as(security.RoleAnalyst)

	first, err := svc.Explain(ctx, rd.Record.DecisionID)
	if err != nil || first.Status != app.ExplanationAnswered || first.Source != ai.ExplanationFromModel {
		t.Fatalf("first = %+v, %v", first, err)
	}
	// Asking again serves the stored answer with no model call.
	if again, err := svc.Explain(ctx, rd.Record.DecisionID); err != nil || again.Source != ai.ExplanationFromTemplate || len(transport.Calls()) != 1 {
		t.Fatalf("again = %+v, %v, calls %d", again, err, len(transport.Calls()))
	}

	// The same decision, now read with the legal reason the engine recorded.
	withReason("OUT_OF_SCOPE", "")(&rd)
	reader[rd.Record.DecisionID] = rd
	text = "The rule {c1_name} ({c1_id}), out of scope and not taxed."
	o, err := svc.Explain(ctx, rd.Record.DecisionID)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != app.ExplanationAnswered || o.Source != ai.ExplanationFromModel || len(transport.Calls()) != 2 {
		t.Fatalf("after = %+v, calls %d, want a fresh model answer, not the stored one", o, len(transport.Calls()))
	}
	if want := "The rule XT voice tax (xt.voice-tax), out of scope and not taxed."; o.Explanation != want {
		t.Fatalf("text = %q, want %q", o.Explanation, want)
	}
}
