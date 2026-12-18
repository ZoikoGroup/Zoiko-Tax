package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// The three AI endpoints share the credential routes' limiter, keyed by tenant
// and kept apart per endpoint, so one tenant cannot flood the model gateway. A
// refused request never reaches the gateway, so the fakes count calls to prove it.

// budgetFake is a model gateway that answers an explanation with the id it was
// asked about, and counts how often it was reached.
type budgetFake struct {
	validator, text string
	err             error
	calls           int
}

func (f *budgetFake) Suggest(context.Context, ai.Invocation) (ai.AiSuggestion, error) {
	panic("budgetFake: Suggest is not exercised by this test file")
}

func (f *budgetFake) ProposeClassification(context.Context, ai.Invocation) (ai.AiClassificationProposal, error) {
	panic("budgetFake: ProposeClassification is not exercised by this test file")
}

func (f *budgetFake) Extract(_ context.Context, inv ai.Invocation) (ai.AiExtraction, error) {
	f.calls++
	if f.err != nil {
		return ai.AiExtraction{}, f.err
	}
	eid, err := ai.NewAiExtractionID("01920a4d-5a6b-7c8d-9e0f-1a2b3c4d5e6f")
	if err != nil {
		panic(err)
	}
	fields := map[string]string{
		"status": "ANSWERED", "cited_ids": `["` + inv.SubjectRef + `"]`, "validator_version": f.validator, "explanation": f.text,
	}
	return ai.NewAiExtraction(eid, inv.SubjectRef, fields, ai.Provenance{
		UseCase: inv.UseCase, ModelProfile: "model:explain-test", ProviderProfile: "provider:test",
		PromptProfile: "prompt:explain-test", Region: testCell, DataClass: "P5",
		RiskTier: inv.RiskTier, AuthorityOutcome: inv.AuthorityOutcome, AiTrainVersion: "ai-test-1", InvocationID: "call-id-1",
	})
}

// budgetRig is one router with all three AI services and two tenants, each
// with a decision and an obligation of its own.
type budgetRig struct {
	rt         *Router
	decision   *budgetFake
	obligation *budgetFake
	classify   *fakeModelGateway

	tenantA, tenantB id.TenantID
	decisionA        string
	decisionB        string
	obligationA      string
	obligationB      string
}

func newBudgetRig(t *testing.T) *budgetRig {
	t.Helper()
	b := &budgetRig{
		tenantA:    explainSessionTenant(),
		tenantB:    id.NewTenantID(uuid.MustParse("01920a4d-0000-7000-8000-0000000000bb")),
		decision:   &budgetFake{validator: "decision_rules_guard@1", text: "The rule {c1_id} charged {c1_amount} {currency}, a total of {customer_total}."},
		obligation: &budgetFake{validator: "explanation_guard@1", text: explainText},
		classify:   &fakeModelGateway{proposal: testClassificationProposal(t)},
	}
	dA, dB := explainDecisionRow(t, b.tenantA), explainDecisionRow(t, b.tenantB)
	oA, oB := explainObligationRow(t, b.tenantA), explainObligationRow(t, b.tenantB)
	b.decisionA, b.decisionB = dA.Record.DecisionID.String(), dB.Record.DecisionID.String()
	b.obligationA, b.obligationB = oA.ID.String(), oB.ID.String()

	b.rt = NewRouter(nil, nil, nil, nil, slog.New(slog.DiscardHandler), idgen.V7{})
	b.rt.Cell = testCell
	b.rt.DecisionExplanation = app.NewDecisionExplanationService(b.decision,
		decisionRows{dA.Record.DecisionID: dA, dB.Record.DecisionID: dB})
	b.rt.ObligationExplanation = app.NewObligationExplanationService(b.obligation,
		explainRows{oA.ID: oA, oB.ID: oB})
	b.rt.Classification = app.NewClassificationService(b.classify)
	return b
}

