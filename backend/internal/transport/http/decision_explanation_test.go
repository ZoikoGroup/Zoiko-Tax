package http

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// What an HTTP caller receives from POST /v1/decisions/{decisionId}/explanation
// for every way the AI plane can answer or fail to. No real Gateway: explainFake
// (obligation_explanation_test.go) stands in for port.ModelGateway.

const decisionMarker = "SYNTHETIC-RULE-ID-MARKER"

// decisionRows reads under the session's tenant, as the store does.
type decisionRows map[id.DecisionID]app.RecordedDecision

func (r decisionRows) Decision(ctx context.Context, did id.DecisionID) (app.RecordedDecision, error) {
	sc, _ := security.From(ctx)
	d, ok := r[did]
	if !ok || d.Record.TenantID != sc.Tenant() {
		return app.RecordedDecision{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "not found")
	}
	return d, nil
}

func explainDecisionRow(t *testing.T, tenant id.TenantID) app.RecordedDecision {
	t.Helper()
	usd := fiscal.Currency("USD")
	m := func(s string) fiscal.Money { return fiscaltest.Money(t, s, usd) }
	return app.RecordedDecision{
		Record: evidence.Record{
			DecisionID: id.NewDecisionID(uuid.Must(uuid.NewV7())), TenantID: tenant, BusinessKey: "k", Outcome: "ADVISORY", Reason: "NOT_AUTHORITATIVE",
			BundleID: "training-telecom-2026.10",
		},
		Result: evidence.Result{Document: &taxation.Result{
			State: "RESOLVED", Currency: usd, PriceMode: "EXCLUSIVE",
			Totals: &taxation.Totals{Net: m("40.00"), CustomerTax: m("3.20"), CustomerTotal: m("43.20"), ProviderAccrual: m("0.00"), ReverseCharge: m("0.00")},
			Items: []taxation.ItemResult{{
				Key: "voice", Line: "voice", Service: "MOBILE_VOICE", Amount: m("40.00"), State: "RESOLVED",
				Components: []taxation.ComponentResult{{
					ID: decisionMarker, Version: "2026-01-01", Regime: "regime:xt-training", Authority: "authority:xt-revenue",
					TaxType: "TELECOM_TAX", Treatment: "CUSTOMER_CHARGE", RateKind: "AD_VALOREM", Rate: "0.08",
					Raw: m("3.20"), Amount: m("3.20"), Charged: m("3.20"),
				}},
			}},
		}},
	}
}

type decisionCall struct {
	rt     *Router
	row    app.RecordedDecision
	fake   *explainFake
	logbuf *bytes.Buffer
}

func newDecisionCall(t *testing.T) *decisionCall {
	t.Helper()
	row := explainDecisionRow(t, explainSessionTenant())
	fake := &explainFake{fields: answeredFields(row.Record.DecisionID.String())}
	fake.fields["explanation"] = "The rule {c1_id} charged {c1_amount} {currency}, a total of {customer_total}."
	// The decision path is checked by decision_rules_guard@1; answeredFields is
	// the obligation path's reply, which carries explanation_guard@1.
	fake.fields["validator_version"] = "decision_rules_guard@1"
	logbuf := &bytes.Buffer{}
	rt := NewRouter(nil, nil, nil, nil, slog.New(slog.NewTextHandler(logbuf, &slog.HandlerOptions{Level: slog.LevelDebug})), idgen.V7{})
	rt.Cell = testCell
	rt.DecisionExplanation = app.NewDecisionExplanationService(fake, decisionRows{row.Record.DecisionID: row})
	return &decisionCall{rt: rt, row: row, fake: fake, logbuf: logbuf}
}

func (c *decisionCall) post(path string, roles ...security.Role) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req = req.WithContext(security.Into(req.Context(), testClassificationContext(roles...)))
	rec := httptest.NewRecorder()
	c.rt.Handler().ServeHTTP(rec, req)
	return rec
}

func (c *decisionCall) explain(roles ...security.Role) *httptest.ResponseRecorder {
	return c.post("/v1/decisions/"+c.row.Record.DecisionID.String()+"/explanation", roles...)
}

