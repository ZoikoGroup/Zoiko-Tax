package http

import (
	"context"
	"log/slog"
	"math"
	"net/http"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rule"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
	"github.com/zoikogroup/zoikotax/backend/internal/transport/http/gen"
)

// Readiness reports whether the cell can serve. It is an interface so the
// router does not import the persistence adapter (ADR-0007 §2.5).
type Readiness interface {
	Ready(ctx context.Context) error
}

// Router builds the cell's HTTP surface.
type Router struct {
	auth  *app.AuthService
	admin *app.AdminService
	users port.UserRepository
	ready Readiness
	log   *slog.Logger
	ids   idgen.Generator

	// SecureCookies sets the Secure flag and the __Host- cookie prefix. It is
	// false only for plain-HTTP local development; see setSessionCookie for
	// why the name changes with it.
	SecureCookies bool
	// TrustProxy honours X-Forwarded-For. False unless the deployment actually
	// sits behind a proxy, because an unconditionally trusted header is a
	// header a client can forge.
	TrustProxy bool

	// Trains are the seven release-train versions, reported by /v1/capabilities
	// so a caller can name the exact combination that produced a response. A
	// struct rather than a map, so a train the contract adds is a field the
	// caller must set rather than a key it can forget.
	Trains Trains
	// Cell and Region identify this cell.
	Cell, Region, Environment string
	// Authoritative is false until A4. The Build Plan permits no authoritative
	// fiscal output before then, and the capabilities surface says so rather
	// than leaving a caller to assume.
	Authoritative bool

	// Tracer opens the request spans. Nil is a no-op provider, so a router
	// built without telemetry traces nothing rather than failing.
	Tracer trace.TracerProvider

	// Content is the active rule bundle, or nil in a cell deployed without one.
	// It is the Holder rather than the Bundle, so that a later activation swaps
	// under a live process and /v1/capabilities reports what is running now
	// rather than what was running at boot (ADR-0005 §2.6).
	Content *rule.Holder

	// Determination serves quote, commit, decisions and replay. Nil in a cell
	// deployed without an evidence store, which answers all four with 503
	// rather than serving the parts that happen not to write.
	Determination *app.DeterminationService

	// Models is the Governed Model Gateway client (ADR-0006): the only route
	// from this process to the AI plane. Every result it returns is an
	// advisory type, and nothing in the transport converts one into a fiscal
	// value (ADR-0006 §2.6). Nil in a router built without one.
	Models port.ModelGateway

	// Classification proposes advisory ontology mappings through Models. Nil
	// in a router built without one, which answers 503.
	Classification *app.ClassificationService

	// ClassificationDecisions saves reviewers' decisions on those proposals. It
	// writes its own table only. Nil answers 503.
	ClassificationDecisions *app.ClassificationDecisionService

	// ObligationExplanation asks the AI plane to explain one obligation,
	// through Models. Nil answers 503, as when there is no Determination to
	// read the obligation from.
	ObligationExplanation *app.ObligationExplanationService

	// DecisionExplanation asks the AI plane to explain the rules one committed
	// decision applied, through Models. A service of its own: Determination
	// holds no gateway. Nil answers 503, as when there is no Determination to
	// read the decision from.
	DecisionExplanation *app.DecisionExplanationService

	// Refunds serves POST /v1/transactions:refund and the refund reads and
	// provider reports. Nil in a cell deployed without the determination
	// surface, which answers 503.
	Refunds *app.RefundService

	// Webhooks administers webhook subscriptions and reads their deliveries.
	// Nil in a cell with no webhook key, which answers 503.
	Webhooks *app.WebhookService

	// Batches serves POST /v1/batches and GET /v1/jobs/{id}. Nil wherever
	// Determination is, since every item takes the commit path.
	Batches *app.BatchService

	// Seals serves the period seals, their verification and decisions'
	// inclusion proofs. Nil in a cell with no seal keyring, which answers
	// 503.
	Seals *app.SealService

	// Documents serves the fiscal documents. Nil wherever Determination is,
	// since documents present its decisions.
	Documents *app.DocumentService

	// Periods serves the subledger's legal periods: close, amendment
	// windows, and reopening on approval. Nil wherever Determination is.
	Periods *app.PeriodService

	// Reconciliations runs and resolves R1–R7 over a legal period. Nil
	// wherever Determination is.
	Reconciliations *app.ReconciliationService

	// Retention serves retention policies, legal holds and the disposition
	// verdict.
	Retention *app.RetentionService

	// Legal serves the LegalAuthorization matrix, customer authorizations
	// and the gate that resolves the two.
	Legal *app.LegalService

	// Compliance serves compliance packages: preparation, review, approval,
	// submission and the authority's answer. Nil when determination is not
	// wired, since packages execute the obligations commits assess.
	Compliance *app.ComplianceService

	// Remittance serves payee master data and payment instructions. Nil
	// when determination is not wired, since payments pay the obligations
	// commits assess.
	Remittance *app.RemittanceService

	// Contributions serves provider contributions: the source event
	// explorer, quarantine and release, and a period's control totals.
	Contributions *app.ProviderContributionService

	// ERP serves the ERP journal bridge — sealed export batches, dispatch
	// through the outbox, the ERP's recorded answers — and the
	// subledger-to-GL reconciliation. It reads posted journals from the store,
	// so it is served wherever the store is.
	ERP *app.ERPService

	// Notices serves regulatory notice and appeal intake (W17). It needs
	// only the store, so it is served wherever the store is.
	Notices *app.NoticeService

	// Workpapers serves regulatory workpapers (OBL-07): deterministic builds
	// from the contribution ledger and the subledger, evidence-linked
	// adjustments and resolutions, freeze and two-person approval.
	Workpapers *app.WorkpaperService
	// Registrations serves the registration ledger and the exemption
	// certificates held as evidence (Doc 17). It reads and writes those
	// records only, so it is served wherever the store is.
	Registrations *app.RegistrationService
	// RegulatoryChanges serves the regulatory change feed, impact
	// assessments and review recommendations (Doc 03 WF-05, WF-09; Sidebar
	// WF-02). It writes its own ledgers only and publishes no content.
	RegulatoryChanges *app.RegulatoryChangeService
	// SourceWatch serves the watched official sources, what the checks of
	// them found and the alerts raised. It writes its own tables, and a
	// regulatory change through RegulatoryChanges.
	SourceWatch *app.SourceWatchService

	// Crosswalks serves the vendor crosswalk library and RuleChanges the
	// rule approval queue (the content workbench). Neither reads or writes a
	// rule bundle, a pack activation or a tax result.
	Crosswalks  *app.CrosswalkService
	RuleChanges *app.RuleChangeService

	// Entitlements serves the commercial entitlement register, subscription
	// plans and metered usage (Doc 18). It reads the cell's coverage and
	// its own records, so it is served wherever the store is.
	Entitlements *app.EntitlementService

	// CTC serves global e-invoicing and continuous transaction controls
	// (Doc 21): country applicability, format validation and authority
	// submissions over committed fiscal documents. It reads documents from
	// the store, so it is served wherever the store is.
	CTC *app.CTCService

	// Shadow serves shadow assurance: comparator profiles, comparison runs
	// and their discrepancies. Nil when the cell has no evidence store to
	// read committed results from.
	Shadow *app.ShadowService

	// Migration serves migration programs: snapshots, mappings, AS_KNOWN
	// runs, exceptions and the cutover state machine.
	Migration *app.MigrationService

	// Support serves the customer support triage queue. It reads and writes
	// support cases only, so it is served wherever the store is.
	Support *app.SupportService

	// Dashboard serves the Tax Command Center. It reads what was recorded
	// and needs no content, so it is served wherever the store is.
	Dashboard *app.DashboardService

	// Credentials sends invitations and password resets, and redeems their
	// links. Nil in a cell that sends no mail, which answers 503.
	Credentials *app.CredentialService

	// Contact delivers the public contact form. Nil in a cell with no mail
	// or no inbox, which answers 503.
	Contact *app.ContactService

	// limits are the windows on the public routes that send mail or try a
	// credential.
	limits limits
}