// session is an authenticated session of the tenant.
func (b *budgetRig) session(tenant id.TenantID, roles ...security.Role) *security.Context {
	sc := security.New(tenant,
		id.NewUserID(uuid.MustParse("01920a4d-0000-7000-8000-0000000000b2")),
		id.NewSessionID(uuid.MustParse("01920a4d-0000-7000-8000-0000000000b3")),
		roles, time.Unix(0, 0)).WithHomeCell(testCell)
	return &sc
}

const budgetProposeBody = `{"subjectRef":"sku:PLAN-UNL-5G","description":"Unlimited 5G mobile plan with 20 GB hotspot"}`

// endpoint is one of the three limited operations.
type endpoint struct {
	name  string
	limit int
	// call makes the request as the tenant (nil for no session at all).
	call func(b *budgetRig, sc *security.Context, tenantA bool) *httptest.ResponseRecorder
	// calls is how often the fake gateway behind it was reached.
	calls func(b *budgetRig) int
	// breakGateway makes the gateway behind it fail as unavailable.
	breakGateway func(b *budgetRig)
	// malformed makes a request the handler refuses before it asks anything.
	malformed func(b *budgetRig, sc *security.Context) *httptest.ResponseRecorder
}

func serve(b *budgetRig, method, path, body string, sc *security.Context) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if sc != nil {
		req = req.WithContext(security.Into(req.Context(), *sc))
	}
	rec := httptest.NewRecorder()
	b.rt.Handler().ServeHTTP(rec, req)
	return rec
}

var unavailable = func(reason errs.ReasonCode) error {
	return errs.New(errs.CategoryUnavailable, reason, "down")
}

func endpoints() []endpoint {
	return []endpoint{
		{
			name: "decision explanation", limit: explainDecisionPerWindow,
			call: func(b *budgetRig, sc *security.Context, a bool) *httptest.ResponseRecorder {
				did := b.decisionB
				if a {
					did = b.decisionA
				}
				return serve(b, http.MethodPost, "/v1/decisions/"+did+"/explanation", "", sc)
			},
			calls:        func(b *budgetRig) int { return b.decision.calls },
			breakGateway: func(b *budgetRig) { b.decision.err = unavailable(ai.ReasonGatewayUnavailable) },
			malformed: func(b *budgetRig, sc *security.Context) *httptest.ResponseRecorder {
				return serve(b, http.MethodPost, "/v1/decisions/not-an-id/explanation", "", sc)
			},
		},
		{
			name: "obligation explanation", limit: explainObligationPerWindow,
			call: func(b *budgetRig, sc *security.Context, a bool) *httptest.ResponseRecorder {
				oid := b.obligationB
				if a {
					oid = b.obligationA
				}
				return serve(b, http.MethodPost, "/v1/obligations/"+oid+"/explanation", "", sc)
			},
			calls:        func(b *budgetRig) int { return b.obligation.calls },
			breakGateway: func(b *budgetRig) { b.obligation.err = unavailable(ai.ReasonGatewayUnavailable) },
			malformed: func(b *budgetRig, sc *security.Context) *httptest.ResponseRecorder {
				return serve(b, http.MethodPost, "/v1/obligations/not-an-id/explanation", "", sc)
			},
		},
		{
			name: "classification proposal", limit: proposeClassificationPerWindow,
			call: func(b *budgetRig, sc *security.Context, _ bool) *httptest.ResponseRecorder {
				return serve(b, http.MethodPost, "/v1/classifications:propose", budgetProposeBody, sc)
			},
			calls:        func(b *budgetRig) int { return b.classify.calls },
			breakGateway: func(b *budgetRig) { b.classify.err = unavailable(gateway.ReasonGatewayUnavailable) },
			malformed: func(b *budgetRig, sc *security.Context) *httptest.ResponseRecorder {
				return serve(b, http.MethodPost, "/v1/classifications:propose", `{"subjectRef":`, sc)
			},
		},
	}
}

func mustBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	return out
}

