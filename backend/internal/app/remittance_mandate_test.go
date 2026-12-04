package app_test

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/legal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/obligation"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/remittance"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// The payment-mandate gate on remittance submission (ZTAX-REM-REQ-0001,
// ZTAX-EXC-2026-0018) and provider-profile settlement evidence
// (ZTAX-REM-REQ-0043), through the service, against in-memory ports.

// memAuthorizations is an in-memory port.AuthorizationRepository: tenant
// scoped, append-only, folded on read like the PostgreSQL repository.
type memAuthorizations struct {
	mu      sync.Mutex
	headers map[id.AuthorizationID]legal.Authorization
	events  map[id.AuthorizationID][]legal.Event
}

var _ port.AuthorizationRepository = (*memAuthorizations)(nil)

func newMemAuthorizations() *memAuthorizations {
	return &memAuthorizations{headers: map[id.AuthorizationID]legal.Authorization{}, events: map[id.AuthorizationID][]legal.Event{}}
}

func (m *memAuthorizations) Lock(context.Context) error { return nil }

func (m *memAuthorizations) Create(ctx context.Context, a legal.Authorization, granted legal.Event) error {
	if t, ok := security.MustTenant(ctx); !ok || t != a.TenantID {
		return errs.New(errs.CategoryPolicy, errs.ReasonTenantMismatch, "tenant")
	}
	if err := a.Validate(); err != nil {
		return errs.Wrap(err, errs.CategoryValidation, errs.ReasonInvalidValue, "invalid authorization")
	}
	m.mu.Lock()
	m.headers[a.ID] = a
	m.mu.Unlock()
	return m.AppendEvent(ctx, a.ID, granted)
}

func (m *memAuthorizations) AppendEvent(_ context.Context, authorizationID id.AuthorizationID, e legal.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := append(append([]legal.Event(nil), m.events[authorizationID]...), e)
	if _, err := legal.Fold(m.headers[authorizationID], next); err != nil {
		return errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "history does not fold")
	}
	m.events[authorizationID] = next
	return nil
}

func (m *memAuthorizations) Authorization(ctx context.Context, authorizationID id.AuthorizationID) (legal.Authorization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.headers[authorizationID]
	if t, in := security.MustTenant(ctx); !ok || !in || t != a.TenantID {
		return legal.Authorization{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "no such authorization")
	}
	return legal.Fold(a, m.events[authorizationID])
}

func (m *memAuthorizations) List(ctx context.Context) ([]legal.Authorization, error) {
	m.mu.Lock()
	ids := make([]id.AuthorizationID, 0, len(m.headers))
	for k := range m.headers {
		ids = append(ids, k)
	}
	m.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() > ids[j].String() })
	var out []legal.Authorization
	for _, k := range ids {
		a, err := m.Authorization(ctx, k)
		if errs.CategoryOf(err) == errs.CategoryNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// memRemittances holds one approved instruction and its payee, and appends
// steps only when the history still folds.
type memRemittances struct {
	port.RemittanceRepository
	mu  sync.Mutex
	rem remittance.Remittance
	ben remittance.Beneficiary
}

func (m *memRemittances) Lock(context.Context, string) error { return nil }

func (m *memRemittances) Remittance(_ context.Context, remittanceID id.RemittanceID) (remittance.Remittance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if remittanceID != m.rem.ID {
		return remittance.Remittance{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "no such payment")
	}
	return m.rem, nil
}

func (m *memRemittances) Beneficiary(_ context.Context, beneficiaryID id.BeneficiaryID) (remittance.Beneficiary, error) {
	if beneficiaryID != m.ben.ID {
		return remittance.Beneficiary{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "no such payee")
	}
	return m.ben, nil
}

func (m *memRemittances) AppendStep(_ context.Context, _ id.RemittanceID, s remittance.Step) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := remittance.Fold(m.rem, append(append([]remittance.Step(nil), m.rem.History...), s))
	if err != nil {
		return errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "history does not fold")
	}
	m.rem = next
	return nil
}