func TestExplainDecisionAnsweredReplyHasTheFiguresFilledIn(t *testing.T) {
	c := newDecisionCall(t)
	rec := c.explain(security.RoleAnalyst)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	out := explainBody(t, rec)
	want := "The rule " + decisionMarker + " charged 3.20 USD, a total of 43.20."
	if out["status"] != "ANSWERED" || out["explanation"] != want || out["authoritative"] != false ||
		out["decisionId"] != c.row.Record.DecisionID.String() || out["validatorVersion"] != "decision_rules_guard@1" {
		t.Fatalf("reply = %v", out)
	}
	if ids, _ := out["citedIds"].([]any); len(ids) != 1 || ids[0] != c.row.Record.DecisionID.String() {
		t.Fatalf("citedIds = %v", out["citedIds"])
	}
	prov, _ := out["provenance"].(map[string]any)
	if prov["useCase"] != "explain-decision-rules" || prov["invocationId"] != "call-id-1" {
		t.Fatalf("provenance = %v", prov)
	}
	if _, has := out["reviewReason"]; has {
		t.Fatal("an answered explanation carries a reviewReason")
	}
}

func TestExplainDecisionEveryOtherEndingHasNoText(t *testing.T) {
	cases := []struct {
		name       string
		fields     func(did string) map[string]string
		err        error
		wantStatus string
		wantReason string
		wantProv   bool
	}{
		{"abstained", func(string) map[string]string {
			return map[string]string{"status": "ABSTAINED", "explanation": explainText}
		}, nil,
			"ABSTAINED", "AI_EXPLANATION_ABSTAINED", true},
		{"a digit outside a placeholder", func(did string) map[string]string {
			return map[string]string{"status": "ANSWERED", "cited_ids": `["` + did + `"]`, "explanation": "The tax is 3.20."}
		}, nil, "REVIEW_REQUIRED", "AI_EXPLANATION_REPLY_UNUSABLE", true},
		{"a placeholder that was not offered", func(did string) map[string]string {
			return map[string]string{"status": "ANSWERED", "cited_ids": `["` + did + `"]`, "explanation": "The tax is {tax_total}."}
		}, nil, "REVIEW_REQUIRED", "AI_EXPLANATION_REPLY_UNUSABLE", true},
		{"gateway down", func(string) map[string]string { return nil }, errs.New(errs.CategoryUnavailable, ai.ReasonGatewayUnavailable, "down"),
			"REVIEW_REQUIRED", "AI_GATEWAY_UNAVAILABLE", false},
		{"gateway not configured", func(string) map[string]string { return nil },
			errs.New(errs.CategoryUnsupported, ai.ReasonGatewayNotConfigured, "none"), "REVIEW_REQUIRED", "AI_GATEWAY_NOT_CONFIGURED", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newDecisionCall(t)
			c.fake.fields, c.fake.err = tc.fields(c.row.Record.DecisionID.String()), tc.err
			rec := c.explain(security.RoleOperator)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: a degraded AI plane is an answer", rec.Code)
			}
			out := explainBody(t, rec)
			if out["status"] != tc.wantStatus || out["reviewReason"] != tc.wantReason || out["authoritative"] != false {
				t.Fatalf("reply = %v", out)
			}
			if _, has := out["explanation"]; has || strings.Contains(rec.Body.String(), "3.20") {
				t.Fatal("text came back with an answer that has none")
			}
			if ids, ok := out["citedIds"].([]any); !ok || len(ids) != 0 {
				t.Fatalf("citedIds = %v, want an empty array", out["citedIds"])
			}
			if _, has := out["provenance"]; has != tc.wantProv {
				t.Fatalf("provenance present = %v, want %v", has, tc.wantProv)
			}
		})
	}
}

func TestExplainDecisionWithNoDocumentIsNotSupportedAndSendsNothing(t *testing.T) {
	c := newDecisionCall(t)
	c.row.Result = evidence.Result{}
	c.rt.DecisionExplanation = app.NewDecisionExplanationService(c.fake, decisionRows{c.row.Record.DecisionID: c.row})
	rec := c.explain(security.RoleAnalyst)
	out := explainBody(t, rec)
	if rec.Code != http.StatusOK || out["status"] != "REVIEW_REQUIRED" || out["reviewReason"] != "AI_EXPLANATION_NOT_SUPPORTED" || c.fake.calls != 0 {
		t.Fatalf("status %d reply %v calls %d", rec.Code, out, c.fake.calls)
	}
}

