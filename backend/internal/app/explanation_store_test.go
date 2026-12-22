package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway/gatewaytest"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
)

// Stored explanations and the templates that spare a model call. A decision's
// explanation input holds labels and placeholder names only, so two decisions
// of one rule shape need one model answer between them, filled with each
// one's own figures.

// memExplanations is an in-memory port.ExplanationRepository, scoped by the
// session's tenant like the store.
type memExplanations struct {
	mu        sync.Mutex
	templates map[string]ai.ExplanationTemplate
	attempts  map[string][]ai.StoredExplanation
	committed []ai.PendingExplanation
}

func newMemExplanations() *memExplanations {
	return &memExplanations{templates: map[string]ai.ExplanationTemplate{}, attempts: map[string][]ai.StoredExplanation{}}
}

func tenantKey(ctx context.Context) string {
	sc, _ := security.From(ctx)
	return sc.Tenant().String()
}

func (m *memExplanations) Template(ctx context.Context, uc ai.AiUseCase, shape string) (ai.ExplanationTemplate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.templates[tenantKey(ctx)+"|"+string(uc)+"|"+shape]
	return t, ok, nil
}

func (m *memExplanations) AddTemplate(ctx context.Context, t ai.ExplanationTemplate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey(ctx) + "|" + string(t.UseCase) + "|" + t.ShapeDigest
	if _, ok := m.templates[k]; !ok {
		m.templates[k] = t
	}
	return nil
}

func (m *memExplanations) Latest(ctx context.Context, d id.DecisionID) (ai.StoredExplanation, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	as := m.attempts[tenantKey(ctx)+"|"+d.String()]
	if len(as) == 0 {
		return ai.StoredExplanation{}, false, nil
	}
	e := as[len(as)-1]
	if e.ShapeDigest != "" {
		t := m.templates[tenantKey(ctx)+"|"+string(e.UseCase)+"|"+e.ShapeDigest]
		e.Template = &t
	}
	return e, true, nil
}

func (m *memExplanations) Append(ctx context.Context, e ai.StoredExplanation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey(ctx) + "|" + e.DecisionID.String()
	e.Attempt = len(m.attempts[k]) + 1
	m.attempts[k] = append(m.attempts[k], e)
	return nil
}

func (m *memExplanations) Unanswered(ctx context.Context, uc ai.AiUseCase, shape string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, as := range m.attempts {
		if !strings.HasPrefix(k, tenantKey(ctx)+"|") {
			continue
		}
		for _, e := range as {
			if e.UseCase == uc && e.RequestShape == shape && e.Source == ai.ExplanationFromModel && e.Status != "ANSWERED" {
				n++
			}
		}
	}
	return n, nil
}