// oneObligation is the payment-due obligation the instruction pays.
type oneObligation struct {
	port.ObligationRepository
	o obligation.Obligation
}

func (f oneObligation) Current(context.Context, string) (obligation.Obligation, error) {
	return f.o, nil
}

func (f oneObligation) Assessed(context.Context, []string) (map[string]fiscal.Money, error) {
	return map[string]fiscal.Money{f.o.BusinessKey: *f.o.Assessed}, nil
}

var (
	payer      = id.NewLegalEntityID(uuid.MustParse("01920000-0000-7000-8000-0000000000e1"))
	otherCo    = id.NewLegalEntityID(uuid.MustParse("01920000-0000-7000-8000-0000000000e2"))
	clerk      = id.NewUserID(uuid.MustParse("01920000-0000-7000-8000-0000000000d1"))
	verifier   = id.NewUserID(uuid.MustParse("01920000-0000-7000-8000-0000000000d2"))
	payToday   = time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	asOperator = func() context.Context { return as(security.RoleOperator) }
)

type mandateFixture struct {
	svc   *app.RemittanceService
	store *memRemittances
	auths *memAuthorizations
}

// approvedPayment is an approved IRS payment in the given mode, ready to
// submit but for its mandate.
func approvedPayment(t *testing.T, mode remittance.Mode, withMandates bool) mandateFixture {
	t.Helper()
	amount := fiscaltest.Money(t, "21.00", "USD")
	o := obligation.Obligation{
		ID: id.NewObligationID(uuid.MustParse("01920000-0000-7000-8000-0000000000f1")), TenantID: tenantID,
		BusinessKey: "us-941/le/2026-07-01", Type: "941", Status: obligation.StatusPaymentDue, LegalEntity: payer, Authority: "US-IRS",
		Period:   obligation.Period{Start: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), Due: time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)},
		Assessed: &amount,
	}
	b := remittance.Beneficiary{
		ID: id.NewBeneficiaryID(uuid.MustParse("01920000-0000-7000-8000-0000000000f2")), TenantID: tenantID,
		Country: "US", Authority: "US-IRS", LegalName: "United States Treasury", Rail: remittance.RailACH,
		AccountRef: "vault://payees/us/irs-eftps", Currencies: []string{"USD"}, Source: "EFTPS enrollment", CreatedAt: payToday, CreatedBy: clerk,
	}
	b, err := remittance.FoldBeneficiary(b, []remittance.BeneficiaryEvent{{Seq: 1, Kind: remittance.BeneficiaryCreated, RecordedAt: payToday, RecordedBy: clerk}})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := b.Verify("called the IRS", verifier, payToday)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = remittance.FoldBeneficiary(b, append(b.History, ev)); err != nil {
		t.Fatal(err)
	}
	r := remittance.Remittance{
		ID: id.NewRemittanceID(uuid.MustParse("01920000-0000-7000-8000-0000000000f3")), TenantID: tenantID,
		Obligation: o.ID, ObligationKey: o.BusinessKey, LegalEntity: payer, Authority: "US-IRS",
		PeriodStart: o.Period.Start, PeriodEnd: o.Period.End, PaymentDue: time.Date(2026, 10, 31, 23, 59, 59, 999999000, time.UTC), Timezone: "UTC",
		Amount: amount, Beneficiary: b.ID, FundingRef: "vault://funding/acme/usd", PaymentReference: "941-2026Q3",
		ExecutionDate: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), Mode: mode, CreatedAt: payToday, CreatedBy: clerk,
	}
	if err := r.Seal(); err != nil {
		t.Fatal(err)
	}
	if r, err = remittance.Fold(r, []remittance.Step{{Seq: 1, Kind: remittance.StepCreated, Status: remittance.StatusApprovalRequired, RecordedAt: payToday, RecordedBy: clerk}}); err != nil {
		t.Fatal(err)
	}
	s, err := r.Approve(r.InstructionHash, "", verifier, payToday)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = remittance.Fold(r, append(r.History, s)); err != nil {
		t.Fatal(err)
	}
	f := mandateFixture{store: &memRemittances{rem: r, ben: b}, auths: newMemAuthorizations()}
	var mandates port.AuthorizationRepository
	if withMandates {
		mandates = f.auths
	}
	f.svc = app.NewRemittanceService(f.store, oneObligation{o: o}, nil, mandates, noTx{}, clock.Fixed{Instant: payToday}, idgen.V7{})
	return f
}