// wantAnswered requires a 200 with the answer the endpoint gives when the gateway works.
func wantAnswered(t *testing.T, ep endpoint, rec *httptest.ResponseRecorder, i int) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: request %d of %d was %d, want 200: %s", ep.name, i, ep.limit, rec.Code, rec.Body.String())
	}
}

// wantLimited requires the refusal every other limit gives: 429, Retry-After
// within the window, and the RATE_LIMITED problem.
func wantLimited(t *testing.T, ep endpoint, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("%s: request %d was %d, want 429: %s", ep.name, ep.limit+1, rec.Code, rec.Body.String())
	}
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || secs < 1 || time.Duration(secs)*time.Second > aiWindow {
		t.Fatalf("%s: Retry-After = %q, want 1..%d seconds", ep.name, rec.Header().Get("Retry-After"), int(aiWindow/time.Second))
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("%s: Content-Type = %q, want application/problem+json", ep.name, got)
	}
	body := mustBody(t, rec)
	if body["ztx_reason_code"] != string(errs.ReasonRateLimited) || body["status"] != float64(http.StatusTooManyRequests) {
		t.Fatalf("%s: problem = %v, want RATE_LIMITED with status 429", ep.name, body)
	}
}

func TestTheAIEndpointsStopAfterTheLimitAndNeverReachTheGatewayAgain(t *testing.T) {
	for _, ep := range endpoints() {
		t.Run(ep.name, func(t *testing.T) {
			b := newBudgetRig(t)
			sc := b.session(b.tenantA, security.RoleAnalyst)
			for i := 1; i <= ep.limit; i++ {
				wantAnswered(t, ep, ep.call(b, sc, true), i)
			}
			if got := ep.calls(b); got != ep.limit {
				t.Fatalf("gateway reached %d times for %d requests", got, ep.limit)
			}
			for range 3 {
				wantLimited(t, ep, ep.call(b, sc, true))
			}
			if got := ep.calls(b); got != ep.limit {
				t.Fatalf("a refused request reached the gateway: %d calls, want %d", got, ep.limit)
			}
		})
	}
}

func TestASecondTenantHasABudgetOfItsOwn(t *testing.T) {
	for _, ep := range endpoints() {
		t.Run(ep.name, func(t *testing.T) {
			b := newBudgetRig(t)
			a := b.session(b.tenantA, security.RoleAnalyst)
			for i := 1; i <= ep.limit; i++ {
				wantAnswered(t, ep, ep.call(b, a, true), i)
			}
			wantLimited(t, ep, ep.call(b, a, true))

			other := b.session(b.tenantB, security.RoleOperator)
			for i := 1; i <= ep.limit; i++ {
				wantAnswered(t, ep, ep.call(b, other, false), i)
			}
			wantLimited(t, ep, ep.call(b, other, false))
			if got := ep.calls(b); got != 2*ep.limit {
				t.Fatalf("gateway reached %d times, want %d (each tenant's own budget)", got, 2*ep.limit)
			}
		})
	}
}

func TestTheThreeEndpointsDoNotShareABudget(t *testing.T) {
	b := newBudgetRig(t)
	sc := b.session(b.tenantA, security.RoleAnalyst)
	// Each endpoint is used up in turn. If they shared one budget, the second
	// would be refused long before its own limit.
	for _, ep := range endpoints() {
		for i := 1; i <= ep.limit; i++ {
			wantAnswered(t, ep, ep.call(b, sc, true), i)
		}
		wantLimited(t, ep, ep.call(b, sc, true))
	}
	// And every one of them is still limited after the others were used.
	for _, ep := range endpoints() {
		wantLimited(t, ep, ep.call(b, sc, true))
	}
}