func (m *memExplanations) Unexplained(ctx context.Context, _ time.Time, limit int) ([]ai.PendingExplanation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ai.PendingExplanation
	for _, p := range m.committed {
		if len(m.attempts[p.Tenant.String()+"|"+p.Decision.String()]) == 0 && len(out) < limit {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memExplanations) attemptsFor(d id.DecisionID) []ai.StoredExplanation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts[tenantID.String()+"|"+d.String()]
}

// decisionsReader serves several decisions under the session's tenant.
type decisionsReader map[id.DecisionID]app.RecordedDecision

func (r decisionsReader) Decision(ctx context.Context, did id.DecisionID) (app.RecordedDecision, error) {
	sc, _ := security.From(ctx)
	rd, ok := r[did]
	if !ok || rd.Record.TenantID != sc.Tenant() {
		return app.RecordedDecision{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "not found")
	}
	return rd, nil
}

// withFigures is the synthetic decision with other figures and a new id: the
// same rule shape, a different decision.
func withFigures(t *testing.T, net, tax, total string) app.RecordedDecision {
	t.Helper()
	rd := syntheticDecision(t, tenantID)
	usd := fiscal.Currency("USD")
	m := func(s string) fiscal.Money { return fiscaltest.Money(t, s, usd) }
	doc := rd.Result.Document
	doc.Totals.Net, doc.Totals.CustomerTax, doc.Totals.CustomerTotal = m(net), m(tax), m(total)
	it := &doc.Items[0]
	it.Amount = m(net)
	base := m(net)
	c := &it.Components[0]
	c.Base, c.Raw, c.Amount, c.Charged = &base, m(tax), m(tax), m(tax)
	return rd
}

type storeRig struct {
	svc       *app.DecisionExplanationService
	transport *gatewaytest.Fake
	store     *memExplanations
}

// newStoreRig answers every call with text, citing whichever decision was asked
// about, as the Gateway would.
func newStoreRig(t *testing.T, text string, decisions ...app.RecordedDecision) *storeRig {
	t.Helper()
	reader := decisionsReader{}
	store := newMemExplanations()
	for _, rd := range decisions {
		reader[rd.Record.DecisionID] = rd
		store.committed = append(store.committed, ai.PendingExplanation{Tenant: rd.Record.TenantID, Decision: rd.Record.DecisionID})
	}
	transport := &gatewaytest.Fake{Respond: func(_ context.Context, call gateway.Call) (gateway.Reply, error) {
		return decisionReply(call.SubjectRef, text), nil
	}}
	client := explainClient(t, transport, decisionPolicy(t), explainCell, nil)
	svc := app.NewDecisionExplanationService(client, reader).
		WithStore(store, clock.Fixed{Instant: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)})
	return &storeRig{svc: svc, transport: transport, store: store}
}

func TestASecondDecisionOfTheSameShapeIsExplainedWithNoModelCallAndItsOwnFigures(t *testing.T) {
	first := withFigures(t, "40.00", "3.20", "43.20")
	second := withFigures(t, "250.00", "20.00", "270.00")
	rig := newStoreRig(t, goodTemplate, first, second)
	ctx := as(security.RoleAnalyst)

	o1, err := rig.svc.Explain(ctx, first.Record.DecisionID)
	if err != nil || o1.Status != app.ExplanationAnswered || o1.Source != ai.ExplanationFromModel {
		t.Fatalf("first = %+v, %v", o1, err)
	}
	o2, err := rig.svc.Explain(ctx, second.Record.DecisionID)
	if err != nil || o2.Status != app.ExplanationAnswered || o2.Source != ai.ExplanationFromTemplate {
		t.Fatalf("second = %+v, %v", o2, err)
	}
	if n := len(rig.transport.Calls()); n != 1 {
		t.Fatalf("model calls = %d, want 1: the second decision has the first one's shape", n)
	}
	want := "The xt.voice-tax rule applied a rate of 0.08 to a base of 250.00, charging 20.00 USD; " +
		"net 250.00, tax 20.00, customer total 270.00 under bundle training-telecom-2026.10."
	if o2.Explanation != want {
		t.Fatalf("second text = %q\nwant %q", o2.Explanation, want)
	}
	if strings.Contains(o2.Explanation, "40.00") || strings.Contains(o2.Explanation, "3.20") {
		t.Fatalf("the second decision shows the first one's figures: %q", o2.Explanation)
	}
	if len(o2.CitedIDs) != 1 || o2.CitedIDs[0] != second.Record.DecisionID.String() {
		t.Fatalf("second cites %v, want only itself", o2.CitedIDs)
	}
	if !o2.HasProvenance || o2.Provenance.PromptProfile != "prompt:explain-decision-rules-v1" {
		t.Fatalf("second provenance = %+v, want the call that wrote the template", o2.Provenance)
	}
	for _, rd := range []app.RecordedDecision{first, second} {
		as := rig.store.attemptsFor(rd.Record.DecisionID)
		if len(as) != 1 || as[0].Status != "ANSWERED" || as[0].ShapeDigest == "" {
			t.Fatalf("attempts for %s = %+v", rd.Record.DecisionID, as)
		}
	}
}