// grant records an authorization as an administrator would, and returns it.
func (f mandateFixture) grant(t *testing.T, mut func(*legal.Authorization)) legal.Authorization {
	t.Helper()
	a := legal.Authorization{
		ID: id.NewAuthorizationID(uuid.Must(uuid.NewV7())), TenantID: tenantID, LegalEntity: payer,
		Country: "US", Authority: "US-IRS", Type: legal.AuthPaymentMandate, Permissions: []legal.Permission{legal.PermPayInstruct},
		PeriodFrom: "2026-01", PeriodTo: "2026-12", EffectiveFrom: payToday.AddDate(0, -1, 0), ExpiresAt: payToday.AddDate(1, 0, 0),
		Evidence: []string{"doc:payment-mandate-2026.pdf"}, RecordedAt: payToday, RecordedBy: verifier,
	}
	if mut != nil {
		mut(&a)
	}
	if err := f.auths.Create(system(), a, legal.Event{Seq: 1, Kind: legal.EventGranted, RecordedAt: payToday, RecordedBy: verifier}); err != nil {
		t.Fatal(err)
	}
	return a
}

func refusedForMandate(t *testing.T, f mandateFixture, why string) {
	t.Helper()
	_, err := f.svc.SubmitRemittance(asOperator(), f.store.rem.ID, "")
	if errs.ReasonOf(err) != remittance.ReasonMandateMissing || errs.CategoryOf(err) != errs.CategoryPolicy {
		t.Fatalf("%s: submission was not refused for its mandate: %v", why, err)
	}
	if f.store.rem.Status != remittance.StatusApproved || len(f.store.rem.Submissions()) != 0 {
		t.Fatalf("%s: a refused submission left a step", why)
	}
	v, err := f.svc.Remittance(asOperator(), f.store.rem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Ready || !hasDimension(v, "MANDATE_READY", false) {
		t.Fatalf("%s: the payment reads ready to submit: %+v", why, v.Readiness)
	}
}

func hasDimension(v app.RemittanceView, dim string, ready bool) bool {
	for _, c := range v.Readiness {
		if c.Dimension == dim {
			return c.Ready == ready
		}
	}
	return false
}

func TestREMREQ0001SubmissionNeedsAPaymentMandateInForce(t *testing.T) {
	refusedForMandate(t, approvedPayment(t, remittance.ModeCustomerExecutes, false), "no mandate store wired")
	refusedForMandate(t, approvedPayment(t, remittance.ModeCustomerExecutes, true), "no mandate recorded")

	f := approvedPayment(t, remittance.ModeCustomerExecutes, true)
	f.grant(t, func(a *legal.Authorization) {
		a.Type, a.Permissions = legal.AuthFilingMandate, []legal.Permission{legal.PermSubmit}
	})
	refusedForMandate(t, f, "only a filing mandate")

	f = approvedPayment(t, remittance.ModeCustomerExecutes, true)
	f.grant(t, func(a *legal.Authorization) { a.LegalEntity = otherCo })
	refusedForMandate(t, f, "another legal entity's mandate")

	f = approvedPayment(t, remittance.ModeCustomerExecutes, true)
	f.grant(t, func(a *legal.Authorization) { a.PeriodFrom, a.PeriodTo = "2025-01", "2025-12" })
	refusedForMandate(t, f, "a mandate for other periods")

	f = approvedPayment(t, remittance.ModeCustomerExecutes, true)
	revoked := f.grant(t, nil)
	if err := f.auths.AppendEvent(system(), revoked.ID, legal.Event{Seq: 2, Kind: legal.EventRevoked, Reason: "customer withdrew it",
		RecordedAt: payToday, RecordedBy: verifier}); err != nil {
		t.Fatal(err)
	}
	refusedForMandate(t, f, "a revoked mandate")

	f = approvedPayment(t, remittance.ModeCustomerExecutes, true)
	m := f.grant(t, nil)
	v, err := f.svc.Remittance(asOperator(), f.store.rem.ID)
	if err != nil || !v.Ready || !hasDimension(v, "MANDATE_READY", true) {
		t.Fatalf("a payment with a mandate in force reads unready: %v %+v", err, v.Readiness)
	}
	if v, err = f.svc.SubmitRemittance(asOperator(), f.store.rem.ID, ""); err != nil || v.Status != remittance.StatusSubmitted {
		t.Fatalf("a payment under mandate %s was refused: %v", m.ID, err)
	}
	if !hasDimension(v, "MANDATE_READY", true) {
		t.Fatalf("a submitted payment reads unready: %+v", v.Readiness)
	}
}

// Direct debit and managed orchestration are refused on a mandate to
// instruct; each needs a mandate naming it.
func TestREMREQ0001DirectDebitAndManagedOrchestrationNeedTheirOwnMandate(t *testing.T) {
	for mode, perm := range map[remittance.Mode]legal.Permission{
		remittance.ModeDirectDebit: legal.PermPayDirectDebit,
		remittance.ModeManaged:     legal.PermPayManaged,
	} {
		f := approvedPayment(t, mode, true)
		f.grant(t, nil)
		refusedForMandate(t, f, string(mode)+" on a mandate to instruct")

		f = approvedPayment(t, mode, true)
		f.grant(t, func(a *legal.Authorization) { a.Permissions = []legal.Permission{perm} })
		if v, err := f.svc.SubmitRemittance(asOperator(), f.store.rem.ID, ""); err != nil || v.Status != remittance.StatusSubmitted {
			t.Fatalf("%s under a mandate granting %s was refused: %v", mode, perm, err)
		}
	}
}

// ZTAX-REM-REQ-0043: settlement evidence is the mode's provider profile's.
func TestREMREQ0043ManualEvidenceSettlesOnlyWhereTheProviderProfileSaysSo(t *testing.T) {
	f := approvedPayment(t, remittance.ModeCustomerExecutes, true)
	f.grant(t, nil)
	f.svc.WithProviderProfiles(remittance.ProviderProfiles{
		remittance.ModeCustomerExecutes: {ID: "US-ACH-BANK", SettlementEvidence: []remittance.Evidence{remittance.EvidenceBankStatement}},
	})
	if _, err := f.svc.SubmitRemittance(asOperator(), f.store.rem.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.RecordStatus(asOperator(), f.store.rem.ID, app.StatusInput{Status: remittance.StatusSettled,
		Evidence: remittance.EvidenceManual, ProviderRef: "M-1", Raw: "operator saw it in the portal"})
	if errs.ReasonOf(err) != remittance.ReasonPaymentBlocked {
		t.Fatalf("manual evidence settled a payment whose profile does not define it: %v", err)
	}

	// A mode the profiles do not name settles on nothing.
	g := approvedPayment(t, remittance.ModeOfflineManual, true)
	g.grant(t, nil)
	g.svc.WithProviderProfiles(remittance.ProviderProfiles{})
	if _, err := g.svc.SubmitRemittance(asOperator(), g.store.rem.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = g.svc.RecordStatus(asOperator(), g.store.rem.ID, app.StatusInput{Status: remittance.StatusSettled,
		Evidence: remittance.EvidenceBankStatement, ProviderRef: "S-1", Raw: "statement line"})
	if errs.ReasonOf(err) != remittance.ReasonPaymentBlocked {
		t.Fatalf("a mode with no provider profile settled: %v", err)
	}
}
