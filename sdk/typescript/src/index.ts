/**
 * ZoikoTax TypeScript SDK.
 *
 * The types in `./schema` are generated from the contract and are not edited;
 * `npm run generate:check` fails the build on any drift, which is the same
 * mechanism ADR-0010 §2.1 applies to the generated server. What is hand-written
 * is this file: a thin typed layer over `fetch`, with no runtime dependencies.
 *
 * Three decisions are worth stating, because each is a thing an SDK usually
 * does that this one deliberately does not.
 *
 * **An error is a value, not an exception.** Every method returns a discriminated
 * result rather than throwing on a 4xx. A `ZoikoTaxError` carries the Problem
 * Details document whole, and the field to branch on is `reasonCode` — a closed,
 * registered vocabulary that means the same thing in an error, in a decision and
 * in evidence (ADR-0016 §2.4). Nothing here matches on a title or a message, and
 * neither should a caller: both may be reworded without notice.
 *
 * **Nothing retries by itself.** `retryable` says whether retrying unchanged
 * could succeed, and the caller decides. An SDK that retried on its own would,
 * on the endpoints this surface is about to grow, submit a transaction twice —
 * and the thing that makes that safe is an `Idempotency-Key` the caller chose
 * (ADR-0013), not a backoff this library picked.
 *
 * **No token handling.** The session is an opaque `HttpOnly` cookie the browser
 * sends automatically (ADR-0020). There is nothing to store, nothing to refresh
 * and nothing to leak, so this SDK has no credential store — it sets
 * `credentials: "include"` and gets out of the way.
 *
 * @packageDocumentation
 */

import type { components, operations } from "./schema.js";

export type { components, operations, paths } from "./schema.js";

/** The Problem Details document every error response carries (RFC 9457). */
export type Problem = components["schemas"]["Problem"];

/**
 * A registered reason code.
 *
 * Deliberately `string` rather than a union: the register grows by addition
 * (ADR-0010 §2.6), and a union would make an SDK release a prerequisite for
 * every new code — so an integration would break on an additive change, which
 * is the one thing additive-only versioning promises will not happen.
 */
export type ReasonCode = components["schemas"]["ReasonCode"];

export type Capabilities = components["schemas"]["Capabilities"];
export type Session = components["schemas"]["Session"];
export type Tenant = components["schemas"]["Tenant"];
export type User = components["schemas"]["User"];
export type SessionSummary = components["schemas"]["SessionSummary"];
export type AuditRecord = components["schemas"]["AuditRecord"];
export type Role = components["schemas"]["Role"];
export type UserStatus = components["schemas"]["UserStatus"];
export type Quote = components["schemas"]["Quote"];
export type Decision = components["schemas"]["Decision"];
export type ReplayReport = components["schemas"]["ReplayReport"];
export type Dashboard = components["schemas"]["Dashboard"];
export type DashboardAction = components["schemas"]["DashboardAction"];
export type DashboardDeadline = components["schemas"]["DashboardDeadline"];
export type DashboardMarket = components["schemas"]["DashboardMarket"];
export type DashboardMarketStatus = components["schemas"]["DashboardMarketStatus"];
export type MoneyValue = components["schemas"]["MoneyValue"];

/** A schema of the contract by name: `S<"Obligation">`. */
export type S<K extends keyof components["schemas"]> = components["schemas"][K];

/** The register filters of `listNotices`. Amounts are decimal strings, never numbers. */
export interface NoticeListParams {
  type?: string;
  status?: string;
  authority?: string;
  legalEntityId?: string;
  authorityReference?: string;
  receivedFrom?: string;
  receivedTo?: string;
  period?: string;
  amountMin?: string;
  amountMax?: string;
  currency?: string;
  attachmentSha256?: string;
  authenticity?: string;
  urgent?: boolean;
  includeClosed?: boolean;
  limit?: number;
}

/**
 * A failed request.
 *
 * It is an `Error` subclass so a stack trace survives, and it carries the
 * Problem document whole so nothing a caller might need is lost in translation.
 */
export class ZoikoTaxError extends Error {
  /** The registered reason code. This is the field to branch on. */
  readonly reasonCode: ReasonCode;
  /** The HTTP status, for logging and for the cases where it is the clearer signal. */
  readonly status: number;
  /**
   * Whether retrying this request unchanged could succeed. Only a transient
   * failure is retryable; everything else fails identically.
   */
  readonly retryable: boolean;
  /** This request's identifier. Quote it in a support request. */
  readonly requestId: string | undefined;
  /** The contract field at fault, for a validation failure. */
  readonly field: string | undefined;
  /** Seconds to wait before retrying, where the server said. */
  readonly retryAfter: number | undefined;
  /** The Problem Details document as received. */
  readonly problem: Problem;

  constructor(problem: Problem, retryAfter?: number) {
    super(problem.detail ?? problem.title);
    this.name = "ZoikoTaxError";
    this.problem = problem;
    this.reasonCode = problem.ztx_reason_code;
    this.status = problem.status;
    this.retryable = problem.ztx_retryable;
    this.requestId = problem.ztx_request_id;
    this.field = problem.ztx_field;
    this.retryAfter = retryAfter;
  }
}

/**
 * A failure that produced no Problem document at all: a DNS failure, a TLS
 * failure, a proxy that returned HTML, a cancelled request.
 *
 * It is a separate type because the caller's options differ. A `ZoikoTaxError`
 * is the service answering; this is not reaching it, and the reason is outside
 * anything the contract describes.
 */
export class ZoikoTaxTransportError extends Error {
  override readonly cause: unknown;
  /** The HTTP status, where there was a response at all. */
  readonly status: number | undefined;

  constructor(message: string, options: { cause?: unknown; status?: number } = {}) {
    super(message);
    this.name = "ZoikoTaxTransportError";
    this.cause = options.cause;
    this.status = options.status;
  }
}

/** The result of a call: the value, or the reason there is none. */
export type Result<T> = { ok: true; data: T } | { ok: false; error: ZoikoTaxError | ZoikoTaxTransportError };

/** How to reach a cell. */
export interface ClientOptions {
  /**
   * The cell's base URL, such as `https://eu-west-1.zoikotax.com`. A trailing
   * slash is tolerated.
   */
  baseUrl: string;
  /**
   * The fetch implementation. Defaults to the global one. Supplying it is how a
   * test drives this client without a network, and how a server-side caller
   * substitutes an instrumented client.
   */
  fetch?: typeof globalThis.fetch;
  /**
   * Headers added to every request. Useful for a correlation header a platform
   * requires; it is not where a credential goes, because there is no credential.
   */
  headers?: Record<string, string>;
  /**
   * Per-request timeout in milliseconds. Unset means no client-side timeout and
   * the platform's default applies.
   */
  timeoutMs?: number;
}

type Json = Record<string, unknown> | undefined;

/**
 * A client for one cell.
 *
 * One client per cell, because a cell is a residency boundary: data never
 * leaves its region, and a client that transparently failed over to another
 * cell would be moving a tenant's data across one.
 */
export class ZoikoTaxClient {
  readonly #baseUrl: string;
  readonly #fetch: typeof globalThis.fetch;
  readonly #headers: Record<string, string>;
  readonly #timeoutMs: number | undefined;

  constructor(options: ClientOptions) {
    if (!options.baseUrl) throw new TypeError("ZoikoTaxClient: baseUrl is required");
    this.#baseUrl = options.baseUrl.replace(/\/+$/, "");
    this.#fetch = options.fetch ?? globalThis.fetch;
    this.#headers = { ...options.headers };
    this.#timeoutMs = options.timeoutMs;
    if (typeof this.#fetch !== "function") {
      throw new TypeError("ZoikoTaxClient: no fetch implementation; supply options.fetch");
    }
  }

  // --- discovery ----------------------------------------------------------

  /**
   * Report this deployment's effective capability.
   *
   * Call it before treating any figure as authoritative: `authoritative` is
   * false until A4, and a deployment that reports false produces advisory
   * figures that must not be filed.
   */
  getCapabilities(signal?: AbortSignal): Promise<Result<Capabilities>> {
    return this.#send<Capabilities>("GET", "/v1/capabilities", undefined, signal);
  }

  // --- authentication -----------------------------------------------------

  /** Open a session. The response carries no token; the cookie is the session. */
  signIn(
    body: operations["signIn"]["requestBody"]["content"]["application/json"],
    signal?: AbortSignal,
  ): Promise<Result<Session>> {
    return this.#send<Session>("POST", "/v1/auth/sign-in", body, signal);
  }

  /** End the current session. */
  signOut(signal?: AbortSignal): Promise<Result<void>> {
    return this.#send<void>("POST", "/v1/auth/sign-out", undefined, signal);
  }

  /** Who am I, and until when. */
  getSession(signal?: AbortSignal): Promise<Result<Session>> {
    return this.#send<Session>("GET", "/v1/auth/session", undefined, signal);
  }

  /**
   * Change the current subject's password.
   *
   * Every session is revoked, including this one. Expect the next call to fail
   * with `UNAUTHENTICATED`, and send the user to sign in.
   */
  changePassword(
    body: operations["changePassword"]["requestBody"]["content"]["application/json"],
    signal?: AbortSignal,
  ): Promise<Result<void>> {
    return this.#send<void>("POST", "/v1/auth/password", body, signal);
  }

  // --- administration -----------------------------------------------------

  /** The authenticated subject's tenant. */
  getTenant(signal?: AbortSignal): Promise<Result<Tenant>> {
    return this.#send<Tenant>("GET", "/v1/admin/tenant", undefined, signal);
  }

  /** List the tenant's users. */
  listUsers(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<{ users: User[] }>> {
    return this.#send<{ users: User[] }>("GET", `/v1/admin/users${query(params)}`, undefined, signal);
  }

  /** Create a user. Omitting the password creates an `INVITED` user. */
  createUser(
    body: operations["createUser"]["requestBody"]["content"]["application/json"],
    signal?: AbortSignal,
  ): Promise<Result<User>> {
    return this.#send<User>("POST", "/v1/admin/users", body, signal);
  }

  /** Enable or disable a user. Disabling revokes their sessions. */
  setUserStatus(userId: string, status: UserStatus, signal?: AbortSignal): Promise<Result<void>> {
    return this.#send<void>("POST", `/v1/admin/users/${encodeURIComponent(userId)}/status`, { status }, signal);
  }

  /** Grant a role. */
  grantRole(userId: string, role: Role, signal?: AbortSignal): Promise<Result<void>> {
    return this.#send<void>("POST", `/v1/admin/users/${encodeURIComponent(userId)}/roles`, { role }, signal);
  }

  /** Revoke a role. Revoking the last `ADMIN` is refused. */
  revokeRole(userId: string, role: Role, signal?: AbortSignal): Promise<Result<void>> {
    return this.#send<void>(
      "DELETE",
      `/v1/admin/users/${encodeURIComponent(userId)}/roles/${encodeURIComponent(role)}`,
      undefined,
      signal,
    );
  }