func TestADecisionOfAnotherShapeStillGoesToTheModel(t *testing.T) {
	first := syntheticDecision(t, tenantID)
	other := syntheticDecision(t, tenantID)
	other.Result.Document.Items[0].Components[0].Version = "2026-07-01"
	rig := newStoreRig(t, goodTemplate, first, other)
	ctx := as(security.RoleAnalyst)
	for _, rd := range []app.RecordedDecision{first, other} {
		if o, err := rig.svc.Explain(ctx, rd.Record.DecisionID); err != nil || o.Source != ai.ExplanationFromModel {
			t.Fatalf("outcome = %+v, %v", o, err)
		}
	}
	if n := len(rig.transport.Calls()); n != 2 {
		t.Fatalf("model calls = %d, want 2: a new component version is a new shape", n)
	}
}

func TestAnExplainedDecisionIsServedAgainWithNoModelCall(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	rig := newStoreRig(t, goodTemplate, rd)
	ctx := as(security.RoleAnalyst)
	o1, err := rig.svc.Explain(ctx, rd.Record.DecisionID)
	if err != nil {
		t.Fatal(err)
	}
	o2, err := rig.svc.Explain(ctx, rd.Record.DecisionID)
	if err != nil || o2.Explanation != o1.Explanation || o2.Status != app.ExplanationAnswered {
		t.Fatalf("again = %+v, %v", o2, err)
	}
	if n := len(rig.transport.Calls()); n != 1 {
		t.Fatalf("model calls = %d, want 1", n)
	}
	if n := len(rig.store.attemptsFor(rd.Record.DecisionID)); n != 1 {
		t.Fatalf("attempts = %d, want 1: reading it again records nothing", n)
	}
}

func TestAnUnusableAnswerIsRecordedAndMakesNoTemplate(t *testing.T) {
	first := syntheticDecision(t, tenantID)
	second := syntheticDecision(t, tenantID)
	rig := newStoreRig(t, "The {c1_id} rule charged 8 percent.", first, second)
	ctx := as(security.RoleAnalyst)
	o, err := rig.svc.Explain(ctx, first.Record.DecisionID)
	if err != nil || o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable {
		t.Fatalf("outcome = %+v, %v", o, err)
	}
	if as := rig.store.attemptsFor(first.Record.DecisionID); len(as) != 1 || as[0].ShapeDigest != "" || as[0].Source != ai.ExplanationFromModel {
		t.Fatalf("attempts = %+v", as)
	}
	// Nothing was held for the shape, so the next decision asks the model.
	if _, err := rig.svc.Explain(ctx, second.Record.DecisionID); err != nil {
		t.Fatal(err)
	}
	if n := len(rig.transport.Calls()); n != 2 {
		t.Fatalf("model calls = %d, want 2", n)
	}
}

func TestAnUnreachableAIPlaneIsNotRecordedSoTheNextAttemptTriesAgain(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	rig := newStoreRig(t, goodTemplate, rd)
	rig.transport.Respond = nil
	rig.transport.Err = downErr()
	o, err := rig.svc.Explain(bounded(t), rd.Record.DecisionID)
	if err != nil || o.ReviewReason != gateway.ReasonGatewayUnavailable {
		t.Fatalf("outcome = %+v, %v", o, err)
	}
	if as := rig.store.attemptsFor(rd.Record.DecisionID); len(as) != 0 {
		t.Fatalf("attempts = %+v, want none", as)
	}
}

func TestATemplateIsNotSharedAcrossTenants(t *testing.T) {
	mine := syntheticDecision(t, tenantID)
	theirs := syntheticDecision(t, otherTenant)
	rig := newStoreRig(t, goodTemplate, mine, theirs)
	if _, err := rig.svc.Explain(as(security.RoleAnalyst), mine.Record.DecisionID); err != nil {
		t.Fatal(err)
	}
	ctx := security.Into(context.Background(), security.System(otherTenant))
	o, err := rig.svc.Explain(ctx, theirs.Record.DecisionID)
	if err != nil || o.Source != ai.ExplanationFromModel {
		t.Fatalf("other tenant = %+v, %v: it must not reuse this tenant's template", o, err)
	}
}