func TestExplainDecisionErrorMapping(t *testing.T) {
	foreign := explainDecisionRow(t, id.NewTenantID(uuid.MustParse("01920a4d-0000-7000-8000-0000000000ee")))
	cases := []struct {
		name       string
		nilService bool
		path       func(c *decisionCall) string
		roles      []security.Role
		fakeErr    error
		wantStatus int
		wantReason errs.ReasonCode
		wantCalls  int
	}{
		{"no service wired", true, nil, []security.Role{security.RoleOperator}, nil, http.StatusServiceUnavailable, errs.ReasonUnavailable, 0},
		{"malformed id", false, func(*decisionCall) string { return "/v1/decisions/not-an-id/explanation" },
			[]security.Role{security.RoleOperator}, nil, http.StatusBadRequest, errs.ReasonInvalidValue, 0},
		{"unknown id", false, func(*decisionCall) string {
			return "/v1/decisions/" + uuid.Must(uuid.NewV7()).String() + "/explanation"
		}, []security.Role{security.RoleOperator}, nil, http.StatusNotFound, errs.ReasonNotFound, 0},
		{"another tenant's decision", false, func(*decisionCall) string {
			return "/v1/decisions/" + foreign.Record.DecisionID.String() + "/explanation"
		}, []security.Role{security.RoleOperator}, nil, http.StatusNotFound, errs.ReasonNotFound, 0},
		{"an auditor", false, nil, []security.Role{security.RoleAuditor}, nil, http.StatusForbidden, errs.ReasonForbidden, 0},
		{"governance refusal of the data class", false, nil, []security.Role{security.RoleAnalyst},
			errs.New(errs.CategoryPolicy, ai.ReasonDataClassRefused, "refused"), http.StatusForbidden, ai.ReasonDataClassRefused, 1},
		{"kill switch", false, nil, []security.Role{security.RoleOperator},
			errs.New(errs.CategoryPolicy, ai.ReasonKillSwitchEngaged, "refused"), http.StatusForbidden, ai.ReasonKillSwitchEngaged, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newDecisionCall(t)
			c.rt.DecisionExplanation = app.NewDecisionExplanationService(c.fake,
				decisionRows{c.row.Record.DecisionID: c.row, foreign.Record.DecisionID: foreign})
			if tc.nilService {
				c.rt.DecisionExplanation = nil
			}
			c.fake.err = tc.fakeErr
			path := "/v1/decisions/" + c.row.Record.DecisionID.String() + "/explanation"
			if tc.path != nil {
				path = tc.path(c)
			}
			rec := c.post(path, tc.roles...)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			var p Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.ReasonCode != string(tc.wantReason) {
				t.Fatalf("reason = %q (%v), want %q", p.ReasonCode, err, tc.wantReason)
			}
			if c.fake.calls != tc.wantCalls {
				t.Fatalf("the gateway was called %d times, want %d", c.fake.calls, tc.wantCalls)
			}
		})
	}
}

// Neither the explanation, nor a figure, nor a rule id is ever written to a log
// line, whatever the ending.
func TestExplainDecisionLogsNothingOfTheAnswerOrTheDecision(t *testing.T) {
	for i, mutate := range []func(*decisionCall){
		func(*decisionCall) {},
		func(c *decisionCall) {
			c.fake.fields = map[string]string{"status": "ABSTAINED", "explanation": explainText, "reason": explainText}
		},
		func(c *decisionCall) {
			c.fake.fields = map[string]string{"status": "nonsense", "explanation": explainText}
		},
	} {
		c := newDecisionCall(t)
		mutate(c)
		if rec := c.explain(security.RoleAnalyst); rec.Code != http.StatusOK {
			t.Fatalf("ending %d: status = %d", i, rec.Code)
		}
		logged := c.logbuf.String()
		for _, secret := range []string{explainText, decisionMarker, "3.20", "43.20", "40.00", "authority:xt-revenue"} {
			if strings.Contains(logged, secret) {
				t.Fatalf("ending %d: a log line holds %q", i, secret[:min(len(secret), 12)]+"...")
			}
		}
		// The decision id is in the request path, which the access log line records.
		for _, line := range strings.Split(logged, "\n") {
			if strings.Contains(line, c.row.Record.DecisionID.String()) && !strings.Contains(line, "msg=request") {
				t.Fatalf("ending %d: a line other than the access log holds the decision id", i)
			}
		}
	}
}