  /** List the tenant's sessions. `current` marks the caller's own. */
  listSessions(
    params: { limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<{ sessions: SessionSummary[] }>> {
    return this.#send<{ sessions: SessionSummary[] }>(
      "GET",
      `/v1/admin/sessions${query(params)}`,
      undefined,
      signal,
    );
  }

  /** Revoke a session. It is marked revoked, never deleted. */
  revokeSession(sessionId: string, signal?: AbortSignal): Promise<Result<void>> {
    return this.#send<void>("DELETE", `/v1/admin/sessions/${encodeURIComponent(sessionId)}`, undefined, signal);
  }

  /** Read the tenant's audit trail, most recent first. */
  listAudit(
    params: { limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<{ records: AuditRecord[] }>> {
    return this.#send<{ records: AuditRecord[] }>("GET", `/v1/admin/audit${query(params)}`, undefined, signal);
  }

  // --- determination ------------------------------------------------------

  /**
   * Report what the active content determines by location: the countries
   * covered, the services in each, and every component in force at `at`
   * (now by default). A country absent from it is `UNSUPPORTED`.
   */
  getCoverage(
    params: { at?: string } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"Coverage">>> {
    return this.#send<S<"Coverage">>("GET", `/v1/coverage${query(params)}`, undefined, signal);
  }

  /**
   * Quote a transaction without recording it.
   *
   * A quote is an estimate, never a decision: it is always
   * `authoritative: false` and must not be filed or invoiced from.
   */
  createQuote(
    body: operations["createQuote"]["requestBody"]["content"]["application/json"],
    signal?: AbortSignal,
  ): Promise<Result<Quote>> {
    return this.#send<Quote>("POST", "/v1/quotes", body, signal);
  }

  /**
   * Commit a transaction and record its decision.
   *
   * `idempotencyKey` is mandatory. Mint it before the first attempt and reuse
   * it, unchanged, on every retry of the same request (ADR-0013): that is what
   * makes a retry safe, and this client never retries on its own.
   */
  commitTransaction(
    idempotencyKey: string,
    body: operations["commitTransaction"]["requestBody"]["content"]["application/json"],
    signal?: AbortSignal,
  ): Promise<Result<Decision>> {
    return this.#send<Decision>("POST", "/v1/transactions:commit", body, signal, {
      "Idempotency-Key": idempotencyKey,
    });
  }

  /** List decisions, latest recorded first. `GET /v1/decisions`. */
  listDecisions(
    params: { businessKey?: string; outcome?: S<"Outcome">; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"DecisionSummaryList">>> {
    return this.#send<S<"DecisionSummaryList">>("GET", `/v1/decisions${query(params)}`, undefined, signal);
  }

  /** List refunds, latest requested first. `GET /v1/refunds`. */
  listRefunds(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"RefundList">>> {
    return this.#send<S<"RefundList">>("GET", `/v1/refunds${query(params)}`, undefined, signal);
  }

  /** List batch jobs, latest requested first. `GET /v1/jobs`. */
  listJobs(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"JobList">>> {
    return this.#send<S<"JobList">>("GET", `/v1/jobs${query(params)}`, undefined, signal);
  }

  /** List fiscal documents, latest committed first. `GET /v1/documents`. */
  listDocuments(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"FiscalDocumentList">>> {
    return this.#send<S<"FiscalDocumentList">>("GET", `/v1/documents${query(params)}`, undefined, signal);
  }

  /** List reconciliation runs, latest first. `GET /v1/reconciliations`. */
  listReconciliations(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"ReconciliationRunList">>> {
    return this.#send<S<"ReconciliationRunList">>("GET", `/v1/reconciliations${query(params)}`, undefined, signal);
  }

  /** Read a recorded decision. */
  getDecision(decisionId: string, signal?: AbortSignal): Promise<Result<Decision>> {
    return this.#send<Decision>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}`, undefined, signal);
  }

  /**
   * Replay a recorded decision and compare it byte for byte. The verdict is
   * data, not an error; nothing is recorded.
   */
  replayDecision(decisionId: string, signal?: AbortSignal): Promise<Result<ReplayReport>> {
    return this.#send<ReplayReport>("POST", `/v1/replay/${encodeURIComponent(decisionId)}`, undefined, signal);
  }

  // --- determination ---------------------------------------------------------
  /** Adjust transaction. `POST /v1/transactions:adjust`. */
  adjustTransaction(idempotencyKey: string, body: S<"CommitRequest">, signal?: AbortSignal): Promise<Result<S<"Decision">>> {
    return this.#send<S<"Decision">>("POST", `/v1/transactions:adjust`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Refund transaction. `POST /v1/transactions:refund`. */
  refundTransaction(idempotencyKey: string, body: S<"RefundRequest">, signal?: AbortSignal): Promise<Result<S<"Refund">>> {
    return this.#send<S<"Refund">>("POST", `/v1/transactions:refund`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Get refund. `GET /v1/refunds/{refundId}`. */
  getRefund(refundId: string, signal?: AbortSignal): Promise<Result<S<"Refund">>> {
    return this.#send<S<"Refund">>("GET", `/v1/refunds/${encodeURIComponent(refundId)}`, undefined, signal);
  }

  /** Report refund. `POST /v1/refunds/{refundId}/reports`. */
  reportRefund(refundId: string, body: S<"RefundReportRequest">, signal?: AbortSignal): Promise<Result<S<"Refund">>> {
    return this.#send<S<"Refund">>("POST", `/v1/refunds/${encodeURIComponent(refundId)}/reports`, body, signal);
  }

  /** Submit batch. `POST /v1/batches`. */
  submitBatch(idempotencyKey: string, body: S<"BatchRequest">, signal?: AbortSignal): Promise<Result<S<"Job">>> {
    return this.#send<S<"Job">>("POST", `/v1/batches`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Get job. `GET /v1/jobs/{jobId}`. */
  getJob(jobId: string, signal?: AbortSignal): Promise<Result<S<"Job">>> {
    return this.#send<S<"Job">>("GET", `/v1/jobs/${encodeURIComponent(jobId)}`, undefined, signal);
  }

  /** List decision journals. `GET /v1/decisions/{decisionId}/journals`. */
  listDecisionJournals(decisionId: string, signal?: AbortSignal): Promise<Result<S<"JournalList">>> {
    return this.#send<S<"JournalList">>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}/journals`, undefined, signal);
  }

  /** List decision responsibility. `GET /v1/decisions/{decisionId}/responsibility`. */
  listDecisionResponsibility(decisionId: string, signal?: AbortSignal): Promise<Result<S<"LevyResponsibilityList">>> {
    return this.#send<S<"LevyResponsibilityList">>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}/responsibility`, undefined, signal);
  }

  /** Get decision inclusion. `GET /v1/decisions/{decisionId}/inclusion`. */
  getDecisionInclusion(decisionId: string, signal?: AbortSignal): Promise<Result<S<"InclusionProof">>> {
    return this.#send<S<"InclusionProof">>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}/inclusion`, undefined, signal);
  }

  // --- subledger -------------------------------------------------------------
  /** Get subledger balances. `GET /v1/subledger/balances`. */
  getSubledgerBalances(signal?: AbortSignal): Promise<Result<S<"SubledgerBalances">>> {
    return this.#send<S<"SubledgerBalances">>("GET", `/v1/subledger/balances`, undefined, signal);
  }

  /** Get subledger period. `GET /v1/subledger/periods/{period}`. */
  getSubledgerPeriod(period: string, signal?: AbortSignal): Promise<Result<S<"SubledgerPeriod">>> {
    return this.#send<S<"SubledgerPeriod">>("GET", `/v1/subledger/periods/${encodeURIComponent(period)}`, undefined, signal);
  }

  /** Transition subledger period. `POST /v1/subledger/periods/{period}/transitions`. */
  transitionSubledgerPeriod(period: string, body: S<"PeriodTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"SubledgerPeriod">>> {
    return this.#send<S<"SubledgerPeriod">>("POST", `/v1/subledger/periods/${encodeURIComponent(period)}/transitions`, body, signal);
  }

  /** Request period reopen. `POST /v1/subledger/periods/{period}/reopen-requests`. */
  requestPeriodReopen(period: string, body: S<"ReopenRequestBody">, signal?: AbortSignal): Promise<Result<S<"PeriodReopenRequest">>> {
    return this.#send<S<"PeriodReopenRequest">>("POST", `/v1/subledger/periods/${encodeURIComponent(period)}/reopen-requests`, body, signal);
  }

  /** Approve period reopen. `POST /v1/subledger/periods/{period}/reopen-requests/{requestId}/approval`. */
  approvePeriodReopen(period: string, requestId: string, signal?: AbortSignal): Promise<Result<S<"SubledgerPeriod">>> {
    return this.#send<S<"SubledgerPeriod">>("POST", `/v1/subledger/periods/${encodeURIComponent(period)}/reopen-requests/${encodeURIComponent(requestId)}/approval`, undefined, signal);
  }

  // --- obligations -----------------------------------------------------------
  /** List obligations. `GET /v1/obligations`. */
  listObligations(params: { status?: string; limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"ObligationList">>> {
    return this.#send<S<"ObligationList">>("GET", `/v1/obligations${query(params)}`, undefined, signal);
  }

  /** Get obligation. `GET /v1/obligations/{obligationId}`. */
  getObligation(obligationId: string, signal?: AbortSignal): Promise<Result<S<"Obligation">>> {
    return this.#send<S<"Obligation">>("GET", `/v1/obligations/${encodeURIComponent(obligationId)}`, undefined, signal);
  }

  /** Ask the AI plane to explain one obligation. `POST /v1/obligations/{obligationId}/explanation`. */
  explainObligation(obligationId: string, signal?: AbortSignal): Promise<Result<S<"ObligationExplanation">>> {
    return this.#send<S<"ObligationExplanation">>("POST", `/v1/obligations/${encodeURIComponent(obligationId)}/explanation`, undefined, signal);
  }

  /** Ask the AI plane to explain one committed decision. The wording is the model's; Go fills every figure. `POST /v1/decisions/{decisionId}/explanation`. */
  explainDecision(decisionId: string, signal?: AbortSignal): Promise<Result<S<"DecisionExplanation">>> {
    return this.#send<S<"DecisionExplanation">>("POST", `/v1/decisions/${encodeURIComponent(decisionId)}/explanation`, undefined, signal);
  }

  /** The explanation already held for one committed decision, read with no AI call; `404` when none is held yet. `GET /v1/decisions/{decisionId}/explanation`. */
  getDecisionExplanation(decisionId: string, signal?: AbortSignal): Promise<Result<S<"DecisionExplanation">>> {
    return this.#send<S<"DecisionExplanation">>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}/explanation`, undefined, signal);
  }

  /** Transition obligation. `POST /v1/obligations/{obligationId}/transitions`. */
  transitionObligation(obligationId: string, body: S<"ObligationTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"Obligation">>> {
    return this.#send<S<"Obligation">>("POST", `/v1/obligations/${encodeURIComponent(obligationId)}/transitions`, body, signal);
  }

  // --- documents -------------------------------------------------------------
  /** Issue document. `POST /v1/documents`. */
  issueDocument(idempotencyKey: string, body: S<"DocumentRequest">, signal?: AbortSignal): Promise<Result<S<"FiscalDocument">>> {
    return this.#send<S<"FiscalDocument">>("POST", `/v1/documents`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Get document. `GET /v1/documents/{documentId}`. */
  getDocument(documentId: string, signal?: AbortSignal): Promise<Result<S<"FiscalDocument">>> {
    return this.#send<S<"FiscalDocument">>("GET", `/v1/documents/${encodeURIComponent(documentId)}`, undefined, signal);
  }

  /** Correct document. `POST /v1/documents/{documentId}/corrections`. */
  correctDocument(documentId: string, idempotencyKey: string, body: S<"CorrectionRequest">, signal?: AbortSignal): Promise<Result<S<"FiscalDocument">>> {
    return this.#send<S<"FiscalDocument">>("POST", `/v1/documents/${encodeURIComponent(documentId)}/corrections`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Get document lineage. `GET /v1/documents/{documentId}/lineage`. */
  getDocumentLineage(documentId: string, signal?: AbortSignal): Promise<Result<S<"DocumentLineage">>> {
    return this.#send<S<"DocumentLineage">>("GET", `/v1/documents/${encodeURIComponent(documentId)}/lineage`, undefined, signal);
  }

  // --- reconciliation --------------------------------------------------------
  /** Run reconciliation. `POST /v1/reconciliations`. */
  runReconciliation(body: S<"ReconciliationRequest">, signal?: AbortSignal): Promise<Result<S<"ReconciliationRun">>> {
    return this.#send<S<"ReconciliationRun">>("POST", `/v1/reconciliations`, body, signal);
  }

  /** Get reconciliation. `GET /v1/reconciliations/{runId}`. */
  getReconciliation(runId: string, signal?: AbortSignal): Promise<Result<S<"ReconciliationRun">>> {
    return this.#send<S<"ReconciliationRun">>("GET", `/v1/reconciliations/${encodeURIComponent(runId)}`, undefined, signal);
  }

  /** Resolve reconciliation item. `POST /v1/reconciliations/{runId}/items/{itemId}/resolution`. */
  resolveReconciliationItem(runId: string, itemId: string, body: S<"ResolutionRequest">, signal?: AbortSignal): Promise<Result<S<"ReconciliationItem">>> {
    return this.#send<S<"ReconciliationItem">>("POST", `/v1/reconciliations/${encodeURIComponent(runId)}/items/${encodeURIComponent(itemId)}/resolution`, body, signal);
  }

  // --- evidence --------------------------------------------------------------
  /** List seals. `GET /v1/seals`. */
  listSeals(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"SealList">>> {
    return this.#send<S<"SealList">>("GET", `/v1/seals${query(params)}`, undefined, signal);
  }

  /** Seal period. `POST /v1/seals`. */
  sealPeriod(body: S<"SealRequest">, signal?: AbortSignal): Promise<Result<S<"Seal">>> {
    return this.#send<S<"Seal">>("POST", `/v1/seals`, body, signal);
  }

  /** Get seal. `GET /v1/seals/{sealId}`. */
  getSeal(sealId: string, signal?: AbortSignal): Promise<Result<S<"SealDocument">>> {
    return this.#send<S<"SealDocument">>("GET", `/v1/seals/${encodeURIComponent(sealId)}`, undefined, signal);
  }

  /** Verify seal. `GET /v1/seals/{sealId}/verification`. */
  verifySeal(sealId: string, signal?: AbortSignal): Promise<Result<S<"SealVerification">>> {
    return this.#send<S<"SealVerification">>("GET", `/v1/seals/${encodeURIComponent(sealId)}/verification`, undefined, signal);
  }

  // --- retention -------------------------------------------------------------
  /** List retention policies. `GET /v1/retention/policies`. */
  listRetentionPolicies(signal?: AbortSignal): Promise<Result<S<"RetentionPolicyList">>> {
    return this.#send<S<"RetentionPolicyList">>("GET", `/v1/retention/policies`, undefined, signal);
  }

  /** Record retention policy. `POST /v1/retention/policies`. */
  recordRetentionPolicy(body: S<"RetentionPolicyRequest">, signal?: AbortSignal): Promise<Result<S<"RetentionPolicy">>> {
    return this.#send<S<"RetentionPolicy">>("POST", `/v1/retention/policies`, body, signal);
  }

  /** List legal holds. `GET /v1/legal-holds`. */
  listLegalHolds(signal?: AbortSignal): Promise<Result<S<"LegalHoldList">>> {
    return this.#send<S<"LegalHoldList">>("GET", `/v1/legal-holds`, undefined, signal);
  }

  /** Place legal hold. `POST /v1/legal-holds`. */
  placeLegalHold(body: S<"LegalHoldRequest">, signal?: AbortSignal): Promise<Result<S<"LegalHold">>> {
    return this.#send<S<"LegalHold">>("POST", `/v1/legal-holds`, body, signal);
  }

  /** Get legal hold. `GET /v1/legal-holds/{holdId}`. */
  getLegalHold(holdId: string, signal?: AbortSignal): Promise<Result<S<"LegalHold">>> {
    return this.#send<S<"LegalHold">>("GET", `/v1/legal-holds/${encodeURIComponent(holdId)}`, undefined, signal);
  }

  /** Change legal hold scope. `POST /v1/legal-holds/{holdId}/scope`. */
  changeLegalHoldScope(holdId: string, body: S<"LegalHoldScopeRequest">, signal?: AbortSignal): Promise<Result<S<"LegalHold">>> {
    return this.#send<S<"LegalHold">>("POST", `/v1/legal-holds/${encodeURIComponent(holdId)}/scope`, body, signal);
  }

  /** Release legal hold. `POST /v1/legal-holds/{holdId}/release`. */
  releaseLegalHold(holdId: string, body: S<"LegalHoldReleaseRequest">, signal?: AbortSignal): Promise<Result<S<"LegalHold">>> {
    return this.#send<S<"LegalHold">>("POST", `/v1/legal-holds/${encodeURIComponent(holdId)}/release`, body, signal);
  }

  /** Get decision retention. `GET /v1/decisions/{decisionId}/retention`. */
  getDecisionRetention(decisionId: string, signal?: AbortSignal): Promise<Result<S<"RetentionVerdict">>> {
    return this.#send<S<"RetentionVerdict">>("GET", `/v1/decisions/${encodeURIComponent(decisionId)}/retention`, undefined, signal);
  }

  // --- legal -----------------------------------------------------------------
  /** Get legal matrix. `GET /v1/legal/matrix`. */
  getLegalMatrix(signal?: AbortSignal): Promise<Result<S<"LegalMatrix">>> {
    return this.#send<S<"LegalMatrix">>("GET", `/v1/legal/matrix`, undefined, signal);
  }

  /** List authorizations. `GET /v1/legal/authorizations`. */
  listAuthorizations(signal?: AbortSignal): Promise<Result<S<"AuthorizationList">>> {
    return this.#send<S<"AuthorizationList">>("GET", `/v1/legal/authorizations`, undefined, signal);
  }

  /** Grant authorization. `POST /v1/legal/authorizations`. */
  grantAuthorization(body: S<"AuthorizationRequest">, signal?: AbortSignal): Promise<Result<S<"CustomerAuthorization">>> {
    return this.#send<S<"CustomerAuthorization">>("POST", `/v1/legal/authorizations`, body, signal);
  }

  /** Get authorization. `GET /v1/legal/authorizations/{authorizationId}`. */
  getAuthorization(authorizationId: string, signal?: AbortSignal): Promise<Result<S<"CustomerAuthorization">>> {
    return this.#send<S<"CustomerAuthorization">>("GET", `/v1/legal/authorizations/${encodeURIComponent(authorizationId)}`, undefined, signal);
  }

  /** Revoke authorization. `POST /v1/legal/authorizations/{authorizationId}/revocation`. */
  revokeAuthorization(authorizationId: string, body: S<"RevocationRequest">, signal?: AbortSignal): Promise<Result<S<"CustomerAuthorization">>> {
    return this.#send<S<"CustomerAuthorization">>("POST", `/v1/legal/authorizations/${encodeURIComponent(authorizationId)}/revocation`, body, signal);
  }

  /** Check authorization. `POST /v1/legal/authorization-checks`. */
  checkAuthorization(body: S<"AuthorizationCheckRequest">, signal?: AbortSignal): Promise<Result<S<"AuthorizationCheck">>> {
    return this.#send<S<"AuthorizationCheck">>("POST", `/v1/legal/authorization-checks`, body, signal);
  }

  // --- compliance ------------------------------------------------------------
  /** List compliance packages, in queue order. `GET /v1/compliance/packages`. */
  listCompliancePackages(params: { status?: string; limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"CompliancePackageList">>> {
    return this.#send<S<"CompliancePackageList">>("GET", `/v1/compliance/packages${query(params)}`, undefined, signal);
  }

  /** Create compliance package; `200` returns the one already made. `POST /v1/compliance/packages`. */
  createCompliancePackage(body: S<"CreateCompliancePackageRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages`, body, signal);
  }

  /** Get compliance package. `GET /v1/compliance/packages/{packageId}`. */
  getCompliancePackage(packageId: string, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("GET", `/v1/compliance/packages/${encodeURIComponent(packageId)}`, undefined, signal);
  }

  /** Prepare compliance package. `POST /v1/compliance/packages/{packageId}/preparation`. */
  prepareCompliancePackage(packageId: string, body: S<"PreparationRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/preparation`, body, signal);
  }

  /** Review compliance package. `POST /v1/compliance/packages/{packageId}/review`. */
  reviewCompliancePackage(packageId: string, body: S<"ComplianceReviewRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/review`, body, signal);
  }

  /** Approve compliance package. `POST /v1/compliance/packages/{packageId}/approval`. */
  approveCompliancePackage(packageId: string, body: S<"ComplianceApprovalRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/approval`, body, signal);
  }

  /** Submit compliance package. `POST /v1/compliance/packages/{packageId}/submission`. */
  submitCompliancePackage(packageId: string, body: S<"ComplianceSubmissionRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/submission`, body, signal);
  }

  /** Acknowledge compliance package. `POST /v1/compliance/packages/{packageId}/acknowledgement`. */
  acknowledgeCompliancePackage(packageId: string, body: S<"ComplianceAcknowledgementRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/acknowledgement`, body, signal);
  }

  /** Resolve compliance package. `POST /v1/compliance/packages/{packageId}/resolution`. */
  resolveCompliancePackage(packageId: string, body: S<"ComplianceResolutionRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/resolution`, body, signal);
  }

  /** Cancel compliance package. `POST /v1/compliance/packages/{packageId}/cancellation`. */
  cancelCompliancePackage(packageId: string, body: S<"ComplianceCancellationRequest">, signal?: AbortSignal): Promise<Result<S<"CompliancePackage">>> {
    return this.#send<S<"CompliancePackage">>("POST", `/v1/compliance/packages/${encodeURIComponent(packageId)}/cancellation`, body, signal);
  }

  // --- remittance ------------------------------------------------------------
  /** List payee versions. `GET /v1/remittances/beneficiaries`. */
  listBeneficiaries(signal?: AbortSignal): Promise<Result<S<"BeneficiaryList">>> {
    return this.#send<S<"BeneficiaryList">>("GET", `/v1/remittances/beneficiaries`, undefined, signal);
  }

  /** Record a payee version. `POST /v1/remittances/beneficiaries`. */
  createBeneficiary(body: S<"BeneficiaryRequest">, signal?: AbortSignal): Promise<Result<S<"Beneficiary">>> {
    return this.#send<S<"Beneficiary">>("POST", `/v1/remittances/beneficiaries`, body, signal);
  }

  /** Verify a payee version. `POST /v1/remittances/beneficiaries/{beneficiaryId}/verification`. */
  verifyBeneficiary(beneficiaryId: string, body: S<"BeneficiaryVerificationRequest">, signal?: AbortSignal): Promise<Result<S<"Beneficiary">>> {
    return this.#send<S<"Beneficiary">>("POST", `/v1/remittances/beneficiaries/${encodeURIComponent(beneficiaryId)}/verification`, body, signal);
  }

  /** Suspend a payee version. `POST /v1/remittances/beneficiaries/{beneficiaryId}/suspension`. */
  suspendBeneficiary(beneficiaryId: string, body: S<"BeneficiarySuspensionRequest">, signal?: AbortSignal): Promise<Result<S<"Beneficiary">>> {
    return this.#send<S<"Beneficiary">>("POST", `/v1/remittances/beneficiaries/${encodeURIComponent(beneficiaryId)}/suspension`, body, signal);
  }

  /** List payments, overdue first. `GET /v1/remittances`. */
  listRemittances(params: { status?: string; limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"RemittanceList">>> {
    return this.#send<S<"RemittanceList">>("GET", `/v1/remittances${query(params)}`, undefined, signal);
  }

  /** Make a payment instruction; `200` returns the live one already made. `POST /v1/remittances`. */
  createRemittance(body: S<"RemittanceRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances`, body, signal);
  }

  /** Get payment. `GET /v1/remittances/{remittanceId}`. */
  getRemittance(remittanceId: string, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("GET", `/v1/remittances/${encodeURIComponent(remittanceId)}`, undefined, signal);
  }

  /** Approve payment. `POST /v1/remittances/{remittanceId}/approval`. */
  approveRemittance(remittanceId: string, body: S<"RemittanceApprovalRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/approval`, body, signal);
  }

  /** Submit payment. `POST /v1/remittances/{remittanceId}/submission`. */
  submitRemittance(remittanceId: string, body: S<"RemittanceSubmissionRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/submission`, body, signal);
  }

  /** Record provider status. `POST /v1/remittances/{remittanceId}/provider-status`. */
  recordRemittanceStatus(remittanceId: string, body: S<"RemittanceStatusRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/provider-status`, body, signal);
  }

  /** Resolve uncertain payment. `POST /v1/remittances/{remittanceId}/resolution`. */
  resolveRemittance(remittanceId: string, body: S<"RemittanceResolutionRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/resolution`, body, signal);
  }

  /** Record returned payment. `POST /v1/remittances/{remittanceId}/return`. */
  returnRemittance(remittanceId: string, body: S<"RemittanceReturnRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/return`, body, signal);
  }

  /** Cancel payment. `POST /v1/remittances/{remittanceId}/cancellation`. */
  cancelRemittance(remittanceId: string, body: S<"RemittanceCancellationRequest">, signal?: AbortSignal): Promise<Result<S<"Remittance">>> {
    return this.#send<S<"Remittance">>("POST", `/v1/remittances/${encodeURIComponent(remittanceId)}/cancellation`, body, signal);
  }

  // --- provider contributions ------------------------------------------------
  /** List provider contributions, newest first, in any status. `GET /v1/contributions`. */
  listContributions(
    params: { period?: string; regime?: string; status?: string; legalEntityId?: string; sourceType?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"ProviderContributionList">>> {
    return this.#send<S<"ProviderContributionList">>("GET", `/v1/contributions${query(params)}`, undefined, signal);
  }

  /**
   * Record a contribution from one source event; `200` returns the one this
   * source event and version already recorded. Idempotent on the source key,
   * not on an Idempotency-Key. `POST /v1/contributions`.
   */
  recordContribution(body: S<"ContributionRequest">, signal?: AbortSignal): Promise<Result<S<"ProviderContribution">>> {
    return this.#send<S<"ProviderContribution">>("POST", `/v1/contributions`, body, signal);
  }

  /** A period's control totals. `GET /v1/contributions/summary`. */
  getContributionSummary(period: string, signal?: AbortSignal): Promise<Result<S<"ContributionSummary">>> {
    return this.#send<S<"ContributionSummary">>("GET", `/v1/contributions/summary${query({ period })}`, undefined, signal);
  }

  /** A contribution with its history and links. `GET /v1/contributions/{contributionId}/trace`. */
  getContributionTrace(contributionId: string, signal?: AbortSignal): Promise<Result<S<"ContributionTrace">>> {
    return this.#send<S<"ContributionTrace">>("GET", `/v1/contributions/${encodeURIComponent(contributionId)}/trace`, undefined, signal);
  }

  /** Quarantine a contribution. `POST /v1/contributions/{contributionId}/quarantine`. */
  quarantineContribution(contributionId: string, body: S<"ContributionTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"ProviderContribution">>> {
    return this.#send<S<"ProviderContribution">>("POST", `/v1/contributions/${encodeURIComponent(contributionId)}/quarantine`, body, signal);
  }

  /** Release a quarantined contribution. `POST /v1/contributions/{contributionId}/release`. */
  releaseContribution(contributionId: string, body: S<"ContributionTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"ProviderContribution">>> {
    return this.#send<S<"ProviderContribution">>("POST", `/v1/contributions/${encodeURIComponent(contributionId)}/release`, body, signal);
  }

  // --- ERP journal bridge and GL reconciliation ------------------------------
  /** List the ERP journal bridges with their mapping versions. `GET /v1/erp-bridges`. */
  listERPBridges(signal?: AbortSignal): Promise<Result<S<"ERPBridgeList">>> {
    return this.#send<S<"ERPBridgeList">>("GET", `/v1/erp-bridges`, undefined, signal);
  }

  /** Connect a legal entity's subledger to a customer general ledger. `POST /v1/erp-bridges`. */
  createERPBridge(body: S<"ERPBridgeRequest">, signal?: AbortSignal): Promise<Result<S<"ERPBridge">>> {
    return this.#send<S<"ERPBridge">>("POST", `/v1/erp-bridges`, body, signal);
  }

  /**
   * Record the bridge's next account mapping version; `200` when it is the
   * current one already. `POST /v1/erp-bridges/{bridgeId}/mappings`.
   */
  recordERPMapping(bridgeId: string, body: S<"ERPMappingRequest">, signal?: AbortSignal): Promise<Result<S<"ERPBridge">>> {
    return this.#send<S<"ERPBridge">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/mappings`, body, signal);
  }

  /** A bridge's export batches, newest first. `GET /v1/erp-bridges/{bridgeId}/exports`. */
  listERPExports(
    bridgeId: string,
    params: { period?: string; currency?: string; status?: string } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"ERPExportList">>> {
    return this.#send<S<"ERPExportList">>("GET", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports${query(params)}`, undefined, signal);
  }

  /**
   * Prepare and seal an export batch; `200` returns the prepared batch that
   * already holds the journals. `POST /v1/erp-bridges/{bridgeId}/exports`.
   */
  prepareERPExport(bridgeId: string, body: S<"ERPExportRequest">, signal?: AbortSignal): Promise<Result<S<"ERPExport">>> {
    return this.#send<S<"ERPExport">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports`, body, signal);
  }

  /** One batch with its lines and delivery evidence. `GET /v1/erp-bridges/{bridgeId}/exports/{batchId}`. */
  getERPExport(bridgeId: string, batchId: string, signal?: AbortSignal): Promise<Result<S<"ERPExport">>> {
    return this.#send<S<"ERPExport">>("GET", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports/${encodeURIComponent(batchId)}`, undefined, signal);
  }

  /**
   * Authorise and dispatch a sealed batch: `202` with a new attempt, `200`
   * when it was already sent. Idempotent on the batch, not on an
   * Idempotency-Key. `POST /v1/erp-bridges/{bridgeId}/exports/{batchId}/dispatch`.
   */
  dispatchERPExport(bridgeId: string, batchId: string, body: S<"ERPDispatchRequest">, signal?: AbortSignal): Promise<Result<S<"ERPExport">>> {
    return this.#send<S<"ERPExport">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports/${encodeURIComponent(batchId)}/dispatch`, body, signal);
  }

  /** Record what the ERP answered about an attempt. `POST /v1/erp-bridges/{bridgeId}/exports/{batchId}/responses`. */
  recordERPResponse(bridgeId: string, batchId: string, body: S<"ERPResponseRequest">, signal?: AbortSignal): Promise<Result<S<"ERPExport">>> {
    return this.#send<S<"ERPExport">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports/${encodeURIComponent(batchId)}/responses`, body, signal);
  }

  /** Withdraw a prepared batch that was never dispatched. `POST /v1/erp-bridges/{bridgeId}/exports/{batchId}/withdrawal`. */
  withdrawERPExport(bridgeId: string, batchId: string, body: S<"ERPWithdrawalRequest">, signal?: AbortSignal): Promise<Result<S<"ERPExport">>> {
    return this.#send<S<"ERPExport">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/exports/${encodeURIComponent(batchId)}/withdrawal`, body, signal);
  }

  /** The GL balances the ERP reported. `GET /v1/erp-bridges/{bridgeId}/gl-balances`. */
  listGLSnapshots(bridgeId: string, params: { period?: string } = {}, signal?: AbortSignal): Promise<Result<S<"GLSnapshotList">>> {
    return this.#send<S<"GLSnapshotList">>("GET", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/gl-balances${query(params)}`, undefined, signal);
  }

  /** Record the GL balances an ERP reported for a period. `POST /v1/erp-bridges/{bridgeId}/gl-balances`. */
  recordGLSnapshot(bridgeId: string, body: S<"GLSnapshotRequest">, signal?: AbortSignal): Promise<Result<S<"GLSnapshot">>> {
    return this.#send<S<"GLSnapshot">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/gl-balances`, body, signal);
  }

  /** The subledger-to-GL reconciliations. `GET /v1/erp-bridges/{bridgeId}/gl-reconciliations`. */
  listGLReconciliations(bridgeId: string, params: { period?: string } = {}, signal?: AbortSignal): Promise<Result<S<"GLReconciliationList">>> {
    return this.#send<S<"GLReconciliationList">>("GET", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/gl-reconciliations${query(params)}`, undefined, signal);
  }

  /** Reconcile the subledger with an ERP's GL balances. `POST /v1/erp-bridges/{bridgeId}/gl-reconciliations`. */
  runGLReconciliation(bridgeId: string, body: S<"GLReconciliationRequest">, signal?: AbortSignal): Promise<Result<S<"GLReconciliation">>> {
    return this.#send<S<"GLReconciliation">>("POST", `/v1/erp-bridges/${encodeURIComponent(bridgeId)}/gl-reconciliations`, body, signal);
  }

  // --- e-invoicing / CTC (Doc 21) -------------------------------------------
  /** Country applicability records. `GET /v1/ctc/applicability`. */
  listCTCApplicability(params: { legalEntityId?: string; country?: string; status?: S<"CTCApplicabilityStatus"> } = {}, signal?: AbortSignal): Promise<Result<S<"CTCApplicabilityList">>> {
    return this.#send<S<"CTCApplicabilityList">>("GET", `/v1/ctc/applicability${query(params)}`, undefined, signal);
  }

  /** Record a country applicability record, in DRAFT. `POST /v1/ctc/applicability`. */
  createCTCApplicability(body: S<"CTCApplicabilityRequest">, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("POST", `/v1/ctc/applicability`, body, signal);
  }

  /** One country applicability record. `GET /v1/ctc/applicability/{applicabilityId}`. */
  getCTCApplicability(applicabilityId: string, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("GET", `/v1/ctc/applicability/${encodeURIComponent(applicabilityId)}`, undefined, signal);
  }

  /** Record the next version of a record's terms. `POST /v1/ctc/applicability/{applicabilityId}/versions`. */
  reviseCTCApplicability(applicabilityId: string, body: S<"CTCTerms">, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("POST", `/v1/ctc/applicability/${encodeURIComponent(applicabilityId)}/versions`, body, signal);
  }

  /** Attach an evidence document by its SHA-256. `POST /v1/ctc/applicability/{applicabilityId}/evidence`. */
  addCTCApplicabilityEvidence(applicabilityId: string, body: S<"EvidenceDocument">, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("POST", `/v1/ctc/applicability/${encodeURIComponent(applicabilityId)}/evidence`, body, signal);
  }

  /** Sign a G0–G4 release gate on a record's version. `POST /v1/ctc/applicability/{applicabilityId}/gates`. */
  signCTCApplicabilityGate(applicabilityId: string, body: S<"CTCGateRequest">, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("POST", `/v1/ctc/applicability/${encodeURIComponent(applicabilityId)}/gates`, body, signal);
  }

  /** Submit, return, activate, suspend, resume or retire a record. `POST /v1/ctc/applicability/{applicabilityId}/transitions`. */
  transitionCTCApplicability(applicabilityId: string, body: S<"CTCTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"CTCApplicability">>> {
    return this.#send<S<"CTCApplicability">>("POST", `/v1/ctc/applicability/${encodeURIComponent(applicabilityId)}/transitions`, body, signal);
  }

  /** What a cell owes on a date; REVIEW_BLOCKED when no active record decides. `GET /v1/ctc/resolution`. */
  resolveCTCApplicability(params: { legalEntityId?: string; country: string; documentType: S<"CTCDocumentType">; buyerKind: S<"CTCBuyerKind">; date: string }, signal?: AbortSignal): Promise<Result<S<"CTCResolution">>> {
    return this.#send<S<"CTCResolution">>("GET", `/v1/ctc/resolution${query(params)}`, undefined, signal);
  }

  /** Format validation reports, newest first. `GET /v1/ctc/validations`. */
  listCTCValidations(params: { documentId?: string; applicabilityId?: string } = {}, signal?: AbortSignal): Promise<Result<S<"CTCValidationList">>> {
    return this.#send<S<"CTCValidationList">>("GET", `/v1/ctc/validations${query(params)}`, undefined, signal);
  }

  /** Validate a fiscal document under a record; 200 with the same report when already made. `POST /v1/ctc/validations`. */
  validateCTCDocument(body: S<"CTCValidationRequest">, signal?: AbortSignal): Promise<Result<S<"CTCValidation">>> {
    return this.#send<S<"CTCValidation">>("POST", `/v1/ctc/validations`, body, signal);
  }

  /** One validation report. `GET /v1/ctc/validations/{validationId}`. */
  getCTCValidation(validationId: string, signal?: AbortSignal): Promise<Result<S<"CTCValidation">>> {
    return this.#send<S<"CTCValidation">>("GET", `/v1/ctc/validations/${encodeURIComponent(validationId)}`, undefined, signal);
  }

  /** Authority submissions, newest first. `GET /v1/ctc/submissions`. */
  listCTCSubmissions(params: { documentId?: string; applicabilityId?: string; status?: S<"CTCSubmissionStatus"> } = {}, signal?: AbortSignal): Promise<Result<S<"CTCSubmissionList">>> {
    return this.#send<S<"CTCSubmissionList">>("GET", `/v1/ctc/submissions${query(params)}`, undefined, signal);
  }

  /** Prepare and seal a submission; 200 with the live one when it exists. `POST /v1/ctc/submissions`. */
  prepareCTCSubmission(body: S<"CTCSubmissionRequest">, signal?: AbortSignal): Promise<Result<S<"CTCSubmission">>> {
    return this.#send<S<"CTCSubmission">>("POST", `/v1/ctc/submissions`, body, signal);
  }

  /** One submission with its events. `GET /v1/ctc/submissions/{submissionId}`. */
  getCTCSubmission(submissionId: string, signal?: AbortSignal): Promise<Result<S<"CTCSubmission">>> {
    return this.#send<S<"CTCSubmission">>("GET", `/v1/ctc/submissions/${encodeURIComponent(submissionId)}`, undefined, signal);
  }

  /** Authorise one dispatch attempt on the reviewed payload digest. `POST /v1/ctc/submissions/{submissionId}/dispatch`. */
  dispatchCTCSubmission(submissionId: string, body: S<"CTCDispatchRequest">, signal?: AbortSignal): Promise<Result<S<"CTCSubmission">>> {
    return this.#send<S<"CTCSubmission">>("POST", `/v1/ctc/submissions/${encodeURIComponent(submissionId)}/dispatch`, body, signal);
  }

  /** Record what the rail or the authority answered. `POST /v1/ctc/submissions/{submissionId}/responses`. */
  recordCTCResponse(submissionId: string, body: S<"CTCResponseRequest">, signal?: AbortSignal): Promise<Result<S<"CTCSubmission">>> {
    return this.#send<S<"CTCSubmission">>("POST", `/v1/ctc/submissions/${encodeURIComponent(submissionId)}/responses`, body, signal);
  }

  /** Withdraw a prepared submission never dispatched. `POST /v1/ctc/submissions/{submissionId}/withdrawal`. */
  withdrawCTCSubmission(submissionId: string, body: S<"CTCWithdrawalRequest">, signal?: AbortSignal): Promise<Result<S<"CTCSubmission">>> {
    return this.#send<S<"CTCSubmission">>("POST", `/v1/ctc/submissions/${encodeURIComponent(submissionId)}/withdrawal`, body, signal);
  }

  // --- regulatory notices ---------------------------------------------------
  /**
   * List the regulatory notice register, in working order. `GET /v1/notices`.
   * Amount bounds are decimal strings compared on the server, in `currency`.
   */
  listNotices(params: NoticeListParams = {}, signal?: AbortSignal): Promise<Result<S<"NoticeList">>> {
    const { urgent, includeClosed, ...rest } = params;
    return this.#send<S<"NoticeList">>("GET", `/v1/notices${query({
      ...rest,
      urgent: urgent === undefined ? undefined : String(urgent),
      includeClosed: includeClosed === undefined ? undefined : String(includeClosed),
    })}`, undefined, signal);
  }

  /** Register a notice as received. `POST /v1/notices`. */
  createNotice(body: S<"CreateNoticeRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices`, body, signal);
  }

  /** Get notice. `GET /v1/notices/{noticeId}`. */
  getNotice(noticeId: string, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("GET", `/v1/notices/${encodeURIComponent(noticeId)}`, undefined, signal);
  }

  /** The statutory deadline ledger. `GET /v1/notices/{noticeId}/deadlines`. */
  getNoticeDeadlines(noticeId: string, signal?: AbortSignal): Promise<Result<S<"NoticeDeadlineLedger">>> {
    return this.#send<S<"NoticeDeadlineLedger">>("GET", `/v1/notices/${encodeURIComponent(noticeId)}/deadlines`, undefined, signal);
  }

  /** Confirm or extend the statutory deadline. `POST /v1/notices/{noticeId}/deadlines`. */
  recordNoticeDeadline(noticeId: string, body: S<"NoticeDeadlineRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/deadlines`, body, signal);
  }

  /** Move a notice through review, or close it. `POST /v1/notices/{noticeId}/transitions`. */
  transitionNotice(noticeId: string, body: S<"NoticeTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/transitions`, body, signal);
  }

  /** Record authenticity. `POST /v1/notices/{noticeId}/authenticity`. */
  recordNoticeAuthenticity(noticeId: string, body: S<"NoticeAuthenticityRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/authenticity`, body, signal);
  }

  /** Escalate to legal. `POST /v1/notices/{noticeId}/escalations`. */
  escalateNotice(noticeId: string, body: S<"NoticeEscalationRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/escalations`, body, signal);
  }

  /** Resolve the recipient legal entity. `POST /v1/notices/{noticeId}/entity`. */
  resolveNoticeEntity(noticeId: string, body: S<"NoticeEntityRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/entity`, body, signal);
  }

  /** Assign the deadline owner and SLA. `POST /v1/notices/{noticeId}/owner`. */
  assignNoticeOwner(noticeId: string, body: S<"NoticeOwnerRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/owner`, body, signal);
  }

  /** Record a document by its SHA-256; nothing is uploaded. `POST /v1/notices/{noticeId}/attachments`. */
  recordNoticeAttachment(noticeId: string, body: S<"NoticeAttachmentRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/attachments`, body, signal);
  }

  /** Prepare a response package. `POST /v1/notices/{noticeId}/response-packages`. */
  prepareNoticeResponse(noticeId: string, body: S<"NoticeResponsePackageRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/response-packages`, body, signal);
  }

  /** Approve the response package (four-eye). `POST /v1/notices/{noticeId}/response-approval`. */
  approveNoticeResponse(noticeId: string, body: S<"NoticeApprovalRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/response-approval`, body, signal);
  }

  /** Record the authority receipt of the response. `POST /v1/notices/{noticeId}/submission`. */
  recordNoticeSubmission(noticeId: string, body: S<"NoticeSubmissionRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/submission`, body, signal);
  }

  /** Record what the authority decided. `POST /v1/notices/{noticeId}/outcome`. */
  recordNoticeOutcome(noticeId: string, body: S<"NoticeOutcomeRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/outcome`, body, signal);
  }

  /** Lodge an appeal against the outcome. `POST /v1/notices/{noticeId}/appeal`. */
  lodgeNoticeAppeal(noticeId: string, body: S<"NoticeAppealRequest">, signal?: AbortSignal): Promise<Result<S<"Notice">>> {
    return this.#send<S<"Notice">>("POST", `/v1/notices/${encodeURIComponent(noticeId)}/appeal`, body, signal);
  }

  // --- regulatory workpapers ------------------------------------------------
  /** List workpapers, newest period first, with their builds' summaries. `GET /v1/workpapers`. */
  listWorkpapers(
    params: { period?: string; duty?: string; status?: string; legalEntityId?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"WorkpaperList">>> {
    return this.#send<S<"WorkpaperList">>("GET", `/v1/workpapers${query(params)}`, undefined, signal);
  }

  /**
   * Open a workpaper for a legal filer, duty and period; `200` returns the one
   * already open with the same header. Idempotent on the three, not on an
   * Idempotency-Key. `POST /v1/workpapers`.
   */
  createWorkpaper(body: S<"WorkpaperRequest">, signal?: AbortSignal): Promise<Result<S<"Workpaper">>> {
    return this.#send<S<"Workpaper">>("POST", `/v1/workpapers`, body, signal);
  }

  /** A workpaper with its latest build, exceptions and history. `GET /v1/workpapers/{workpaperId}`. */
  getWorkpaper(workpaperId: string, signal?: AbortSignal): Promise<Result<S<"Workpaper">>> {
    return this.#send<S<"Workpaper">>("GET", `/v1/workpapers/${encodeURIComponent(workpaperId)}`, undefined, signal);
  }

  /**
   * Build the workpaper from its sources. Deterministic: the same inputs record
   * nothing and return the latest build. `POST /v1/workpapers/{workpaperId}/build`.
   */
  buildWorkpaper(workpaperId: string, body: S<"WorkpaperBuildRequest"> = {}, signal?: AbortSignal): Promise<Result<S<"Workpaper">>> {
    return this.#send<S<"Workpaper">>("POST", `/v1/workpapers/${encodeURIComponent(workpaperId)}/build`, body, signal);
  }

  /** Compare the latest build with what its sources say now. `GET /v1/workpapers/{workpaperId}/source-check`. */
  checkWorkpaperSources(workpaperId: string, signal?: AbortSignal): Promise<Result<S<"WorkpaperSourceCheck">>> {
    return this.#send<S<"WorkpaperSourceCheck">>("GET", `/v1/workpapers/${encodeURIComponent(workpaperId)}/source-check`, undefined, signal);
  }

  /** Freeze, review, approve, or record a rate, adjustment or resolution. `POST /v1/workpapers/{workpaperId}/actions`. */
  actOnWorkpaper(workpaperId: string, body: S<"WorkpaperActionRequest">, signal?: AbortSignal): Promise<Result<S<"Workpaper">>> {
    return this.#send<S<"Workpaper">>("POST", `/v1/workpapers/${encodeURIComponent(workpaperId)}/actions`, body, signal);
  }

  // --- content workbench: vendor crosswalks and rule approvals ---------------
  /** The vendor crosswalk library. Advisory only. `GET /v1/content/crosswalks`. */
  listCrosswalks(params: { vendor?: string; status?: string; limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"CrosswalkList">>> {
    return this.#send<S<"CrosswalkList">>("GET", `/v1/content/crosswalks${query(params)}`, undefined, signal);
  }

  /** Write a crosswalk and its first version, a DRAFT or IN_REVIEW. `POST /v1/content/crosswalks`. */
  createCrosswalk(idempotencyKey: string, body: S<"CrosswalkRequest">, signal?: AbortSignal): Promise<Result<S<"Crosswalk">>> {
    return this.#send<S<"Crosswalk">>("POST", `/v1/content/crosswalks`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One crosswalk with every version. `GET /v1/content/crosswalks/{crosswalkId}`. */
  getCrosswalk(crosswalkId: string, signal?: AbortSignal): Promise<Result<S<"Crosswalk">>> {
    return this.#send<S<"Crosswalk">>("GET", `/v1/content/crosswalks/${encodeURIComponent(crosswalkId)}`, undefined, signal);
  }

  /** Write the next version of a crosswalk. `POST /v1/content/crosswalks/{crosswalkId}/versions`. */
  addCrosswalkVersion(crosswalkId: string, idempotencyKey: string, body: S<"CrosswalkVersionRequest">, signal?: AbortSignal): Promise<Result<S<"Crosswalk">>> {
    return this.#send<S<"Crosswalk">>("POST", `/v1/content/crosswalks/${encodeURIComponent(crosswalkId)}/versions`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Move one crosswalk version, against the revision read. `POST /v1/content/crosswalks/{crosswalkId}/versions/{version}/transitions`. */
  transitionCrosswalkVersion(crosswalkId: string, version: number, body: S<"ContentTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"Crosswalk">>> {
    return this.#send<S<"Crosswalk">>("POST", `/v1/content/crosswalks/${encodeURIComponent(crosswalkId)}/versions/${encodeURIComponent(String(version))}/transitions`, body, signal);
  }

  /** Translate one external code exactly; advisory only. `GET /v1/content/crosswalks/{crosswalkId}/lookup`. */
  lookupCrosswalk(crosswalkId: string, params: { code: string; on?: string; atVersion?: number }, signal?: AbortSignal): Promise<Result<S<"CrosswalkLookup">>> {
    return this.#send<S<"CrosswalkLookup">>("GET", `/v1/content/crosswalks/${encodeURIComponent(crosswalkId)}/lookup${query(params)}`, undefined, signal);
  }

  /** The rule approval queue. `GET /v1/content/rule-changes`. */
  listRuleChanges(params: { status?: string; packId?: string; jurisdiction?: string; limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"RuleChangeList">>> {
    return this.#send<S<"RuleChangeList">>("GET", `/v1/content/rule-changes${query(params)}`, undefined, signal);
  }

  /** Propose a rule change for review. `POST /v1/content/rule-changes`. */
  proposeRuleChange(idempotencyKey: string, body: S<"RuleChangeRequest">, signal?: AbortSignal): Promise<Result<S<"RuleChange">>> {
    return this.#send<S<"RuleChange">>("POST", `/v1/content/rule-changes`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One rule change with its review history. `GET /v1/content/rule-changes/{changeId}`. */
  getRuleChange(changeId: string, signal?: AbortSignal): Promise<Result<S<"RuleChange">>> {
    return this.#send<S<"RuleChange">>("GET", `/v1/content/rule-changes/${encodeURIComponent(changeId)}`, undefined, signal);
  }

  /** Attach test evidence to a PROPOSED change. `POST /v1/content/rule-changes/{changeId}/test-evidence`. */
  recordRuleChangeTestEvidence(changeId: string, body: S<"RuleChangeTestEvidenceRequest">, signal?: AbortSignal): Promise<Result<S<"RuleChange">>> {
    return this.#send<S<"RuleChange">>("POST", `/v1/content/rule-changes/${encodeURIComponent(changeId)}/test-evidence`, body, signal);
  }

  /** Recommend, approve for release, request changes, reject or withdraw. `POST /v1/content/rule-changes/{changeId}/transitions`. */
  transitionRuleChange(changeId: string, body: S<"RuleChangeTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"RuleChange">>> {
    return this.#send<S<"RuleChange">>("POST", `/v1/content/rule-changes/${encodeURIComponent(changeId)}/transitions`, body, signal);
  }

  // --- registrations and exemption evidence (Doc 17) --------------------------
  /** List registrations, newest first, numbers masked. `GET /v1/registrations`. */
  listRegistrations(
    params: { status?: string; scheme?: string; legalEntityId?: string; jurisdiction?: string; flag?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"RegistrationList">>> {
    return this.#send<S<"RegistrationList">>("GET", `/v1/registrations${query(params)}`, undefined, signal);
  }

  /**
   * Record a registration as a DRAFT, or SUBMITTED with `submit: true` —
   * never VERIFIED or ACTIVE. `idempotencyKey` is mandatory; `200` returns the
   * registration this key already recorded. `POST /v1/registrations`.
   */
  createRegistration(idempotencyKey: string, body: S<"RegistrationRequest">, signal?: AbortSignal): Promise<Result<S<"Registration">>> {
    return this.#send<S<"Registration">>("POST", `/v1/registrations`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One registration with its history. `GET /v1/registrations/{registrationId}`. */
  getRegistration(registrationId: string, signal?: AbortSignal): Promise<Result<S<"Registration">>> {
    return this.#send<S<"Registration">>("GET", `/v1/registrations/${encodeURIComponent(registrationId)}`, undefined, signal);
  }

  /** Move a registration, against the version read. `POST /v1/registrations/{registrationId}/transitions`. */
  transitionRegistration(registrationId: string, body: S<"RegistrationTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"Registration">>> {
    return this.#send<S<"Registration">>("POST", `/v1/registrations/${encodeURIComponent(registrationId)}/transitions`, body, signal);
  }

  /** Record an authority check a person made. `POST /v1/registrations/{registrationId}/checks`. */
  recordRegistrationCheck(registrationId: string, body: S<"RegistrationCheckRequest">, signal?: AbortSignal): Promise<Result<S<"Registration">>> {
    return this.#send<S<"Registration">>("POST", `/v1/registrations/${encodeURIComponent(registrationId)}/checks`, body, signal);
  }

  /** Record a supporting document by digest. `POST /v1/registrations/{registrationId}/attachments`. */
  recordRegistrationAttachment(registrationId: string, body: S<"EvidenceDocument">, signal?: AbortSignal): Promise<Result<S<"Registration">>> {
    return this.#send<S<"Registration">>("POST", `/v1/registrations/${encodeURIComponent(registrationId)}/attachments`, body, signal);
  }

  /** List exemption certificates held as evidence. `GET /v1/exemptions`. */
  listExemptionCertificates(
    params: { status?: string; legalEntityId?: string; buyerRef?: string; jurisdiction?: string; flag?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"ExemptionEvidenceList">>> {
    return this.#send<S<"ExemptionEvidenceList">>("GET", `/v1/exemptions${query(params)}`, undefined, signal);
  }

  /**
   * Receive a certificate with its document by digest, as SUBMITTED evidence
   * version 1. `idempotencyKey` is mandatory. `POST /v1/exemptions`.
   */
  receiveExemptionCertificate(idempotencyKey: string, body: S<"ExemptionEvidenceRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One certificate with its evidence history. `GET /v1/exemptions/{certificateId}`. */
  getExemptionCertificate(certificateId: string, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("GET", `/v1/exemptions/${encodeURIComponent(certificateId)}`, undefined, signal);
  }

  /** Replace the document with a corrected version. `POST /v1/exemptions/{certificateId}/versions`. */
  addExemptionCertificateVersion(certificateId: string, body: S<"ExemptionVersionRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions/${encodeURIComponent(certificateId)}/versions`, body, signal);
  }

  /** Record the completeness checklist. `POST /v1/exemptions/{certificateId}/screening`. */
  screenExemptionCertificate(certificateId: string, body: S<"ExemptionScreeningRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions/${encodeURIComponent(certificateId)}/screening`, body, signal);
  }

  /** Recommend approval or rejection (the maker). `POST /v1/exemptions/{certificateId}/recommendation`. */
  recommendExemptionCertificate(certificateId: string, body: S<"ExemptionRecommendationRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions/${encodeURIComponent(certificateId)}/recommendation`, body, signal);
  }

  /** Confirm or return the recommendation (the checker). `POST /v1/exemptions/{certificateId}/decision`. */
  decideExemptionCertificate(certificateId: string, body: S<"ExemptionDecisionRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions/${encodeURIComponent(certificateId)}/decision`, body, signal);
  }

  /** Suspend, reinstate, expire or revoke an approved certificate. `POST /v1/exemptions/{certificateId}/transitions`. */
  transitionExemptionCertificate(certificateId: string, body: S<"ExemptionTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"ExemptionEvidence">>> {
    return this.#send<S<"ExemptionEvidence">>("POST", `/v1/exemptions/${encodeURIComponent(certificateId)}/transitions`, body, signal);
  }

  // --- regulatory change intelligence (Doc 03 WF-05, WF-09; Sidebar WF-02) ---
  /** The regulatory change feed, newest first. `GET /v1/regulatory-changes`. */
  listRegulatoryChanges(
    params: { status?: string; kind?: string; jurisdiction?: string; priority?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"RegulatoryChangeList">>> {
    return this.#send<S<"RegulatoryChangeList">>("GET", `/v1/regulatory-changes${query(params)}`, undefined, signal);
  }

  /**
   * Record a reported change as NEW. A retry under the same key, or the same
   * source edition's change of the same kind, returns the change already
   * recorded. `POST /v1/regulatory-changes`.
   */
  recordRegulatoryChange(idempotencyKey: string, body: S<"RegulatoryChangeRequest">, signal?: AbortSignal): Promise<Result<S<"RegulatoryChange">>> {
    return this.#send<S<"RegulatoryChange">>("POST", `/v1/regulatory-changes`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One change with its history. `GET /v1/regulatory-changes/{changeId}`. */
  getRegulatoryChange(changeId: string, signal?: AbortSignal): Promise<Result<S<"RegulatoryChange">>> {
    return this.#send<S<"RegulatoryChange">>("GET", `/v1/regulatory-changes/${encodeURIComponent(changeId)}`, undefined, signal);
  }

  /** Triage, hold, resume or decide a change. `POST /v1/regulatory-changes/{changeId}/transitions`. */
  transitionRegulatoryChange(changeId: string, body: S<"RegulatoryChangeTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"RegulatoryChange">>> {
    return this.#send<S<"RegulatoryChange">>("POST", `/v1/regulatory-changes/${encodeURIComponent(changeId)}/transitions`, body, signal);
  }

  /** Run the deterministic impact assessment. `POST /v1/regulatory-changes/{changeId}/assessments`. */
  assessRegulatoryChange(changeId: string, signal?: AbortSignal): Promise<Result<S<"ImpactAssessment">>> {
    return this.#send<S<"ImpactAssessment">>("POST", `/v1/regulatory-changes/${encodeURIComponent(changeId)}/assessments`, undefined, signal);
  }

  /** Impact assessments, newest first. `GET /v1/impact-assessments`. */
  listImpactAssessments(
    params: { changeId?: string; minSeverity?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"ImpactAssessmentList">>> {
    return this.#send<S<"ImpactAssessmentList">>("GET", `/v1/impact-assessments${query(params)}`, undefined, signal);
  }

  /** One impact assessment. `GET /v1/impact-assessments/{assessmentId}`. */
  getImpactAssessment(assessmentId: string, signal?: AbortSignal): Promise<Result<S<"ImpactAssessment">>> {
    return this.#send<S<"ImpactAssessment">>("GET", `/v1/impact-assessments/${encodeURIComponent(assessmentId)}`, undefined, signal);
  }

  /** Review recommendations, newest first. `GET /v1/review-recommendations`. */
  listReviewRecommendations(
    params: { status?: string; changeId?: string; origin?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"ReviewRecommendationList">>> {
    return this.#send<S<"ReviewRecommendationList">>("GET", `/v1/review-recommendations${query(params)}`, undefined, signal);
  }

  /** Draft a recommendation on a change's current assessment. `POST /v1/review-recommendations`. */
  draftReviewRecommendation(idempotencyKey: string, body: S<"ReviewRecommendationRequest">, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("POST", `/v1/review-recommendations`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One recommendation with its history. `GET /v1/review-recommendations/{recommendationId}`. */
  getReviewRecommendation(recommendationId: string, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("GET", `/v1/review-recommendations/${encodeURIComponent(recommendationId)}`, undefined, signal);
  }

  /** Revise a draft or a returned recommendation. `POST /v1/review-recommendations/{recommendationId}/revisions`. */
  reviseReviewRecommendation(recommendationId: string, body: S<"ReviewRecommendationRevisionRequest">, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("POST", `/v1/review-recommendations/${encodeURIComponent(recommendationId)}/revisions`, body, signal);
  }

  /** Recommend a draft for independent review. `POST /v1/review-recommendations/{recommendationId}/recommend`. */
  recommendReviewRecommendation(recommendationId: string, body: S<"ReviewRecommendationActRequest">, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("POST", `/v1/review-recommendations/${encodeURIComponent(recommendationId)}/recommend`, body, signal);
  }

  /** Independently review a recommendation. `POST /v1/review-recommendations/{recommendationId}/review`. */
  reviewReviewRecommendation(recommendationId: string, body: S<"ReviewRecommendationReviewRequest">, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("POST", `/v1/review-recommendations/${encodeURIComponent(recommendationId)}/review`, body, signal);
  }

  /** Withdraw an open recommendation. `POST /v1/review-recommendations/{recommendationId}/withdrawal`. */
  withdrawReviewRecommendation(recommendationId: string, body: S<"ReviewRecommendationActRequest">, signal?: AbortSignal): Promise<Result<S<"ReviewRecommendation">>> {
    return this.#send<S<"ReviewRecommendation">>("POST", `/v1/review-recommendations/${encodeURIComponent(recommendationId)}/withdrawal`, body, signal);
  }

  // --- source watch ----------------------------------------------------------
  /** The watched official sources with their states. `GET /v1/watched-sources`. */
  listWatchedSources(signal?: AbortSignal): Promise<Result<S<"WatchedSourceList">>> {
    return this.#send<S<"WatchedSourceList">>("GET", `/v1/watched-sources`, undefined, signal);
  }

  /** A source's checks, newest first. `GET /v1/watched-sources/{sourceId}/checks`. */
  listSourceChecks(sourceId: string, params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"SourceCheckList">>> {
    return this.#send<S<"SourceCheckList">>("GET", `/v1/watched-sources/${encodeURIComponent(sourceId)}/checks${query(params)}`, undefined, signal);
  }

  /**
   * Record what a person found at a source. A `CHECK_FAILED` outcome is a
   * recorded result, not an error, and is never "no change".
   * `POST /v1/watched-sources/{sourceId}/checks`.
   */
  recordSourceCheck(sourceId: string, idempotencyKey: string, body: S<"SourceCheckRequest">, signal?: AbortSignal): Promise<Result<S<"SourceCheckResult">>> {
    return this.#send<S<"SourceCheckResult">>("POST", `/v1/watched-sources/${encodeURIComponent(sourceId)}/checks`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /**
   * Pause a watched source or resume it, with a reason. `expectedVersion` is the
   * source's `pauseVersion`. `POST /v1/watched-sources/{sourceId}/pause`.
   */
  setSourcePause(sourceId: string, body: S<"SourcePauseRequest">, signal?: AbortSignal): Promise<Result<S<"WatchedSource">>> {
    return this.#send<S<"WatchedSource">>("POST", `/v1/watched-sources/${encodeURIComponent(sourceId)}/pause`, body, signal);
  }

  /** The alerts checks raised, newest first. `GET /v1/source-alerts`. */
  listSourceAlerts(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"SourceAlertList">>> {
    return this.#send<S<"SourceAlertList">>("GET", `/v1/source-alerts${query(params)}`, undefined, signal);
  }

  /** One alert with its checks. `GET /v1/source-alerts/{alertId}`. */
  getSourceAlert(alertId: string, signal?: AbortSignal): Promise<Result<S<"SourceAlert">>> {
    return this.#send<S<"SourceAlert">>("GET", `/v1/source-alerts/${encodeURIComponent(alertId)}`, undefined, signal);
  }

  /**
   * Record a regulatory change from an open alert and close the alert: both, or
   * neither. A retry of the same request returns the closed alert.
   * `POST /v1/source-alerts/{alertId}/change`.
   */
  recordSourceAlertChange(alertId: string, idempotencyKey: string, body: S<"SourceAlertChangeRequest">, signal?: AbortSignal): Promise<Result<S<"SourceAlert">>> {
    return this.#send<S<"SourceAlert">>("POST", `/v1/source-alerts/${encodeURIComponent(alertId)}/change`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** Close an open alert with a reason and no change. `POST /v1/source-alerts/{alertId}/dismissal`. */
  dismissSourceAlert(alertId: string, body: S<"SourceAlertDismissalRequest">, signal?: AbortSignal): Promise<Result<S<"SourceAlert">>> {
    return this.#send<S<"SourceAlert">>("POST", `/v1/source-alerts/${encodeURIComponent(alertId)}/dismissal`, body, signal);
  }

  // --- shadow ----------------------------------------------------------------
  /** List comparator profiles. `GET /v1/shadow/comparators`. */
  listComparators(signal?: AbortSignal): Promise<Result<S<"ComparatorList">>> {
    return this.#send<S<"ComparatorList">>("GET", `/v1/shadow/comparators`, undefined, signal);
  }

  /** Record a comparator profile. `POST /v1/shadow/comparators`. */
  createComparator(body: S<"ComparatorRequest">, signal?: AbortSignal): Promise<Result<S<"Comparator">>> {
    return this.#send<S<"Comparator">>("POST", `/v1/shadow/comparators`, body, signal);
  }

  /** List shadow runs, newest first, as summaries. `GET /v1/shadow/runs`. */
  listShadowRuns(params: { limit?: number } = {}, signal?: AbortSignal): Promise<Result<S<"ShadowRunList">>> {
    return this.#send<S<"ShadowRunList">>("GET", `/v1/shadow/runs${query(params)}`, undefined, signal);
  }

  /** Compare a comparator's results with ZoikoTax's decisions. `POST /v1/shadow/runs`. */
  executeShadowRun(body: S<"ShadowRunRequest">, signal?: AbortSignal): Promise<Result<S<"ShadowRun">>> {
    return this.#send<S<"ShadowRun">>("POST", `/v1/shadow/runs`, body, signal);
  }

  /** Get shadow run, with its cases. `GET /v1/shadow/runs/{shadowRunId}`. */
  getShadowRun(shadowRunId: string, signal?: AbortSignal): Promise<Result<S<"ShadowRun">>> {
    return this.#send<S<"ShadowRun">>("GET", `/v1/shadow/runs/${encodeURIComponent(shadowRunId)}`, undefined, signal);
  }

  /** Move a discrepancy's investigation. `POST /v1/shadow/discrepancies/{discrepancyId}/transitions`. */
  moveDiscrepancy(discrepancyId: string, body: S<"DiscrepancyTransitionRequest">, signal?: AbortSignal): Promise<Result<S<"Discrepancy">>> {
    return this.#send<S<"Discrepancy">>("POST", `/v1/shadow/discrepancies/${encodeURIComponent(discrepancyId)}/transitions`, body, signal);
  }

  // --- entitlements, subscriptions and usage (Doc 18) ------------------------
  /** The entitlement register, each grant beside the coverage the cell proves. `GET /v1/entitlements`. */
  listEntitlements(
    params: { status?: string; effective?: string; legalEntityId?: string; country?: string; mode?: string; operation?: string; mismatch?: "true" | "false"; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"EntitlementList">>> {
    return this.#send<S<"EntitlementList">>("GET", `/v1/entitlements${query(params)}`, undefined, signal);
  }

  /**
   * Record a grant as a DRAFT, or IN_REVIEW with `submit: true` — never
   * approved. A retry under the same key returns the grant already recorded.
   * `POST /v1/entitlements`.
   */
  createEntitlement(idempotencyKey: string, body: S<"EntitlementRequest">, signal?: AbortSignal): Promise<Result<S<"Entitlement">>> {
    return this.#send<S<"Entitlement">>("POST", `/v1/entitlements`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One grant, its coverage and its history. `GET /v1/entitlements/{entitlementId}`. */
  getEntitlement(entitlementId: string, signal?: AbortSignal): Promise<Result<S<"Entitlement">>> {
    return this.#send<S<"Entitlement">>("GET", `/v1/entitlements/${encodeURIComponent(entitlementId)}`, undefined, signal);
  }

  /** Submit, approve, reject, withdraw, suspend, resume or revoke a grant. `POST /v1/entitlements/{entitlementId}/actions`. */
  actOnEntitlement(entitlementId: string, body: S<"EntitlementActionRequest">, signal?: AbortSignal): Promise<Result<S<"Entitlement">>> {
    return this.#send<S<"Entitlement">>("POST", `/v1/entitlements/${encodeURIComponent(entitlementId)}/actions`, body, signal);
  }

  /** Plan revisions, the plan in force and the meter definitions. `GET /v1/subscriptions`. */
  listSubscriptionPlans(signal?: AbortSignal): Promise<Result<S<"SubscriptionPlanList">>> {
    return this.#send<S<"SubscriptionPlanList">>("GET", `/v1/subscriptions`, undefined, signal);
  }

  /** Propose a plan revision. `POST /v1/subscriptions`. */
  proposeSubscriptionPlan(idempotencyKey: string, body: S<"SubscriptionPlanRequest">, signal?: AbortSignal): Promise<Result<S<"SubscriptionPlan">>> {
    return this.#send<S<"SubscriptionPlan">>("POST", `/v1/subscriptions`, body, signal, { "Idempotency-Key": idempotencyKey });
  }

  /** One plan revision. `GET /v1/subscriptions/{planId}`. */
  getSubscriptionPlan(planId: string, signal?: AbortSignal): Promise<Result<S<"SubscriptionPlan">>> {
    return this.#send<S<"SubscriptionPlan">>("GET", `/v1/subscriptions/${encodeURIComponent(planId)}`, undefined, signal);
  }

  /** Approve, reject or withdraw a proposed plan revision. `POST /v1/subscriptions/{planId}/actions`. */
  actOnSubscriptionPlan(planId: string, body: S<"SubscriptionPlanActionRequest">, signal?: AbortSignal): Promise<Result<S<"SubscriptionPlan">>> {
    return this.#send<S<"SubscriptionPlan">>("POST", `/v1/subscriptions/${encodeURIComponent(planId)}/actions`, body, signal);
  }

  /** A month's metered usage against the plan in force. `GET /v1/usage`. */
  getUsage(params: { period?: string } = {}, signal?: AbortSignal): Promise<Result<S<"UsageReport">>> {
    return this.#send<S<"UsageReport">>("GET", `/v1/usage${query(params)}`, undefined, signal);
  }

  /** The rows one meter counted in a month. `GET /v1/usage/basis`. */
  getUsageBasis(params: { meter: string; period?: string; limit?: number }, signal?: AbortSignal): Promise<Result<S<"UsageBasis">>> {
    return this.#send<S<"UsageBasis">>("GET", `/v1/usage/basis${query(params)}`, undefined, signal);
  }

  // --- support ---------------------------------------------------------------
  /** The support triage queue, soonest due first. `GET /v1/support/cases`. */
  listSupportCases(
    params: {
      type?: string;
      severity?: string;
      status?: string;
      product?: string;
      legalEntityId?: string;
      fiscalPeriod?: string;
      assignee?: string;
      unassigned?: boolean;
      slaClock?: string;
      statutoryClock?: string;
      limit?: number;
    } = {},
    signal?: AbortSignal,
  ): Promise<Result<S<"SupportCaseList">>> {
    const { unassigned, ...rest } = params;
    const q = { ...rest, unassigned: unassigned === undefined ? undefined : String(unassigned) };
    return this.#send<S<"SupportCaseList">>("GET", `/v1/support/cases${query(q)}`, undefined, signal);
  }

  /** Open a support case. `POST /v1/support/cases`. */
  openSupportCase(body: S<"SupportCaseRequest">, signal?: AbortSignal): Promise<Result<S<"SupportCase">>> {
    return this.#send<S<"SupportCase">>("POST", `/v1/support/cases`, body, signal);
  }

  /** Get a support case, its clocks and its history. `GET /v1/support/cases/{caseId}`. */
  getSupportCase(caseId: string, signal?: AbortSignal): Promise<Result<S<"SupportCase">>> {
    return this.#send<S<"SupportCase">>("GET", `/v1/support/cases/${encodeURIComponent(caseId)}`, undefined, signal);
  }

  /** Take one action on a support case. `POST /v1/support/cases/{caseId}/actions`. */
  actOnSupportCase(caseId: string, body: S<"SupportCaseActionRequest">, signal?: AbortSignal): Promise<Result<S<"SupportCase">>> {
    return this.#send<S<"SupportCase">>("POST", `/v1/support/cases/${encodeURIComponent(caseId)}/actions`, body, signal);
  }

  // --- migration -------------------------------------------------------------
  /** List migration programs. `GET /v1/migrations/programs`. */
  listMigrationPrograms(signal?: AbortSignal): Promise<Result<S<"MigrationProgramList">>> {
    return this.#send<S<"MigrationProgramList">>("GET", `/v1/migrations/programs`, undefined, signal);
  }

  /** Create a migration program. `POST /v1/migrations/programs`. */
  createMigrationProgram(body: S<"MigrationProgramRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationProgram">>> {
    return this.#send<S<"MigrationProgram">>("POST", `/v1/migrations/programs`, body, signal);
  }

  /** Get a program with its evidence and readiness. `GET /v1/migrations/programs/{migrationProgramId}`. */
  getMigrationProgram(migrationProgramId: string, signal?: AbortSignal): Promise<Result<S<"MigrationProgramDetail">>> {
    return this.#send<S<"MigrationProgramDetail">>("GET", `/v1/migrations/programs/${encodeURIComponent(migrationProgramId)}`, undefined, signal);
  }

  /** Register a source snapshot. `POST /v1/migrations/programs/{migrationProgramId}/snapshots`. */
  registerMigrationSnapshot(migrationProgramId: string, body: S<"MigrationSnapshotRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationSnapshot">>> {
    return this.#send<S<"MigrationSnapshot">>("POST", `/v1/migrations/programs/${encodeURIComponent(migrationProgramId)}/snapshots`, body, signal);
  }

  /** Record the next mapping version. `POST /v1/migrations/programs/{migrationProgramId}/mappings`. */
  createMigrationMapping(migrationProgramId: string, body: S<"MigrationMappingRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationMapping">>> {
    return this.#send<S<"MigrationMapping">>("POST", `/v1/migrations/programs/${encodeURIComponent(migrationProgramId)}/mappings`, body, signal);
  }

  /** Convert a snapshot under a mapping. `POST /v1/migrations/programs/{migrationProgramId}/runs`. */
  executeMigrationRun(migrationProgramId: string, body: S<"MigrationRunRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationRun">>> {
    return this.#send<S<"MigrationRun">>("POST", `/v1/migrations/programs/${encodeURIComponent(migrationProgramId)}/runs`, body, signal);
  }

  /** Move the cutover. `POST /v1/migrations/programs/{migrationProgramId}/cutover`. */
  moveMigrationCutover(migrationProgramId: string, body: S<"CutoverRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationProgramDetail">>> {
    return this.#send<S<"MigrationProgramDetail">>("POST", `/v1/migrations/programs/${encodeURIComponent(migrationProgramId)}/cutover`, body, signal);
  }

  /** Get a run with its records. `GET /v1/migrations/runs/{migrationRunId}`. */
  getMigrationRun(migrationRunId: string, signal?: AbortSignal): Promise<Result<S<"MigrationRun">>> {
    return this.#send<S<"MigrationRun">>("GET", `/v1/migrations/runs/${encodeURIComponent(migrationRunId)}`, undefined, signal);
  }

  /** Decide an exception. `POST /v1/migrations/exceptions/{migrationExceptionId}/decision`. */
  decideMigrationException(migrationExceptionId: string, body: S<"ExceptionDecisionRequest">, signal?: AbortSignal): Promise<Result<S<"MigrationException">>> {
    return this.#send<S<"MigrationException">>("POST", `/v1/migrations/exceptions/${encodeURIComponent(migrationExceptionId)}/decision`, body, signal);
  }

  // --- classification --------------------------------------------------------
  /** Propose classification. `POST /v1/classifications:propose`. */
  proposeClassification(body: S<"ClassificationProposalRequest">, signal?: AbortSignal): Promise<Result<S<"ClassificationProposal">>> {
    return this.#send<S<"ClassificationProposal">>("POST", `/v1/classifications:propose`, body, signal);
  }

  /** Record a reviewer's decision on an AI classification proposal. `POST /v1/classifications/decisions`. */
  recordClassificationDecision(body: S<"ClassificationDecisionRequest">, signal?: AbortSignal): Promise<Result<S<"ClassificationDecision">>> {
    return this.#send<S<"ClassificationDecision">>("POST", `/v1/classifications/decisions`, body, signal);
  }

  /** Get the reviewer's decision on one proposal. `GET /v1/classifications/decisions/{proposalId}`. */
  getClassificationDecision(proposalId: string, signal?: AbortSignal): Promise<Result<S<"ClassificationDecision">>> {
    return this.#send<S<"ClassificationDecision">>("GET", `/v1/classifications/decisions/${encodeURIComponent(proposalId)}`, undefined, signal);
  }

  // --- dashboard ----------------------------------------------------------

  /**
   * The Tax Command Center for one legal period, `YYYY-MM`; the current month
   * in UTC when omitted. Read-only aggregates, amounts per currency and never
   * summed across currencies.
   */
  getDashboard(params: { period?: string } = {}, signal?: AbortSignal): Promise<Result<Dashboard>> {
    return this.#send<Dashboard>("GET", `/v1/dashboard${query(params)}`, undefined, signal);
  }

  // --- transport ----------------------------------------------------------

  async #send<T>(
    method: string,
    path: string,
    body: Json,
    signal?: AbortSignal,
    extraHeaders?: Record<string, string>,
  ): Promise<Result<T>> {
    const headers: Record<string, string> = {
      // Problem Details first, because an error is the response whose shape
      // this client most needs to be sure of.
      Accept: "application/problem+json, application/json",
      ...this.#headers,
      ...extraHeaders,
    };
    if (body !== undefined) headers["Content-Type"] = "application/json";

    const controller = this.#timeoutMs === undefined ? undefined : new AbortController();
    const timer =
      controller === undefined
        ? undefined
        : setTimeout(() => controller.abort(new Error(`timed out after ${this.#timeoutMs}ms`)), this.#timeoutMs);
    if (controller && signal) {
      signal.addEventListener("abort", () => controller.abort(signal.reason), { once: true });
    }

    // Called as a plain function, never as `this.#fetch(...)`: a browser's
    // fetch throws "Illegal invocation" when `this` is anything but the
    // window or undefined, and the client is neither. Node's fetch does not
    // care, which is how this once passed every test and failed every call
    // in a browser.
    const fetchImpl = this.#fetch;
    let response: Response;
    try {
      response = await fetchImpl(`${this.#baseUrl}${path}`, {
        method,
        headers,
        body: body === undefined ? null : JSON.stringify(body),
        // The session is an HttpOnly cookie. Without this a browser omits it
        // cross-origin and every call is UNAUTHENTICATED for a reason that
        // looks like a server problem.
        credentials: "include",
        signal: controller?.signal ?? signal ?? null,
      });
    } catch (cause) {
      return { ok: false, error: new ZoikoTaxTransportError(`${method} ${path} did not reach the service`, { cause }) };
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }

    if (response.status === 204 || response.status === 205) {
      return { ok: true, data: undefined as T };
    }

    const text = await response.text().catch(() => "");
    let parsed: unknown;
    try {
      parsed = text === "" ? undefined : JSON.parse(text);
    } catch (cause) {
      return {
        ok: false,
        error: new ZoikoTaxTransportError(
          `${method} ${path} returned ${response.status} with a body that is not JSON`,
          { cause, status: response.status },
        ),
      };
    }

    if (response.ok) {
      return { ok: true, data: parsed as T };
    }

    if (isProblem(parsed)) {
      const retryAfter = Number.parseInt(response.headers.get("Retry-After") ?? "", 10);
      return {
        ok: false,
        error: new ZoikoTaxError(parsed, Number.isNaN(retryAfter) ? undefined : retryAfter),
      };
    }

    // A non-Problem error body is something between the client and the cell: a
    // load balancer, a proxy, a WAF. Reporting it as a ZoikoTaxError would
    // attribute it to the service and give it a reason code nobody registered.
    return {
      ok: false,
      error: new ZoikoTaxTransportError(
        `${method} ${path} returned ${response.status} without a Problem Details body; ` +
          `something between this client and the cell answered`,
        { status: response.status },
      ),
    };
  }
}

/**
 * Narrow an unknown body to a Problem.
 *
 * It checks the two fields a caller acts on rather than validating the whole
 * document. A stricter check would reject a Problem carrying an extension this
 * SDK release predates, and ADR-0010 §2.6 makes additions the normal case.
 */
function isProblem(value: unknown): value is Problem {
  if (typeof value !== "object" || value === null) return false;
  const p = value as Record<string, unknown>;
  return typeof p["ztx_reason_code"] === "string" && typeof p["status"] === "number";
}

function query(params: Record<string, string | number | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined) search.set(key, String(value));
  }
  const rendered = search.toString();
  return rendered === "" ? "" : `?${rendered}`;
}

/**
 * Unwrap a result, throwing on failure.
 *
 * For callers that prefer exceptions, and for tests. It is a free function
 * rather than a client option, so that the client has one behaviour and the
 * choice is visible at the call site.
 *
 * @example
 * const capabilities = unwrap(await client.getCapabilities());
 */
export function unwrap<T>(result: Result<T>): T {
  if (result.ok) return result.data;
  throw result.error;
}