func TestTheWorkerExplainsAsTheSystemAndKeepsToItsBudget(t *testing.T) {
	// Three decisions of three shapes, a budget of two model calls.
	var ds []app.RecordedDecision
	for _, v := range []string{"2026-01-01", "2026-02-01", "2026-03-01"} {
		rd := syntheticDecision(t, tenantID)
		rd.Result.Document.Items[0].Components[0].Version = v
		ds = append(ds, rd)
	}
	rig := newStoreRig(t, goodTemplate, ds...)
	w := app.NewExplanationWorker(rig.svc, rig.store, clock.System{}, app.ExplanationWorkerConfig{Lookback: time.Hour, MaxModelCalls: 2})

	p, err := w.Work(context.Background())
	if err != nil || p.ModelCalls != 2 || p.Stopped == "" {
		t.Fatalf("first pass = %+v, %v", p, err)
	}
	p, err = w.Work(context.Background())
	if err != nil || p.ModelCalls != 1 || p.Seen != 1 {
		t.Fatalf("second pass = %+v, %v", p, err)
	}
	p, err = w.Work(context.Background())
	if err != nil || p.Seen != 0 {
		t.Fatalf("third pass = %+v, %v: every decision has an attempt", p, err)
	}
}

func TestTheWorkerSpendsNothingOnAShapeItHasExplained(t *testing.T) {
	ds := []app.RecordedDecision{
		withFigures(t, "10.00", "0.80", "10.80"),
		withFigures(t, "20.00", "1.60", "21.60"),
		withFigures(t, "30.00", "2.40", "32.40"),
	}
	rig := newStoreRig(t, goodTemplate, ds...)
	w := app.NewExplanationWorker(rig.svc, rig.store, clock.System{}, app.ExplanationWorkerConfig{Lookback: time.Hour, MaxModelCalls: 5})
	p, err := w.Work(context.Background())
	if err != nil || p.Seen != 3 || p.ModelCalls != 1 || p.FromTemplate != 2 {
		t.Fatalf("pass = %+v, %v", p, err)
	}
}

func TestTheWorkerStopsWhenTheAIPlaneIsDown(t *testing.T) {
	ds := []app.RecordedDecision{syntheticDecision(t, tenantID), syntheticDecision(t, tenantID)}
	rig := newStoreRig(t, goodTemplate, ds...)
	rig.transport.Respond = nil
	rig.transport.Err = downErr()
	w := app.NewExplanationWorker(rig.svc, rig.store, clock.System{}, app.ExplanationWorkerConfig{Lookback: time.Hour})
	p, err := w.Work(bounded(t))
	if err != nil || p.Seen != 1 || !strings.Contains(p.Stopped, "unavailable") {
		t.Fatalf("pass = %+v, %v", p, err)
	}
	for _, rd := range ds {
		if as := rig.store.attemptsFor(rd.Record.DecisionID); len(as) != 0 {
			t.Fatalf("attempts = %+v, want none: the next pass tries again", as)
		}
	}
}

func TestTheWorkerStopsWhenTheUseCaseIsRefused(t *testing.T) {
	ds := []app.RecordedDecision{syntheticDecision(t, tenantID), syntheticDecision(t, tenantID)}
	rig := newStoreRig(t, goodTemplate, ds...)
	rig.transport.Respond = nil
	rig.transport.Err = errs.New(errs.CategoryPolicy, ai.ReasonKillSwitchEngaged, "refused")
	w := app.NewExplanationWorker(rig.svc, rig.store, clock.System{}, app.ExplanationWorkerConfig{Lookback: time.Hour})
	p, err := w.Work(context.Background())
	if err != nil || p.Seen != 1 || !strings.Contains(p.Stopped, string(ai.ReasonKillSwitchEngaged)) {
		t.Fatalf("pass = %+v, %v", p, err)
	}
}