// Trains are the seven release-train versions, as the contract names them.
type Trains = gen.Trains

// NewRouter wires the surface.
func NewRouter(auth *app.AuthService, admin *app.AdminService, users port.UserRepository, ready Readiness, log *slog.Logger, ids idgen.Generator) *Router {
	return &Router{auth: auth, admin: admin, users: users, ready: ready, log: mustLogger(log), ids: ids, limits: newLimits()}
}

// Route is one entry in the surface.
//
// The routes are a table rather than a sequence of mux.Handle calls so that
// they are *data*, and can be compared with the contract. The request and
// response types are generated from contracts/openapi (package gen); routing is
// not, because the generated server interface would bring a runtime module into
// the request path. contract_test.go covers that half instead, comparing this
// table against the same contract in both directions — an endpoint the contract
// does not declare fails, and so does a declared endpoint nothing routes.
//
// Roles are part of the table for the same reason they were part of each
// Handle call: an endpoint that forgets its authorization is a visibly missing
// field rather than a default it inherited.
type Route struct {
	Method  string
	Pattern string
	// Public marks a route that requires no session. Each has a reason
	// recorded at its declaration.
	Public bool
	// Roles are the roles permitted. Empty with Public false means any
	// authenticated subject.
	Roles []security.Role
}

// routes is the cell's HTTP surface.
func (rt *Router) routes() []struct {
	Route
	handler http.HandlerFunc
} {
	admin := security.RoleAdmin
	operator, analyst, auditor := security.RoleOperator, security.RoleAnalyst, security.RoleAuditor
	return []struct {
		Route
		handler http.HandlerFunc
	}{
		// Health probes. Unauthenticated by design: an orchestrator has no
		// session, and a readiness probe that needs a credential is a readiness
		// probe that fails during a credential outage for the wrong reason.
		// They are deliberately absent from the contract — see its preamble.
		{Route{"GET", "/healthz", true, nil}, rt.handleHealthz},
		{Route{"GET", "/readyz", true, nil}, rt.handleReadyz},

		// Discovery. Unauthenticated because a client needs to know whether a
		// cell can serve it before it has a session.
		{Route{"GET", "/v1/capabilities", true, nil}, rt.handleCapabilities},
		// What the active content determines by location. Any authenticated
		// role: coverage is a fact about the cell, not about a tenant's data.
		{Route{"GET", "/v1/coverage", false, nil}, rt.handleCoverage},

		// Authentication. Sign-in is necessarily unauthenticated; the rest
		// require a session but no particular role.
		{Route{"POST", "/v1/auth/sign-in", true, nil}, rt.handleSignIn},
		{Route{"POST", "/v1/auth/sign-out", false, nil}, rt.handleSignOut},
		{Route{"GET", "/v1/auth/session", false, nil}, rt.handleSession},
		{Route{"POST", "/v1/auth/password", false, nil}, rt.handleChangePassword},
		// Getting a password back, or a first one, is necessarily done without
		// one. Both are rate limited, and neither says whether an account
		// exists.
		{Route{"POST", "/v1/auth/password-reset", true, nil}, rt.handleRequestPasswordReset},
		{Route{"POST", "/v1/auth/password-link", true, nil}, rt.handleSetPasswordWithLink},

		// The contact form is for people who have no account yet. Rate
		// limited; nothing is stored.
		{Route{"POST", "/v1/contact", true, nil}, rt.handleSubmitContact},

		// Administration.
		{Route{"GET", "/v1/admin/tenant", false, nil}, rt.handleGetTenant},
		{Route{"GET", "/v1/admin/users", false, []security.Role{admin, security.RoleAnalyst, security.RoleAuditor}}, rt.handleListUsers},
		{Route{"POST", "/v1/admin/users", false, []security.Role{admin}}, rt.handleCreateUser},
		{Route{"POST", "/v1/admin/users/{userId}/status", false, []security.Role{admin}}, rt.handleSetUserStatus},
		{Route{"POST", "/v1/admin/users/{userId}/invitation", false, []security.Role{admin}}, rt.handleSendInvitation},
		{Route{"POST", "/v1/admin/users/{userId}/roles", false, []security.Role{admin}}, rt.handleGrantRole},
		{Route{"DELETE", "/v1/admin/users/{userId}/roles/{role}", false, []security.Role{admin}}, rt.handleRevokeRole},
		{Route{"GET", "/v1/admin/sessions", false, []security.Role{admin}}, rt.handleListSessions},
		{Route{"DELETE", "/v1/admin/sessions/{sessionId}", false, []security.Role{admin}}, rt.handleRevokeSession},
		{Route{"GET", "/v1/admin/audit", false, []security.Role{admin, security.RoleAuditor}}, rt.handleListAudit},

		// Webhooks. Which events leave the cell, and to where, is an egress
		// decision and ADMIN's; it moves no figure, so no fiscal role holds
		// it.
		{Route{"GET", "/v1/webhooks", false, []security.Role{admin, auditor}}, rt.handleListWebhooks},
		{Route{"POST", "/v1/webhooks", false, []security.Role{admin}}, rt.handleCreateWebhook},
		{Route{"GET", "/v1/webhooks/{webhookId}", false, []security.Role{admin, auditor}}, rt.handleGetWebhook},
		{Route{"POST", "/v1/webhooks/{webhookId}/status", false, []security.Role{admin}}, rt.handleSetWebhookStatus},
		{Route{"POST", "/v1/webhooks/{webhookId}/secrets:rotate", false, []security.Role{admin}}, rt.handleRotateWebhookSecret},
		{Route{"GET", "/v1/webhooks/{webhookId}/deliveries", false, []security.Role{admin, auditor}}, rt.handleListWebhookDeliveries},
		{Route{"GET", "/v1/webhooks/{webhookId}/deliveries/{deliveryId}", false, []security.Role{admin, auditor}}, rt.handleGetWebhookDelivery},
		{Route{"POST", "/v1/webhooks/{webhookId}/deliveries/{deliveryId}/replay", false, []security.Role{admin}}, rt.handleReplayWebhookDelivery},

		// Determination. ADMIN is on none of them: administering a tenant's
		// users is not a fiscal operation, and a role that could do both
		// could grant itself the approval it then exercises.
		{Route{"POST", "/v1/quotes", false, []security.Role{operator, analyst}}, rt.handleQuote},
		{Route{"POST", "/v1/transactions:commit", false, []security.Role{operator}}, rt.handleCommit},
		{Route{"POST", "/v1/transactions:adjust", false, []security.Role{operator}}, rt.handleAdjust},
		{Route{"POST", "/v1/transactions:refund", false, []security.Role{operator}}, rt.handleRefund},
		{Route{"GET", "/v1/refunds", false, []security.Role{operator, analyst, auditor}}, rt.handleListRefunds},
		{Route{"GET", "/v1/refunds/{refundId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetRefund},
		{Route{"POST", "/v1/batches", false, []security.Role{operator}}, rt.handleSubmitBatch},
		{Route{"GET", "/v1/documents", false, []security.Role{operator, analyst, auditor}}, rt.handleListDocuments},
		{Route{"POST", "/v1/documents", false, []security.Role{operator}}, rt.handleIssueDocument},
		{Route{"GET", "/v1/documents/{documentId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetDocument},
		{Route{"POST", "/v1/documents/{documentId}/corrections", false, []security.Role{operator}}, rt.handleCorrectDocument},
		{Route{"GET", "/v1/documents/{documentId}/lineage", false, []security.Role{operator, analyst, auditor}}, rt.handleDocumentLineage},
		{Route{"GET", "/v1/jobs", false, []security.Role{operator, analyst, auditor}}, rt.handleListJobs},
		{Route{"GET", "/v1/jobs/{jobId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetJob},
		{Route{"POST", "/v1/refunds/{refundId}/reports", false, []security.Role{operator}}, rt.handleReportRefund},
		{Route{"GET", "/v1/decisions", false, []security.Role{operator, analyst, auditor}}, rt.handleListDecisions},
		{Route{"GET", "/v1/decisions/{decisionId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetDecision},
		{Route{"POST", "/v1/replay/{decisionId}", false, []security.Role{operator, analyst, auditor}}, rt.handleReplay},
		{Route{"GET", "/v1/decisions/{decisionId}/journals", false, []security.Role{operator, analyst, auditor}}, rt.handleDecisionJournals},
		{Route{"GET", "/v1/decisions/{decisionId}/responsibility", false, []security.Role{operator, analyst, auditor}}, rt.handleDecisionResponsibility},
		{Route{"GET", "/v1/decisions/{decisionId}/inclusion", false, []security.Role{operator, analyst, auditor, admin}}, rt.handleDecisionInclusion},

		// Period seals. Making one is ADMIN's — it is a statement about the
		// record, not a fiscal act; reading and verifying one is for anyone
		// who audits.
		{Route{"GET", "/v1/seals", false, []security.Role{admin, auditor, analyst}}, rt.handleListSeals},
		{Route{"POST", "/v1/seals", false, []security.Role{admin}}, rt.handleSealPeriod},
		{Route{"GET", "/v1/seals/{sealId}", false, []security.Role{admin, auditor, analyst}}, rt.handleGetSeal},
		{Route{"GET", "/v1/seals/{sealId}/verification", false, []security.Role{admin, auditor, analyst}}, rt.handleVerifySeal},
		{Route{"GET", "/v1/subledger/balances", false, []security.Role{operator, analyst, auditor}}, rt.handleSubledgerBalances},
		{Route{"GET", "/v1/subledger/periods/{period}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetPeriod},
		{Route{"POST", "/v1/subledger/periods/{period}/transitions", false, []security.Role{operator}}, rt.handleTransitionPeriod},
		{Route{"POST", "/v1/subledger/periods/{period}/reopen-requests", false, []security.Role{operator}}, rt.handleRequestReopen},
		// Approval is ADMIN's, and never the requester's: the service refuses
		// a self-approval whatever roles the approver holds.
		{Route{"POST", "/v1/subledger/periods/{period}/reopen-requests/{requestId}/approval", false, []security.Role{admin}}, rt.handleApproveReopen},
		{Route{"GET", "/v1/reconciliations", false, []security.Role{operator, analyst, auditor}}, rt.handleListReconciliations},
		{Route{"POST", "/v1/reconciliations", false, []security.Role{operator}}, rt.handleRunReconciliation},
		{Route{"GET", "/v1/reconciliations/{runId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetReconciliation},
		{Route{"POST", "/v1/reconciliations/{runId}/items/{itemId}/resolution", false, []security.Role{operator}}, rt.handleResolveReconItem},
		{Route{"GET", "/v1/retention/policies", false, []security.Role{admin, auditor}}, rt.handleListRetentionPolicies},
		{Route{"POST", "/v1/retention/policies", false, []security.Role{admin}}, rt.handleRecordRetentionPolicy},
		// Hold reads are ADMIN's and AUDITOR's, and each is audited as
		// privileged evidence access (ZTAX-EVID-REQ-0115).
		{Route{"GET", "/v1/legal-holds", false, []security.Role{admin, auditor}}, rt.handleListLegalHolds},
		{Route{"POST", "/v1/legal-holds", false, []security.Role{admin}}, rt.handlePlaceLegalHold},
		{Route{"GET", "/v1/legal-holds/{holdId}", false, []security.Role{admin, auditor}}, rt.handleGetLegalHold},
		{Route{"POST", "/v1/legal-holds/{holdId}/scope", false, []security.Role{admin}}, rt.handleChangeLegalHoldScope},
		{Route{"POST", "/v1/legal-holds/{holdId}/release", false, []security.Role{admin}}, rt.handleReleaseLegalHold},
		{Route{"GET", "/v1/decisions/{decisionId}/retention", false, []security.Role{admin, auditor}}, rt.handleGetDecisionRetention},
		{Route{"GET", "/v1/legal/matrix", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetLegalMatrix},
		// A grant is recorded and revoked by an administrator; the service
		// also refuses one with no person behind it (ZTAX-LEG-REQ-0044).
		{Route{"GET", "/v1/legal/authorizations", false, []security.Role{admin, operator, auditor}}, rt.handleListAuthorizations},
		{Route{"POST", "/v1/legal/authorizations", false, []security.Role{admin}}, rt.handleGrantAuthorization},
		{Route{"GET", "/v1/legal/authorizations/{authorizationId}", false, []security.Role{admin, operator, auditor}}, rt.handleGetAuthorization},
		{Route{"POST", "/v1/legal/authorizations/{authorizationId}/revocation", false, []security.Role{admin}}, rt.handleRevokeAuthorization},
		{Route{"POST", "/v1/legal/authorization-checks", false, []security.Role{admin, operator, analyst}}, rt.handleCheckAuthorization},
		{Route{"GET", "/v1/obligations", false, []security.Role{operator, analyst, auditor}}, rt.handleListObligations},
		{Route{"GET", "/v1/obligations/{obligationId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetObligation},
		{Route{"POST", "/v1/obligations/{obligationId}/transitions", false, []security.Role{operator}}, rt.handleTransitionObligation},
		// Compliance: the preparer, reviewer and approver are compared as
		// people in the service, so a reviewer may be an analyst
		// (ZTAX-COMP-REQ-0040, -0041).
		{Route{"GET", "/v1/compliance/packages", false, []security.Role{operator, analyst, auditor}}, rt.handleListCompliancePackages},
		{Route{"POST", "/v1/compliance/packages", false, []security.Role{operator}}, rt.handleCreateCompliancePackage},
		{Route{"GET", "/v1/compliance/packages/{packageId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/preparation", false, []security.Role{operator}}, rt.handlePrepareCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/review", false, []security.Role{operator, analyst}}, rt.handleReviewCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/approval", false, []security.Role{operator, analyst}}, rt.handleApproveCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/submission", false, []security.Role{operator}}, rt.handleSubmitCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/acknowledgement", false, []security.Role{operator}}, rt.handleAcknowledgeCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/resolution", false, []security.Role{operator}}, rt.handleResolveCompliancePackage},
		{Route{"POST", "/v1/compliance/packages/{packageId}/cancellation", false, []security.Role{operator}}, rt.handleCancelCompliancePackage},
		// Remittance: maker and checker are compared as people in the service;
		// payee details are kept by an administrator or operator and
		// verified by someone else (ZTAX-REM-REQ-0014, -0024).
		{Route{"GET", "/v1/remittances/beneficiaries", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListBeneficiaries},
		{Route{"POST", "/v1/remittances/beneficiaries", false, []security.Role{admin, operator}}, rt.handleCreateBeneficiary},
		{Route{"POST", "/v1/remittances/beneficiaries/{beneficiaryId}/verification", false, []security.Role{admin, operator, analyst}}, rt.handleVerifyBeneficiary},
		{Route{"POST", "/v1/remittances/beneficiaries/{beneficiaryId}/suspension", false, []security.Role{admin, operator, analyst}}, rt.handleSuspendBeneficiary},
		{Route{"GET", "/v1/remittances", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListRemittances},
		{Route{"POST", "/v1/remittances", false, []security.Role{operator}}, rt.handleCreateRemittance},
		{Route{"GET", "/v1/remittances/{remittanceId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetRemittance},
		{Route{"POST", "/v1/remittances/{remittanceId}/approval", false, []security.Role{operator, analyst}}, rt.handleApproveRemittance},
		{Route{"POST", "/v1/remittances/{remittanceId}/submission", false, []security.Role{operator}}, rt.handleSubmitRemittance},
		{Route{"POST", "/v1/remittances/{remittanceId}/provider-status", false, []security.Role{operator}}, rt.handleRecordRemittanceStatus},
		{Route{"POST", "/v1/remittances/{remittanceId}/resolution", false, []security.Role{operator}}, rt.handleResolveRemittance},
		{Route{"POST", "/v1/remittances/{remittanceId}/return", false, []security.Role{operator}}, rt.handleReturnRemittance},
		{Route{"POST", "/v1/remittances/{remittanceId}/cancellation", false, []security.Role{operator}}, rt.handleCancelRemittance},
		// Provider contributions (OBL-06): OPERATOR records, OPERATOR or
		// ANALYST quarantines, an ANALYST other than the quarantiner releases
		// (the service compares the people). ADMIN reads no fiscal record.
		{Route{"GET", "/v1/contributions", false, []security.Role{operator, analyst, auditor}}, rt.handleListContributions},
		{Route{"POST", "/v1/contributions", false, []security.Role{operator}}, rt.handleRecordContribution},
		{Route{"GET", "/v1/contributions/summary", false, []security.Role{operator, analyst, auditor}}, rt.handleContributionSummary},
		{Route{"GET", "/v1/contributions/{contributionId}/trace", false, []security.Role{operator, analyst, auditor}}, rt.handleContributionTrace},
		{Route{"POST", "/v1/contributions/{contributionId}/quarantine", false, []security.Role{operator, analyst}}, rt.handleQuarantineContribution},
		{Route{"POST", "/v1/contributions/{contributionId}/release", false, []security.Role{analyst}}, rt.handleReleaseContribution},
		// ERP journal bridge and GL reconciliation (LED-23, R6): OPERATOR
		// configures, prepares and records what the ERP reported; OPERATOR or
		// ANALYST other than the preparer authorises a dispatch (the service
		// compares the people). ADMIN reads no fiscal record.
		{Route{"GET", "/v1/erp-bridges", false, []security.Role{operator, analyst, auditor}}, rt.handleListERPBridges},
		{Route{"POST", "/v1/erp-bridges", false, []security.Role{operator}}, rt.handleCreateERPBridge},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/mappings", false, []security.Role{operator}}, rt.handleRecordERPMapping},
		{Route{"GET", "/v1/erp-bridges/{bridgeId}/exports", false, []security.Role{operator, analyst, auditor}}, rt.handleListERPExports},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/exports", false, []security.Role{operator}}, rt.handlePrepareERPExport},
		{Route{"GET", "/v1/erp-bridges/{bridgeId}/exports/{batchId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetERPExport},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/exports/{batchId}/dispatch", false, []security.Role{operator, analyst}}, rt.handleDispatchERPExport},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/exports/{batchId}/responses", false, []security.Role{operator, analyst}}, rt.handleRecordERPResponse},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/exports/{batchId}/withdrawal", false, []security.Role{operator}}, rt.handleWithdrawERPExport},
		{Route{"GET", "/v1/erp-bridges/{bridgeId}/gl-balances", false, []security.Role{operator, analyst, auditor}}, rt.handleListGLSnapshots},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/gl-balances", false, []security.Role{operator}}, rt.handleRecordGLSnapshot},
		{Route{"GET", "/v1/erp-bridges/{bridgeId}/gl-reconciliations", false, []security.Role{operator, analyst, auditor}}, rt.handleListGLReconciliations},
		{Route{"POST", "/v1/erp-bridges/{bridgeId}/gl-reconciliations", false, []security.Role{operator}}, rt.handleRunGLReconciliation},
		// Regulatory notices (W17, G-052): OPERATOR and ANALYST register and
		// work them; ADMIN and AUDITOR read. The four-eye approval compares
		// the preparer and approver as people in the service.
		{Route{"GET", "/v1/notices", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListNotices},
		{Route{"POST", "/v1/notices", false, []security.Role{operator, analyst}}, rt.handleCreateNotice},
		{Route{"GET", "/v1/notices/{noticeId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetNotice},
		{Route{"GET", "/v1/notices/{noticeId}/deadlines", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetNoticeDeadlines},
		{Route{"POST", "/v1/notices/{noticeId}/deadlines", false, []security.Role{operator, analyst}}, rt.handleRecordNoticeDeadline},
		{Route{"POST", "/v1/notices/{noticeId}/transitions", false, []security.Role{operator, analyst}}, rt.handleTransitionNotice},
		{Route{"POST", "/v1/notices/{noticeId}/authenticity", false, []security.Role{operator, analyst}}, rt.handleRecordNoticeAuthenticity},
		{Route{"POST", "/v1/notices/{noticeId}/escalations", false, []security.Role{operator, analyst}}, rt.handleEscalateNotice},
		{Route{"POST", "/v1/notices/{noticeId}/entity", false, []security.Role{operator, analyst}}, rt.handleResolveNoticeEntity},
		{Route{"POST", "/v1/notices/{noticeId}/owner", false, []security.Role{operator, analyst}}, rt.handleAssignNoticeOwner},
		{Route{"POST", "/v1/notices/{noticeId}/attachments", false, []security.Role{operator, analyst}}, rt.handleRecordNoticeAttachment},
		{Route{"POST", "/v1/notices/{noticeId}/response-packages", false, []security.Role{operator, analyst}}, rt.handlePrepareNoticeResponse},
		{Route{"POST", "/v1/notices/{noticeId}/response-approval", false, []security.Role{operator, analyst}}, rt.handleApproveNoticeResponse},
		{Route{"POST", "/v1/notices/{noticeId}/submission", false, []security.Role{operator, analyst}}, rt.handleRecordNoticeSubmission},
		{Route{"POST", "/v1/notices/{noticeId}/outcome", false, []security.Role{operator, analyst}}, rt.handleRecordNoticeOutcome},
		{Route{"POST", "/v1/notices/{noticeId}/appeal", false, []security.Role{operator, analyst}}, rt.handleLodgeNoticeAppeal},
		// Regulatory workpapers (OBL-07): OPERATOR and ANALYST prepare; an
		// ANALYST other than the preparer decides and approves (the service
		// compares the people and checks the role per action). ADMIN reads no
		// fiscal record.
		{Route{"GET", "/v1/workpapers", false, []security.Role{operator, analyst, auditor}}, rt.handleListWorkpapers},
		{Route{"POST", "/v1/workpapers", false, []security.Role{operator, analyst}}, rt.handleCreateWorkpaper},
		{Route{"GET", "/v1/workpapers/{workpaperId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetWorkpaper},
		{Route{"POST", "/v1/workpapers/{workpaperId}/build", false, []security.Role{operator, analyst}}, rt.handleBuildWorkpaper},
		{Route{"GET", "/v1/workpapers/{workpaperId}/source-check", false, []security.Role{operator, analyst, auditor}}, rt.handleCheckWorkpaperSources},
		{Route{"POST", "/v1/workpapers/{workpaperId}/actions", false, []security.Role{operator, analyst}}, rt.handleActOnWorkpaper},
		// Registrations and exemption evidence (Doc 17, G-048): OPERATOR and
		// ANALYST record and submit; ANALYST checks, activates, screens,
		// recommends and confirms, and the service compares the people for
		// the four-eye rules. AUDITOR reads. ADMIN reads no customer evidence.
		{Route{"GET", "/v1/registrations", false, []security.Role{operator, analyst, auditor}}, rt.handleListRegistrations},
		{Route{"POST", "/v1/registrations", false, []security.Role{operator, analyst}}, rt.handleCreateRegistration},
		{Route{"GET", "/v1/registrations/{registrationId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetRegistration},
		{Route{"POST", "/v1/registrations/{registrationId}/transitions", false, []security.Role{operator, analyst}}, rt.handleTransitionRegistration},
		{Route{"POST", "/v1/registrations/{registrationId}/checks", false, []security.Role{analyst}}, rt.handleRecordRegistrationCheck},
		{Route{"POST", "/v1/registrations/{registrationId}/attachments", false, []security.Role{operator, analyst}}, rt.handleRecordRegistrationAttachment},
		{Route{"GET", "/v1/exemptions", false, []security.Role{operator, analyst, auditor}}, rt.handleListExemptionCertificates},
		{Route{"POST", "/v1/exemptions", false, []security.Role{operator, analyst}}, rt.handleReceiveExemptionCertificate},
		{Route{"GET", "/v1/exemptions/{certificateId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetExemptionCertificate},
		{Route{"POST", "/v1/exemptions/{certificateId}/versions", false, []security.Role{operator, analyst}}, rt.handleAddExemptionCertificateVersion},
		{Route{"POST", "/v1/exemptions/{certificateId}/screening", false, []security.Role{analyst}}, rt.handleScreenExemptionCertificate},
		{Route{"POST", "/v1/exemptions/{certificateId}/recommendation", false, []security.Role{analyst}}, rt.handleRecommendExemptionCertificate},
		{Route{"POST", "/v1/exemptions/{certificateId}/decision", false, []security.Role{analyst}}, rt.handleDecideExemptionCertificate},
		{Route{"POST", "/v1/exemptions/{certificateId}/transitions", false, []security.Role{analyst}}, rt.handleTransitionExemptionCertificate},
		// The content workbench: vendor crosswalks (Doc 02 WF-06/WF-07) and the
		// rule approval queue (Doc 03 §07, WF-02). OPERATOR and ANALYST write;
		// ANALYST reviews and approves, and the service compares the people for
		// the four-eye rules. AUDITOR and ADMIN read.
		{Route{"GET", "/v1/content/crosswalks", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListCrosswalks},
		{Route{"POST", "/v1/content/crosswalks", false, []security.Role{operator, analyst}}, rt.handleCreateCrosswalk},
		{Route{"GET", "/v1/content/crosswalks/{crosswalkId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetCrosswalk},
		{Route{"POST", "/v1/content/crosswalks/{crosswalkId}/versions", false, []security.Role{operator, analyst}}, rt.handleAddCrosswalkVersion},
		{Route{"POST", "/v1/content/crosswalks/{crosswalkId}/versions/{version}/transitions", false, []security.Role{operator, analyst}}, rt.handleTransitionCrosswalkVersion},
		{Route{"GET", "/v1/content/crosswalks/{crosswalkId}/lookup", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleLookupCrosswalk},
		{Route{"GET", "/v1/content/rule-changes", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListRuleChanges},
		{Route{"POST", "/v1/content/rule-changes", false, []security.Role{operator, analyst}}, rt.handleProposeRuleChange},
		{Route{"GET", "/v1/content/rule-changes/{changeId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetRuleChange},
		{Route{"POST", "/v1/content/rule-changes/{changeId}/test-evidence", false, []security.Role{operator, analyst}}, rt.handleRecordRuleChangeTestEvidence},
		{Route{"POST", "/v1/content/rule-changes/{changeId}/transitions", false, []security.Role{operator, analyst}}, rt.handleTransitionRuleChange},
		// Commercial entitlements, subscriptions and usage (Doc 18, G-004,
		// G-049): every role reads; ADMIN records and acts, and the service
		// compares the people for the second-administrator approvals.
		{Route{"GET", "/v1/entitlements", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListEntitlements},
		{Route{"POST", "/v1/entitlements", false, []security.Role{admin}}, rt.handleCreateEntitlement},
		{Route{"GET", "/v1/entitlements/{entitlementId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetEntitlement},
		{Route{"POST", "/v1/entitlements/{entitlementId}/actions", false, []security.Role{admin}}, rt.handleActOnEntitlement},
		{Route{"GET", "/v1/subscriptions", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListSubscriptionPlans},
		{Route{"POST", "/v1/subscriptions", false, []security.Role{admin}}, rt.handleProposeSubscriptionPlan},
		{Route{"GET", "/v1/subscriptions/{planId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetSubscriptionPlan},
		{Route{"POST", "/v1/subscriptions/{planId}/actions", false, []security.Role{admin}}, rt.handleActOnSubscriptionPlan},
		{Route{"GET", "/v1/usage", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetUsage},
		{Route{"GET", "/v1/usage/basis", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetUsageBasis},
		// E-invoicing / CTC (Doc 21, G-030): OPERATOR and ANALYST record
		// applicability, attach evidence and validate; ANALYST signs gates and
		// activates (the service checks the action, and compares the people
		// for the four-eye rules); OPERATOR prepares submissions and an
		// OPERATOR or ANALYST other than the preparer dispatches. AUDITOR
		// reads. ADMIN reads no fiscal record.
		{Route{"GET", "/v1/ctc/applicability", false, []security.Role{operator, analyst, auditor}}, rt.handleListCTCApplicability},
		{Route{"POST", "/v1/ctc/applicability", false, []security.Role{operator, analyst}}, rt.handleCreateCTCApplicability},
		{Route{"GET", "/v1/ctc/applicability/{applicabilityId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetCTCApplicability},
		{Route{"POST", "/v1/ctc/applicability/{applicabilityId}/versions", false, []security.Role{operator, analyst}}, rt.handleReviseCTCApplicability},
		{Route{"POST", "/v1/ctc/applicability/{applicabilityId}/evidence", false, []security.Role{operator, analyst}}, rt.handleAddCTCApplicabilityEvidence},
		{Route{"POST", "/v1/ctc/applicability/{applicabilityId}/gates", false, []security.Role{analyst}}, rt.handleSignCTCApplicabilityGate},
		{Route{"POST", "/v1/ctc/applicability/{applicabilityId}/transitions", false, []security.Role{operator, analyst}}, rt.handleTransitionCTCApplicability},
		{Route{"GET", "/v1/ctc/resolution", false, []security.Role{operator, analyst, auditor}}, rt.handleResolveCTCApplicability},
		{Route{"GET", "/v1/ctc/validations", false, []security.Role{operator, analyst, auditor}}, rt.handleListCTCValidations},
		{Route{"POST", "/v1/ctc/validations", false, []security.Role{operator, analyst}}, rt.handleValidateCTCDocument},
		{Route{"GET", "/v1/ctc/validations/{validationId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetCTCValidation},
		{Route{"GET", "/v1/ctc/submissions", false, []security.Role{operator, analyst, auditor}}, rt.handleListCTCSubmissions},
		{Route{"POST", "/v1/ctc/submissions", false, []security.Role{operator}}, rt.handlePrepareCTCSubmission},
		{Route{"GET", "/v1/ctc/submissions/{submissionId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetCTCSubmission},
		{Route{"POST", "/v1/ctc/submissions/{submissionId}/dispatch", false, []security.Role{operator, analyst}}, rt.handleDispatchCTCSubmission},
		{Route{"POST", "/v1/ctc/submissions/{submissionId}/responses", false, []security.Role{operator, analyst}}, rt.handleRecordCTCResponse},
		{Route{"POST", "/v1/ctc/submissions/{submissionId}/withdrawal", false, []security.Role{operator}}, rt.handleWithdrawCTCSubmission},
		// Regulatory change intelligence (Doc 03 WF-05, WF-09; Sidebar
		// WF-02): OPERATOR and ANALYST record changes; ANALYST triages,
		// assesses, recommends and independently reviews, and the service
		// compares the people. AUDITOR reads. Nothing here publishes content.
		{Route{"GET", "/v1/regulatory-changes", false, []security.Role{operator, analyst, auditor}}, rt.handleListRegulatoryChanges},
		{Route{"POST", "/v1/regulatory-changes", false, []security.Role{operator, analyst}}, rt.handleRecordRegulatoryChange},
		{Route{"GET", "/v1/regulatory-changes/{changeId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetRegulatoryChange},
		{Route{"POST", "/v1/regulatory-changes/{changeId}/transitions", false, []security.Role{analyst}}, rt.handleTransitionRegulatoryChange},
		{Route{"POST", "/v1/regulatory-changes/{changeId}/assessments", false, []security.Role{analyst}}, rt.handleAssessRegulatoryChange},
		{Route{"GET", "/v1/impact-assessments", false, []security.Role{operator, analyst, auditor}}, rt.handleListImpactAssessments},
		{Route{"GET", "/v1/impact-assessments/{assessmentId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetImpactAssessment},
		{Route{"GET", "/v1/review-recommendations", false, []security.Role{operator, analyst, auditor}}, rt.handleListReviewRecommendations},
		{Route{"POST", "/v1/review-recommendations", false, []security.Role{analyst}}, rt.handleDraftReviewRecommendation},
		{Route{"GET", "/v1/review-recommendations/{recommendationId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetReviewRecommendation},
		{Route{"POST", "/v1/review-recommendations/{recommendationId}/revisions", false, []security.Role{analyst}}, rt.handleReviseReviewRecommendation},
		{Route{"POST", "/v1/review-recommendations/{recommendationId}/recommend", false, []security.Role{analyst}}, rt.handleRecommendReviewRecommendation},
		{Route{"POST", "/v1/review-recommendations/{recommendationId}/review", false, []security.Role{analyst}}, rt.handleReviewReviewRecommendation},
		{Route{"POST", "/v1/review-recommendations/{recommendationId}/withdrawal", false, []security.Role{analyst}}, rt.handleWithdrawReviewRecommendation},
		// Source watch (ZTAX-CONT-REQ-0018, -0019): OPERATOR and ANALYST
		// record what they found at an official page; ANALYST pauses a source;
		// AUDITOR reads. Nothing here reads a website or changes content.
		{Route{"GET", "/v1/watched-sources", false, []security.Role{operator, analyst, auditor}}, rt.handleListWatchedSources},
		{Route{"GET", "/v1/watched-sources/{sourceId}/checks", false, []security.Role{operator, analyst, auditor}}, rt.handleListSourceChecks},
		{Route{"POST", "/v1/watched-sources/{sourceId}/checks", false, []security.Role{operator, analyst}}, rt.handleRecordSourceCheck},
		{Route{"POST", "/v1/watched-sources/{sourceId}/pause", false, []security.Role{analyst}}, rt.handleSetSourcePause},
		{Route{"GET", "/v1/source-alerts", false, []security.Role{operator, analyst, auditor}}, rt.handleListSourceAlerts},
		{Route{"GET", "/v1/source-alerts/{alertId}", false, []security.Role{operator, analyst, auditor}}, rt.handleGetSourceAlert},
		{Route{"POST", "/v1/source-alerts/{alertId}/change", false, []security.Role{operator, analyst}}, rt.handleRecordSourceAlertChange},
		{Route{"POST", "/v1/source-alerts/{alertId}/dismissal", false, []security.Role{analyst}}, rt.handleDismissSourceAlert},
		// Shadow: non-impact reads of committed decisions, compared with
		// another engine's results (ZTAX-SHD-001).
		{Route{"GET", "/v1/shadow/comparators", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListComparators},
		{Route{"POST", "/v1/shadow/comparators", false, []security.Role{admin, operator, analyst}}, rt.handleCreateComparator},
		{Route{"GET", "/v1/shadow/runs", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListShadowRuns},
		{Route{"POST", "/v1/shadow/runs", false, []security.Role{admin, operator, analyst}}, rt.handleExecuteShadowRun},
		{Route{"GET", "/v1/shadow/runs/{shadowRunId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetShadowRun},
		{Route{"POST", "/v1/shadow/discrepancies/{discrepancyId}/transitions", false, []security.Role{admin, operator, analyst}}, rt.handleMoveDiscrepancy},
		// Migration (ZTAX-MIG-001): the switch is made by someone other than
		// the program's creator; the service compares the people.
		{Route{"GET", "/v1/migrations/programs", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListMigrationPrograms},
		{Route{"POST", "/v1/migrations/programs", false, []security.Role{admin, operator}}, rt.handleCreateMigrationProgram},
		{Route{"GET", "/v1/migrations/programs/{migrationProgramId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetMigrationProgram},
		{Route{"POST", "/v1/migrations/programs/{migrationProgramId}/snapshots", false, []security.Role{admin, operator}}, rt.handleRegisterMigrationSnapshot},
		{Route{"POST", "/v1/migrations/programs/{migrationProgramId}/mappings", false, []security.Role{admin, operator}}, rt.handleCreateMigrationMapping},
		{Route{"POST", "/v1/migrations/programs/{migrationProgramId}/runs", false, []security.Role{admin, operator}}, rt.handleExecuteMigrationRun},
		{Route{"POST", "/v1/migrations/programs/{migrationProgramId}/cutover", false, []security.Role{admin, operator}}, rt.handleMoveMigrationCutover},
		{Route{"GET", "/v1/migrations/runs/{migrationRunId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetMigrationRun},
		{Route{"POST", "/v1/migrations/exceptions/{migrationExceptionId}/decision", false, []security.Role{admin, operator, analyst}}, rt.handleDecideMigrationException},

		// Support cases (Doc 18 W16): not fiscal, so ADMIN works them with
		// OPERATOR and ANALYST; AUDITOR reads. Sign-off is four-eye, compared
		// as people in the service (T18-18).
		{Route{"GET", "/v1/support/cases", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleListSupportCases},
		{Route{"POST", "/v1/support/cases", false, []security.Role{admin, operator, analyst}}, rt.handleOpenSupportCase},
		{Route{"GET", "/v1/support/cases/{caseId}", false, []security.Role{admin, operator, analyst, auditor}}, rt.handleGetSupportCase},
		{Route{"POST", "/v1/support/cases/{caseId}/actions", false, []security.Role{admin, operator, analyst}}, rt.handleActOnSupportCase},

		// The Tax Command Center: read-only aggregates. ADMIN is not on it,
		// for the reason it is on no fiscal read above.
		{Route{"GET", "/v1/dashboard", false, []security.Role{operator, analyst, auditor}}, rt.handleDashboard},

		// Classification assistance: advisory, through the Governed Model
		// Gateway only.
		{Route{"POST", "/v1/classifications:propose", false, []security.Role{operator, analyst}}, rt.handleProposeClassification},
		// A reviewer's decision on a proposal: the roles that may propose may
		// decide, until the named signers are decided.
		{Route{"POST", "/v1/classifications/decisions", false, []security.Role{operator, analyst}}, rt.handleRecordClassificationDecision},
		{Route{"GET", "/v1/classifications/decisions/{proposalId}", false, []security.Role{operator, analyst}}, rt.handleGetClassificationDecision},
		// An advisory explanation of one obligation, through the Governed Model
		// Gateway only: the roles that may propose may ask, and an auditor
		// reads the obligation itself.
		{Route{"POST", "/v1/obligations/{obligationId}/explanation", false, []security.Role{operator, analyst}}, rt.handleExplainObligation},
		// The same for the rules one committed decision applied: the model sees
		// labels only and the service fills in the figures.
		{Route{"POST", "/v1/decisions/{decisionId}/explanation", false, []security.Role{operator, analyst}}, rt.handleExplainDecision},
		// The explanation already held for a decision, read with no AI call:
		// what a screen asks when a decision is opened.
		{Route{"GET", "/v1/decisions/{decisionId}/explanation", false, []security.Role{operator, analyst}}, rt.handleGetDecisionExplanation},
	}
}

// Routes reports the surface this router serves. It exists for the contract
// conformance test and for the startup log; nothing in the request path uses it.
func (rt *Router) Routes() []Route {
	all := rt.routes()
	out := make([]Route, 0, len(all))
	for _, r := range all {
		out = append(out, r.Route)
	}
	return out
}

// Handler returns the routed, wrapped handler.
//
// ADR-0010 §2.4: stdlib ServeMux with method-and-pattern matching, and a
// middleware chain constructed here so it reads top to bottom rather than being
// assembled from decorators scattered across files.
func (rt *Router) Handler() http.Handler {
	mux := http.NewServeMux()

	for _, r := range rt.routes() {
		handler := http.Handler(r.handler)
		switch {
		case r.Public:
		case len(r.Roles) == 0:
			handler = requireAuth(rt.log, handler)
		default:
			handler = requireRole(rt.log, handler, r.Roles...)
		}
		mux.Handle(r.Method+" "+r.Pattern, handler)
	}

	// An unrouted path returns a Problem rather than ServeMux's plain-text
	// 404, so every error a client sees has the same shape (ADR-0016 §2.5).
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, rt.log, errs.New(errs.CategoryNotFound, errs.ReasonNotFound,
			"No endpoint is routed at that path."))
	})

	tp := rt.Tracer
	if tp == nil {
		tp = noop.NewTracerProvider()
	}
	return chain(mux,
		withRecovery(rt.log),
		withRequestID(rt.ids),
		withTracing(tp, mux),
		withLogging(rt.log),
		withAuthentication(rt.auth, rt.log),
		withResidency(rt.Cell, rt.log),
	)
}

// handleHealthz is liveness: the process is running and can serve. It
// deliberately touches no dependency — a liveness probe that fails when the
// database is down gets the process killed and restarted, which does not fix a
// database and does lose the in-memory content bundle.
func (rt *Router) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

// handleReadyz is readiness: this replica can take traffic right now.
//
// This one does check the database, because a replica that cannot reach its
// cell's store should be taken out of rotation rather than serving 503s.
func (rt *Router) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if rt.ready != nil {
		if err := rt.ready.Ready(r.Context()); err != nil {
			rt.log.WarnContext(r.Context(), "not ready", "error", err.Error())
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready\n"))
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ready\n"))
}

// handleCapabilities is ADR-0010 §2.6's runtime discovery mechanism.
//
// It reports effective capability, and the field that matters most is
// authoritative: no authoritative fiscal output is permitted before A4, and a
// client is entitled to discover that from the service rather than from a
// release note.
func (rt *Router) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	codes := errs.Codes()
	names := make([]string, 0, len(codes))
	for _, c := range codes {
		names = append(names, string(c))
	}
	// Content is absent in a cell with no bundle loaded. Absent rather than an
	// empty object: "this cell has no content" and "this cell has a content
	// bundle with no identity" are different facts, and a client that has to
	// tell them apart should not have to guess (ADR-0011 P3, at the API).
	var content *gen.ContentCapability
	if rt.Content != nil {
		if b := rt.Content.Current(); b != nil {
			content = &gen.ContentCapability{
				BundleID:  b.ID(),
				Digest:    b.Digest(),
				IrVersion: saturate32(b.IRVersion()),
				NodeCount: saturate32(b.NodeCount()),
			}
		}
	}

	events := app.Events()
	eventTypes := make([]gen.EventType, len(events))
	for i, e := range events {
		eventTypes[i] = gen.EventType(e.Type)
	}

	writeJSON(w, r, rt.log, http.StatusOK, gen.Capabilities{
		Cell:          rt.Cell,
		Region:        rt.Region,
		Environment:   rt.Environment,
		Trains:        rt.Trains,
		CanonProfile:  "canon/v1",
		Authoritative: rt.Authoritative,
		ReasonCodes:   names,
		EventTypes:    eventTypes,
		Content:       content,
	})
}

// saturate32 narrows a count to the contract's int32. Nothing a real bundle
// holds comes near the limit, and nothing enforces one either, so an
// out-of-range count is reported as the maximum rather than wrapped into a
// negative number a client would have to explain.
func saturate32(n int) int32 {
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < 0:
		return 0
	default:
		return int32(n)
	}
}