func TestACallerThatIsRefusedDoesNotUseTheTenantsBudget(t *testing.T) {
	for _, ep := range endpoints() {
		t.Run(ep.name, func(t *testing.T) {
			b := newBudgetRig(t)
			for range 3 * ep.limit {
				if rec := ep.call(b, nil, true); rec.Code != http.StatusUnauthorized {
					t.Fatalf("no session: %d, want 401: %s", rec.Code, rec.Body.String())
				}
			}
			auditor := b.session(b.tenantA, security.RoleAuditor)
			for range 3 * ep.limit {
				if rec := ep.call(b, auditor, true); rec.Code != http.StatusForbidden {
					t.Fatalf("an auditor: %d, want 403: %s", rec.Code, rec.Body.String())
				}
			}
			if got := ep.calls(b); got != 0 {
				t.Fatalf("a refused caller reached the gateway %d times", got)
			}
			// The tenant's whole budget is still there.
			sc := b.session(b.tenantA, security.RoleAnalyst)
			for i := 1; i <= ep.limit; i++ {
				wantAnswered(t, ep, ep.call(b, sc, true), i)
			}
			wantLimited(t, ep, ep.call(b, sc, true))
		})
	}
}

func TestARequestRefusedAsMalformedDoesNotUseTheBudget(t *testing.T) {
	for _, ep := range endpoints() {
		t.Run(ep.name, func(t *testing.T) {
			b := newBudgetRig(t)
			sc := b.session(b.tenantA, security.RoleAnalyst)
			for range 3 * ep.limit {
				if rec := ep.malformed(b, sc); rec.Code != http.StatusBadRequest {
					t.Fatalf("malformed request: %d, want 400: %s", rec.Code, rec.Body.String())
				}
			}
			for i := 1; i <= ep.limit; i++ {
				wantAnswered(t, ep, ep.call(b, sc, true), i)
			}
			wantLimited(t, ep, ep.call(b, sc, true))
		})
	}
}

func TestAGatewayFailureCountsAndKeepsItsOwnOutcome(t *testing.T) {
	for _, ep := range endpoints() {
		t.Run(ep.name, func(t *testing.T) {
			b := newBudgetRig(t)
			ep.breakGateway(b)
			sc := b.session(b.tenantA, security.RoleAnalyst)
			for i := 1; i <= ep.limit; i++ {
				rec := ep.call(b, sc, true)
				wantAnswered(t, ep, rec, i)
				body := mustBody(t, rec)
				if body["reviewReason"] != "AI_GATEWAY_UNAVAILABLE" {
					t.Fatalf("request %d: reviewReason = %v, want AI_GATEWAY_UNAVAILABLE: %s", i, body["reviewReason"], rec.Body.String())
				}
			}
			if got := ep.calls(b); got != ep.limit {
				t.Fatalf("gateway reached %d times, want %d", got, ep.limit)
			}
			wantLimited(t, ep, ep.call(b, sc, true))
			if got := ep.calls(b); got != ep.limit {
				t.Fatalf("a refused request reached the gateway: %d calls, want %d", got, ep.limit)
			}
		})
	}
}

func TestTheBudgetComesBackWhenTheWindowEnds(t *testing.T) {
	b := newBudgetRig(t)
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	b.rt.limits.explainDecisionByTenant.now = func() time.Time { return now }
	ep := endpoints()[0]
	sc := b.session(b.tenantA, security.RoleAnalyst)
	for i := 1; i <= ep.limit; i++ {
		wantAnswered(t, ep, ep.call(b, sc, true), i)
	}
	wantLimited(t, ep, ep.call(b, sc, true))
	now = now.Add(aiWindow)
	wantAnswered(t, ep, ep.call(b, sc, true), 1)
}

// An endpoint that is not configured answers 503 as before and does not use
// the budget either.
func TestAnEndpointThatIsNotConfiguredIsNotLimited(t *testing.T) {
	b := newBudgetRig(t)
	b.rt.Classification = nil
	sc := b.session(b.tenantA, security.RoleAnalyst)
	for range 2 * proposeClassificationPerWindow {
		if rec := serve(b, http.MethodPost, "/v1/classifications:propose", budgetProposeBody, sc); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
	}
}