func TestATemplateWrittenUnderAnotherPromptIsNotServed(t *testing.T) {
	first := withFigures(t, "40.00", "3.20", "43.20")
	second := withFigures(t, "250.00", "20.00", "270.00")
	rig := newStoreRig(t, goodTemplate, first, second)
	rig.svc.WithPromptKey("train:1|prompt:explain-decision-rules-v1@1.2.0#aaaa")
	ctx := as(security.RoleAnalyst)
	if _, err := rig.svc.Explain(ctx, first.Record.DecisionID); err != nil {
		t.Fatal(err)
	}
	// The prompt changes: the template for this shape was written under the
	// old one and is not found.
	rig.svc.WithPromptKey("train:1|prompt:explain-decision-rules-v1@1.3.0#bbbb")
	o, err := rig.svc.Explain(ctx, second.Record.DecisionID)
	if err != nil || o.Source != ai.ExplanationFromModel {
		t.Fatalf("outcome = %+v, %v: a template from another prompt was served", o, err)
	}
	if n := len(rig.transport.Calls()); n != 2 {
		t.Fatalf("model calls = %d, want 2", n)
	}
}

func TestThePromptKeyFollowsTheRoutedPromptsTextAndVersion(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	reg := write("registry.json", `{"use_cases":[{"use_case_id":"explain-decision-rules","route":{"prompt_profile":"prompt:x-v1"}}]}`)
	profiles := func(version, text string) string {
		return write("profiles.json", `{"profiles":[{"profile_id":"prompt:other","version":"9.9.9","system_prompt":"other"},`+
			`{"profile_id":"prompt:x-v1","version":"`+version+`","system_prompt":"`+text+`"}]}`)
	}
	key := func(train, version, text string) string {
		t.Helper()
		k, err := app.ExplanationPromptKey(train, reg, profiles(version, text), app.ExplainDecisionUseCase)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	base := key("1", "1.2.0", "Explain the rules.")
	if !strings.HasPrefix(base, "train:1|prompt:x-v1@1.2.0#") {
		t.Fatalf("key = %q", base)
	}
	if base != key("1", "1.2.0", "Explain the rules.") {
		t.Fatal("the key is not stable for one prompt")
	}
	for name, other := range map[string]string{
		"text":    key("1", "1.2.0", "Explain the rules plainly."),
		"version": key("1", "1.3.0", "Explain the rules."),
		"train":   key("2", "1.2.0", "Explain the rules."),
	} {
		if other == base {
			t.Errorf("a changed %s keeps the key %q", name, base)
		}
	}
	if k, err := app.ExplanationPromptKey("1", "", "", app.ExplainDecisionUseCase); err != nil || k != "train:1" {
		t.Fatalf("no profile file: %q, %v", k, err)
	}
	if _, err := app.ExplanationPromptKey("1", reg, write("empty.json", `{"profiles":[]}`), app.ExplainDecisionUseCase); err == nil {
		t.Fatal("a profile file without the routed prompt was accepted")
	}
}

func TestHeldReadsWhatIsHeldAndNeverCallsTheModel(t *testing.T) {
	rd := withFigures(t, "250.00", "20.00", "270.00")
	rig := newStoreRig(t, goodTemplate, rd)
	ctx := as(security.RoleAnalyst)
	if _, err := rig.svc.Held(ctx, rd.Record.DecisionID); errs.ReasonOf(err) != errs.ReasonNotFound {
		t.Fatalf("nothing held: err = %v, want NOT_FOUND", err)
	}
	if _, err := rig.svc.Explain(ctx, rd.Record.DecisionID); err != nil {
		t.Fatal(err)
	}
	// A new prompt does not hide the decision's own checked answer.
	rig.svc.WithPromptKey("train:2|prompt:explain-decision-rules-v1@9.9.9#cccc")
	o, err := rig.svc.Held(ctx, rd.Record.DecisionID)
	if err != nil || o.Status != app.ExplanationAnswered || !strings.Contains(o.Explanation, "customer total 270.00") {
		t.Fatalf("held = %+v, %v", o, err)
	}
	if o2, err := rig.svc.Explain(ctx, rd.Record.DecisionID); err != nil || o2.Explanation != o.Explanation {
		t.Fatalf("explain again = %+v, %v", o2, err)
	}
	if n := len(rig.transport.Calls()); n != 1 {
		t.Fatalf("model calls = %d, want 1", n)
	}
	if _, err := rig.svc.Held(as(security.RoleAuditor), rd.Record.DecisionID); errs.ReasonOf(err) != errs.ReasonForbidden {
		t.Fatalf("auditor: err = %v, want FORBIDDEN", err)
	}
}

func TestHeldShowsARecordedRefusalWithItsReason(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	rig := newStoreRig(t, "The {c1_id} rule charged 8 percent.", rd)
	ctx := as(security.RoleAnalyst)
	if _, err := rig.svc.Explain(ctx, rd.Record.DecisionID); err != nil {
		t.Fatal(err)
	}
	o, err := rig.svc.Held(ctx, rd.Record.DecisionID)
	if err != nil || o.Status != app.ExplanationReviewRequired || o.ReviewReason != ai.ReasonExplanationReplyUnusable || o.Explanation != "" {
		t.Fatalf("held = %+v, %v", o, err)
	}
}

func TestARuleNamedWithADigitIsWrittenByItsPlaceholder(t *testing.T) {
	rd := syntheticDecision(t, tenantID)
	rd.Result.Document.Items[0].Components[0].Name = "XT excise tax (§186-e)"
	rig := newStoreRig(t, "Summary: tax {customer_tax}.\nmobile voice: {c1_name} ({c1_id}) {c1_charged}, charged to the customer.", rd)
	o, err := rig.svc.Explain(as(security.RoleAnalyst), rd.Record.DecisionID)
	if err != nil || o.Status != app.ExplanationAnswered {
		t.Fatalf("outcome = %+v, %v", o, err)
	}
	if !strings.Contains(o.Explanation, "XT excise tax (§186-e) (xt.voice-tax) 3.20") {
		t.Fatalf("text = %q", o.Explanation)
	}
}

func TestTheWorkerStopsPayingForAShapeTheModelKeepsAnsweringUnusably(t *testing.T) {
	ds := []app.RecordedDecision{
		withFigures(t, "10.00", "0.80", "10.80"), withFigures(t, "20.00", "1.60", "21.60"),
		withFigures(t, "30.00", "2.40", "32.40"), withFigures(t, "40.00", "3.20", "43.20"),
	}
	rig := newStoreRig(t, "The {c1_id} rule charged 8 percent.", ds...)
	w := app.NewExplanationWorker(rig.svc, rig.store, clock.System{}, app.ExplanationWorkerConfig{Lookback: time.Hour, MaxModelCalls: 10})
	p, err := w.Work(context.Background())
	if err != nil || p.Seen != 4 || p.ModelCalls != 2 || p.HeldBack != 2 {
		t.Fatalf("pass = %+v, %v: two unusable answers, then the shape is held back", p, err)
	}
	if n := len(rig.transport.Calls()); n != 2 {
		t.Fatalf("model calls = %d, want 2", n)
	}
	held := rig.store.attemptsFor(ds[3].Record.DecisionID)
	if len(held) != 1 || held[0].ReviewReason != ai.ReasonExplanationShapeUnanswered || held[0].Source != ai.ExplanationFromNone {
		t.Fatalf("held-back attempt = %+v", held)
	}
	// A person asking still reaches the model.
	o, err := rig.svc.Explain(as(security.RoleAnalyst), ds[3].Record.DecisionID)
	if err != nil || o.Source != ai.ExplanationFromModel {
		t.Fatalf("person = %+v, %v", o, err)
	}
	// Under a new prompt the shape is a new shape, and gets its chance.
	rig.svc.WithPromptKey("train:1|prompt:explain-decision-rules-v1@1.3.0#dddd")
	if o, err := rig.svc.Explain(security.Into(context.Background(), security.System(tenantID)), ds[0].Record.DecisionID); err != nil || o.Source != ai.ExplanationFromModel {
		t.Fatalf("new prompt = %+v, %v", o, err)
	}
}
