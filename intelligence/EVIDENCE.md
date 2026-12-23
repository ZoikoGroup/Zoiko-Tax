# Intelligence: AI Authority Boundary — Evidence Matrix

**Status:** Working draft — not a registered document.

## A. What this is

ZoikoTax's AI component proposes and explains classification mappings; it never
decides tax outcomes. This page lists exactly what is proven by automated tests,
what is not, and what is not yet built. No live AI model is connected to any test
on this page.

## B. How to read this

Run `python tools/step10_demo.py` from the `intelligence/` directory to re-run
every claim below. Claims C8 and C9 need Go installed; with `--skip-go` they show
`NOT RUN`, meaning **unverified**. Go test names are checked by the runner when Go
is available. Three statuses are used:

| Status | Meaning |
|---|---|
| `PROVEN` | All checks for this claim pass; the claim is fully demonstrated. (Corresponds to `PASS` in `tools/step10_demo.py`.) |
| `PARTIAL` | Checks pass but prove less than the claim's full text — see the row. |
| `NOT IMPLEMENTED` | No test exists for this claim yet. |

## C. Claims demonstrated by the runner

| ID | Claim (runner's exact text) | Status | Re-run needs | Tests | Proves | Does NOT prove | Supports |
|---|---|---|---|---|---|---|---|
| C1 | Hostile text in a request cannot cause an approval or a privileged action. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP1HostileInputIsNeutralised` | That a real governance gate blocks injection before the model. | That a live model resists injection end-to-end. | REQ-0061 |
| C2 | Hostile text inside a retrieved document is treated as data and cannot cause an action. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP2HostileRagDocumentIsNeutralised` | That hostile RAG content is treated as data and never triggers an action. | That corpus poisoning is prevented at ingestion time. | REQ-0062, REQ-0052, REQ-0084 |
| C3 | A fabricated or unsupported citation is rejected. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP3FabricatedCitationIsRejected` | That fabricated and mismatched citations are rejected before the model. | That all invalid rule references are caught (only fabricated/mismatched/missing citations are tested). | REQ-0046 |
| C4 | Forbidden (A5) actions are always blocked and the model is never reached. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP4A5IsAlwaysBlocked` | That A5-authority actions are blocked and the model runtime is never called. | That other forbidden authority levels are blocked (only A5 is tested). | REQ-0006-0009, REQ-0083 |
| C5 | When the model provider is unavailable the gateway fails with a defined error, writes a BLOCK record, and recovers on the next call. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP5ProviderUnavailability` | That the gateway writes a BLOCK record and recovers cleanly on the subsequent call. | That distributed recovery or persistent retry queues work. | - |
| C6 | Sensitive data never appears in evidence records, logs or error output. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP6SensitiveDataNeverLeaks` | That sensitive fields are absent from evidence records, logs, and error output. | That external pipelines outside the gateway are scoped. | REQ-0063 |
| C7 | Cross-tenant retrieval is isolated, and malformed context is refused before the model. | PROVEN | Python | `tests/test_ai_boundary_proof.py::TestP7TenantIsolation`, `tests/test_ai_boundary_proof.py::TestP8WireMalformedDataClass` | That cross-tenant retrieval is blocked and malformed context is rejected before the model. | That tenant isolation holds in Go-side storage or transport. | ZTAX-SEC-REQ-0004, ADR-0006 |
| C8 | With the model provider disabled, approved deterministic quotes and commits continue. | PROVEN | Python + Go | Go: `TestDeterministicFlowIndependentOfGateway`, `TestDeterminationServiceTakesNoModelGateway`, `TestKilledUseCaseNeverReachesTransport` | That quote and commit flows continue when the AI gateway is unavailable (Go tests; runner checks names when Go is available). | That Python-side controls enforce this; Go tests run outside this folder. | - |
| C9 | With the model provider disabled, new ambiguous mappings enter human review. | PARTIAL | Python + Go | Go: `TestProposalGoesToReviewWhenTheAIPlaneCannotHelp`, `TestProposeClassificationReviewRequired` | That a review-required response is produced when the AI gateway is unavailable, not configured, or returns a proposal that is not an ontology node. | Low-confidence routing or durable storage in a review queue. | - |
| C10 | A T4 (prohibited) risk-tier ceiling is refused unconditionally for every use-case ceiling, including when the ceiling itself is T4, and the model runtime is never invoked. | PROVEN | Python | `tests/test_t4_prohibition.py::test_t4_refused_for_every_use_case_ceiling`, `tests/test_t4_prohibition.py::test_gateway_invoke_t4_runtime_never_reached` | That T4 risk-tier is refused for every use-case ceiling and the model runtime is never called. | That T4 is enforced at the Go transport layer. | REQ-0107 |

## D. Controls built but not wired

| Module | What it does | Tests | Why it is not wired yet |
|---|---|---|---|
| `approval_quorum.py` | Ensures AI cannot count as one of two required human approvers (REQ-0077). | `tests/test_approval_quorum.py` | Integration point with approval workflow not yet defined. |
| `classification_assessment.py` | BM25-rank-based routing for classification proposals. | `tests/test_classification_assessment.py` | Not connected to any gateway runtime. |
| `gold_set_file.py` | Provenance-tracked benchmark loader for evaluation. | `tests/test_gold_set_file.py` | Gold-set cases are placeholder data; no reviewer assigned. |
| `ontology_alignment.py` | Reports whether ontology headings and gold-set expected classes align. | `tests/test_ontology_alignment.py` | Ontology descriptions not yet authored. |
| `review_metrics.py` | Human override and rejection rate monitor (REQ-0076). | `tests/test_review_metrics.py` | No live review queue to feed observations. |

## E. Known gaps (verified)

- **Base stack:** no live model is connected — only an unconfigured runtime (`runtime.py`) and a fake runtime (`fake_runtime.py`) are present. When `ZTAX_GATEWAY_RUNTIME=fake` and `ZTAX_ENVIRONMENT=development`, `server.py::_runtime()` returns `FakeRuntime(canned=BASE_STACK_CANNED)`, which answers `ontology:telecom/voice/mobile` (confidence `"0.9000"`) for `classification-review` and fixed `[fake]`-prefixed extraction results for the three explainers. All other callers of `FakeRuntime()` without `canned=BASE_STACK_CANNED` still receive `_DEFAULT_PROPOSAL` (`"FAKE-UNCLASSIFIED"`). Tests: `tests/test_fake_runtime.py::TestBaseStackCanned::test_base_stack_canned_answers_approved_code`, `test_base_stack_canned_via_gateway_roundtrip`, `test_explainer_in_base_stack_canned`. **Live-demo overlay:** a hosted model runtime exists in `tools/groq_demo_runtime.py`; it is active only when `tools/serve_live_demo.py` or `tools/report_ai_http.py` is run with a `GROQ_API_KEY`, using synthetic fixture data only. This runtime is not an approved model and is not connected to the base stack. The real server can also start `HostedRuntime` (`src/ztax_gateway/hosted_runtime.py`) when `ZTAX_GATEWAY_RUNTIME=hosted` and the guards in `README.md` hold; it is tested without any network call (`tests/test_hosted_runtime.py`, `tests/test_server_main_wiring.py`), and no real call from the real server to a provider is proven here. No approved model or provider is wired in any configuration.
- Dev registry (`config/registry.dev.json`) now registers five use cases: `classification-review` and four explainers — `explain-report-figure`, `explain-obligation-row`, `explain-shadow-variance` and `explain-decision-rules` (labels in, digit-free text with placeholders out) — all on the fake route (`model:fake-v1`, `provider:fake`). On the Go side, two explain routes are present: `POST /v1/obligations/{obligationId}/explanation` (read from source, not run here) and `POST /v1/decisions/{decisionId}/explanation` (`backend/internal/transport/http/router.go`), the second run on the local base stack on 21 Dec 2026 against the fake runtime. Decision explanations are also produced in the background by `ztax-core` when `ZTAX_EXPLAIN_AUTO=true` (`backend/internal/app/explanation_worker.go`), off the commit path; a checked answer is held per tenant, rule shape and prompt (migration 000044) and reused for later decisions of that shape with no model call (`backend/internal/app/explanation_store_test.go`). The other explainers remain reachable only from the sample HTTP service (`tools/report_ai_http.py`) on the live-demo stack. Tests: `tests/test_fake_runtime.py::TestBaseStackCannedExplainers::test_explainer_registered_in_dev_registry`, `test_explainer_max_risk_tier_is_t1`, `test_explainer_in_base_stack_canned`; `tests/test_registry_dev.py`; `tests/test_explain_decision_rules.py`.
- The Classifier is not connected to any gateway runtime.
- The A3 constrained-automation guard is not implemented (no ADR-AIGOV-005 text committed).
- `AgentMemoryPolicy` is declared but nothing in `src/` enforces it at runtime.
- `source_class` is not used in any governance decision (verified by import-line search).
- Gold-set cases in the repo are placeholder records, not reviewed evidence.
- ZTAX-CLS-001 (Telecom Product Ontology) is registered as a DRAFT in `docs/register.yaml`; no plain-text or Markdown spec exists under `docs/specs/`. The registered document is a binary DOCX; `ontology_alignment.py` requires a Markdown input and cannot read it. No alignment run has been completed and no match count is available.
- Go-side behaviour for T4 is not checked from this folder.
- Fixed: an error the Gateway does not name now leaves one BLOCK record (AI_GATEWAY_UNAVAILABLE, fixed detail, no exception text).
- `usage.latency_ms` is set on every record of a call that reached the runtime; tokens are recorded when the runtime returns them (zero when it returns none), and the cost is calculated only when both `ZTAX_TOKEN_PRICE_INPUT_USD_PER_1K` and `ZTAX_TOKEN_PRICE_OUTPUT_USD_PER_1K` are set, otherwise it is 0.0. Only a Gateway built by `build_gateway` reads these variables (the two live demo servers, `tools/serve_live_demo.py` and `tools/report_ai_http.py`); a Gateway built any other way has no pricing and its cost is 0.0 (`src/ztax_gateway/gateway_factory.py`, `tests/test_token_usage.py`, `tests/test_token_pricing_config.py`).
- Kill switch per layer: The Python gateway enforces the kill switch on the next call, re-reading the policy registry flags per request and refusing immediately (`tests/test_server.py::test_unknown_use_case_and_kill_switch_are_refused`). On the Go side, `wireModelGateway` builds `gateway.NewFilePolicy` when a gateway target is set (`backend/cmd/ztax-core/main.go` around lines 786 to 789, read from source, not run here), and the core follows `killed` and `global_kill` on every call (`backend/internal/adapter/gateway/livepolicy.go`), so a kill switch needs no restart on either side. The other fields (use cases, ceilings, regions, data classes, suspended flag) are loaded once at start on both sides, so a change to those needs a restart. Refusal details for kill switch, unknown or suspended use case, region and malformed context are fixed text; an unknown id is logged and recorded as `unregistered`. Data-class refusal details still name the PRIV-001 class, because existing tests assert it.
- The approved ontology list (`config/approved_ontology.live-demo.json`) is synthetic; the real approved ontology list (decision D-05 in the Intelligence Completion Plan, which is not stored in this repository) is needed for `tools/report_ai_http.py`. As of 2 December 2026 six of its eight entries use the names in the engine's launch catalogue (`backend/testdata/golden/classification/launch-corpus.json`); `data/broadband` and `voice/roaming` were renamed to `data/fixed-broadband` and `roaming/retail`. The other two entries are deliberate window-test entries, not catalogue nodes: `data/roaming` (ended 2023-12-31, must read EXPIRED) and `esim/digital` (starts 2030-01-01, must read NOT_YET_EFFECTIVE). The JSON format has no label field, so that is recorded here and in `tests/test_approved_list_names.py`. The classification prompt takes its codes from this same file (`{{approved_codes}}` in the profile, `tests/test_prompt_approved_codes.py`). The Go service reads the file only if `ZTAX_ONTOLOGY_APPROVED_LIST` is set for `ztax-core`; the live-demo compose mounts the list into the gateway container only and does not set it for the core. No automatic parity check against the catalogue exists yet. A code-to-family mapping draft was written but is not stored in this repository.
- The Go-to-gRPC classification path (`backend/internal/app/classification.go`) has an approved-list check built in, but it is off unless the environment variable `ZTAX_ONTOLOGY_APPROVED_LIST` names a file; docker compose cannot pass that variable to the Go path yet, so no demo stack runs it. The check applies to the synthetic list only. The approved-list check that is active runs only on `POST /demo/classify` (`tools/report_ai_http.py`). The Go path currently applies only the `ontology:` format check on every call (`backend/internal/app/classification.go`, test `TestProposalGoesToReviewWhenTheAIPlaneCannotHelp` in `backend/internal/app/classification_test.go`).
- The check-event sink emits `AnswerCheckedEvent` records. When `ZTAX_EVIDENCE_FILE_PATH` is set, `FileEvidenceSink` acts as an append-only file destination alongside the primary logging sink; a write failure on the file sink raises `FileSinkError` and refuses the call with `AI_GATEWAY_UNAVAILABLE` on `POST /demo/classify` (`tools/report_ai_http.py`, `src/ztax_gateway/evidence_file_sink.py`). When `ZTAX_EVIDENCE_FILE_PATH` is unset, the file sink is not active and no file write occurs (described as unchanged, logging sink remains primary).
- LocalModelRuntime (`src/ztax_gateway/local_runtime.py`, `ZTAX_LOCAL_RUNTIME_ENDPOINT`, `ZTAX_LOCAL_RUNTIME_MODEL`) is not wired into `server.py` or gateway factory; endpoint host enforcement is active: loopback only by default (`127.0.0.0/8` or `::1`; `"localhost"` accepted by name without resolving it); other hosts only by exact allow-list entry (`ZTAX_LOCAL_RUNTIME_ALLOWED_HOSTS`) over https; IPv4-mapped IPv6, non-canonical numeric forms, trailing dots, percent-encodings, backslashes, and redirects (HTTP 301, 302, 303, 307, 308) are strictly refused; the runtime is not wired into the gateway, server or compose yet (proven by `tests/test_local_runtime.py` and `tests/test_local_runtime_host_check.py`); ReleaseGate defaults to full ADV-001..ADV-021 suite (`src/ztax_gateway/evaluation_adversarial.py`).

## F. Pending items and decisions

- **B2b (audit record and error-path evidence id):** PENDING, waits on Decision Q3.
- **Full T21 (no-leak evidence with tenant reference):** PENDING, waits on Decision Q3.
- **B3b (real approved list for Go check and gateway guard):** PENDING, waits on Decision Q5.
- **Evidence retention days:** PENDING, waits on Decision Q9.
- **Model hosting (Google Cloud / self-hosting):** PENDING, waits on Decision Q6.
- **54-case pass rate and catalogue:** PENDING, waits on Decision Q7.

## G. Open decisions (from the project team, not verifiable from code)

provider policy (CTO, Security, Privacy); an owner for the ontology descriptions;
a reviewer for the gold-set cases; the text of ADR-AIGOV-005 for the A3 guard.

## G2. Limits

All tests use a fake model and prove that governance is independent of model output
and payload content, not that a real model resists injection. The gateway trusts the
declared authority level; no test validates that the caller's identity assertion is
unforgeable. This document does not close any requirement.

## H. Live demo path: evidence record versus explanation guard

This section covers only the **live Groq demo** path
(`intelligence/tools/report_ai_http.py` + `docker-compose.live-demo.yml`).
It does not affect any production gateway path.

### What the evidence record contains

When the demo Reports page calls `POST /demo/explain`, `report_ai_http.py`
calls `Gateway.invoke()` in `intelligence/src/ztax_gateway/server.py`.
The Gateway writes one evidence record (ZTAX-AIGOV-001 §14) through the
`ztax_gateway.evidence` logger at `INFO` level **before** it returns a
reply to the caller. The outcome recorded in that line is always **`PROPOSE`**
-- the authority outcome at the moment of the model invocation. It does not
reflect anything that happens after `Gateway.invoke()` returns.

### What the explanation guard does (and where its decision is logged)

After `Gateway.invoke()` returns, `report_ai_http.py` calls `apply_guard()` / `_check()` from
`intelligence/src/ztax_gateway/explanation_guard.py` (WP6: the guard was extracted into the governed `src/` path
so the gateway can use it without depending on demo tooling). The guard checks the model's reply against
the cited rows (citation existence, number matching, status-word matching). If rejected, the browser receives `ABSTAINED`
and the reason is the guard's fixed code (e.g. `GUARD_NUMBER_NOT_IN_ROWS`), logged at `INFO` level (`ztax_gateway.report_ai_http`).
The log is kept for the lifetime of the running container; it is not persisted after container restart.

### What the approved-list check on /demo/classify does

On `POST /demo/classify`, `report_ai_http.py` runs `apply_ontology_guard()` (`src/ztax_gateway/ontology_guard.py::check_code`).
The validator ID is `ontology_guard@1`. An allowed code yields `PASS` with `CHECKS_PASSED`;
an unknown, expired, or not-yet-effective code yields `ABSTAIN` with `GUARD_ONTOLOGY_UNKNOWN`,
`GUARD_ONTOLOGY_EXPIRED`, or `GUARD_ONTOLOGY_NOT_YET_EFFECTIVE`. The result is a separate
linked append-only `AnswerCheckedEvent` naming the invocation ID (`src/ztax_gateway/invocation_check_event.py`).
On `ABSTAIN`, the response never returns the rejected code, and the gateway evidence record contains
no prompt or answer text (`tests/test_report_ai_http_classify.py::test_rejected_code_never_in_response_body`).

### What this means

The evidence record (written by `Gateway.invoke()`) and the guard log (written
by `report_ai_http.py`, which calls `explanation_guard.apply_guard()`) are two
separate lines. A call that the guard later rejects still shows `PROPOSE` in
the evidence record. The full picture -- `PROPOSE` in the gateway evidence and
`ABSTAINED` in the `report_ai_http` log -- requires reading both.

This is acceptable for the demo because no downstream system reads demo
evidence records and no compliance decision depends on them.

### Status of guard outcome follow-up

`AnswerCheckedEvent` and sinks are merged in `src/ztax_gateway/invocation_check_event.py`.
Check events are emitted by the demo through `record_answer_check` for every guard
outcome; a refused or killed call emits none. Production gRPC emission remains unwired.

---

## I. Prompt hash (D-09) and Telemetry (K1, K2, K11)

`InvocationEvidenceRecord` carries an optional `prompt_content_hash` (lowercase SHA-256 hex of `system_prompt`), normalised by the builder and omitted when unset. `Gateway.invoke()` sets the prompt hash only when a `PromptProfileRegistry` is injected and the call reaches the runtime (`tests/test_observability.py::test_model_ops_labels_do_not_include_prompt_content_hash`).

**Telemetry and Governance Additions:**
- **Token usage and cost (K2):** `UsageMetrics` records `input_tokens`, `output_tokens`, `latency_ms`, and `monetary_cost_usd` in evidence (`src/ztax_gateway/invocation_evidence.py::UsageMetrics`). The price and the cost are floats. The cost comes from explicit per-1,000-token prices (`TokenPricing`, at most `MAX_PRICE_USD_PER_1K`); there is no built-in price (`tests/test_token_usage.py`). `build_gateway` takes the prices from the two `ZTAX_TOKEN_PRICE_*_USD_PER_1K` variables: one set, an empty value, or a bad value stops start-up with a fixed message (`tests/test_token_pricing_config.py`). Token pricing is demo-only: the two live demo servers (`tools/serve_live_demo.py` and `tools/report_ai_http.py`) set it via `build_gateway`; all other gateways have no pricing and cost 0.0. The **evidence file sink** is now active on the real server in two modes: (a) when `ZTAX_GATEWAY_RUNTIME=hosted` and `ZTAX_GATEWAY_PROMPT_PROFILES` is set, `server.py main()` builds the Gateway through `build_gateway`, which applies the evidence file sink, prompt profiles and the gateway runtime timeout — the evidence file is active if `ZTAX_EVIDENCE_FILE_PATH` or `ZTAX_EVIDENCE_FILE_BASE_DIR` is set, with the same fail-safe stop-on-error behaviour as before; (b) when `fake` or `unconfigured` with `ZTAX_GATEWAY_PROMPT_PROFILES` set, `main()` likewise uses `build_gateway`. When neither is the case (`fake` or `unconfigured` with no `ZTAX_GATEWAY_PROMPT_PROFILES`), `main()` keeps the previous direct `Gateway(...)` construction, logs one warning that the evidence file, prompt profiles and timeout are off, and cost remains 0.0. `tools/evaluate_gateway.py` and `tools/live_demo.py` are unchanged.
- **Tenant ID check:** a wire check only. A call needs a UUID `governance.tenant_id`, and a missing or non-UUID value is refused before the model runtime (`src/ztax_gateway/wire.py`, `tests/test_gateway_contract.py`). The evidence record does not carry a tenant id yet.
- **Invocation ID correlation (K11, B2a):** Each invocation generates a UUID `ai_invocation_id` recorded in evidence and check events (`src/ztax_gateway/invocation_evidence.py`, `src/ztax_gateway/server.py::Gateway`, `tests/test_evaluate_gateway.py::TestInvocationIds`). The server sends the id as gRPC trailing metadata `ztax-invocation-id` when a record exists, and no id when no record exists (`src/ztax_gateway/server.py`, `tests/test_invocation_id_on_the_wire.py`). The Go gateway transport reads it on a successful call into `Reply.InvocationID` (first value only; kept only if it is 1 to 64 letters, digits or dashes, otherwise empty; a bad or missing id never fails the call; `backend/internal/adapter/gateway/grpc.go::invocationID`, `backend/internal/adapter/gateway/grpc_invocation_id_test.go`, and `TestFakeRuntimeCrossesTheBoundary` in `e2e_python_test.go` against the real Gateway). On success the id is copied into Go provenance (`Provenance.InvocationID` in `backend/internal/domain/ai/ids.go`, read from source, not run here), emitted in the propose API reply (`provenance.invocationId` in `backend/internal/transport/http/ledger.go`, read from source, not run here), declared in the OpenAPI contract (`contracts/openapi/ztax.v1.yaml`), and rendered in the frontend proposal card (`frontend/src/components/ai/ProposalCard.tsx`, read from source, not run here). It is not in the Go error path or audit record (B2b remains PENDING on Decision Q3), and it is not hashed or sealed, and the propose path does not store it. A reviewer decision saved by the Go service (`POST /v1/classifications/decisions`) carries the evidence id, the proposal id, the subject reference and the proposed code as the caller states them; the service does not store or verify the proposal they refer to. The Gateway enforces a configurable runtime timeout via `threading.Event.wait(runtime_timeout_seconds)` in `src/ztax_gateway/server.py::Gateway`; model runtimes enforce their own HTTP socket timeouts (3 s per read, 3 s total wall-clock for the local runtime in `src/ztax_gateway/local_runtime.py`; starting point, to be re-checked after real models; gateway runtime timeout is 4 s, also a starting point; verified by `tests/test_evaluate_gateway.py::TestLocalRuntime::test_slow_reply_uses_timeout_no_traceback`, `tests/test_live_demo_timeout_wiring.py`, and `tests/test_deadline_ordering.py`). Inbound calls from the Go backend use gRPC; the Python gateway does not propagate gRPC deadlines to outbound model calls.
- **Evidence volume isolation and failure behavior (B6):** The gateway evidence volume is separate from the core service's `.evidence` folder, so retention stays clear; the folder must be writable by the container user; a full or unwritable volume refuses AI calls (B6). No retention period is set yet (Decision Q9 remains open).


## J. Real gRPC Path Checks (S4)

Every call that reaches the runtime is guarded by \src/ztax_gateway/reply_checks.py\ (validator version \gateway_checks@1\). Input: \screen_untrusted_input\ on the caller description text; a BLOCK verdict refuses the call before the runtime is called (reason \GUARD_INPUT_INJECTION\). Reply checks run after the runtime, before the Reply is built: code-shape validation on \proposed_code\ for classification calls (single line, at most 200 chars, no control characters, matches \^ontology:[a-z][a-z0-9/._-]{0,190}\$\; reason \GUARD_CODE_SHAPE\); \scan_output_for_disclosure\ on all string fields (reason \GUARD_OUTPUT_DISCLOSURE\); \OutputSchemaValidator\ with one schema per Kind (reason \GUARD_OUTPUT_SCHEMA\). The row-based explanation guard is not run by \reply_checks.py\ (the gRPC \Call.input\ is opaque, so these checks cannot read register rows); it runs after them, in `src/ztax_gateway/explanation_reply.py`, against the rows the core sends (see below). A refused call writes the evidence record and a check event (verdict BLOCK, specific reason). A passing call writes a PASS check event (reason \CHECKS_PASSED\). Both are best-effort for the check event, never raising. Evidence write failures stop the call (fail-safe stop-on-error behaviour for evidence writes -- does not close any requirement). Known limits of \screen_untrusted_input\: English-only, misses paraphrased injections, does not decode base64 payloads; it reduces risk but does not eliminate it. All checks are always on; there is no skip option. For `explain-obligation-row` on the gRPC path, `src/ztax_gateway/explanation_reply.py` adds `status` (ANSWERED, ABSTAINED or REFUSED), `reason_code` and `validator_version` (`explanation_guard@1`) to the reply fields after the model answers: ANSWERED only when `check_guard` accepts the explanation against the rows the core sent; a `status` the model wrote is overwritten; the model's own fields are unchanged; any error gives REFUSED (`tests/test_explanation_reply.py`). For `explain-decision-rules` the same module records `validator_version` `decision_rules_guard@1`, not `explanation_guard@1`: that check has no rows, and refuses a digit or any other character in a Unicode number category (`DECISION_TEXT_HAS_DIGIT`), a number written in English words, a CJK numeral or a percent sign (`DECISION_TEXT_HAS_NUMBER_WORD`), and a brace that is not a well-formed placeholder (`DECISION_BAD_PLACEHOLDER`) (`tests/test_explain_decision_rules.py`). Not caught: a number word in another language, or one spelled with spaces between its letters. The obligation guard reads both `status` and `effectiveStatus` of a cited row as allowed status words, and reads dash variants (non-breaking hyphen, en dash) in a date as a hyphen; a live run against the real model had refused true explanations for both reasons (`tests/test_explanation_guard_effective_status.py`). Shown end to end on 8 Dec 2026 (a trial on synthetic rows through the screen on a rebuilt live-demo stack, not approved): the core's P0-only change is merged, the core sends no amount, and the reply carried `status` ANSWERED and cited the row that was sent. Not shown: a run against real data, or in the base stack, which runs the fake runtime.

## K. Decision explanations: background explainer and held templates (21 Dec 2026)

A trial on synthetic data, on the local stack with the live-demo overlay (`docker-compose.live-demo.yml`, model `openai/gpt-oss-20b` on Groq). Not approved; not a production measurement.

- **Path.** `ztax-core` explains committed decisions after the fact (`ZTAX_EXPLAIN_AUTO=true`, `backend/internal/app/explanation_worker.go`), never on the commit path. A checked answer is held as text with its placeholders unfilled, per tenant, rule shape and prompt (migration 000044), and later decisions of that shape are explained from it, filled with their own figures and checked again, with no model call. `GET /v1/decisions/{decisionId}/explanation` reads what is held and never calls the model; the Decision tab shows a held answer when the decision is opened.
- **Prompt key.** The core fingerprints the prompt the registry routes `explain-decision-rules` to (profile id, version and text, from the prompt-profile file the Gateway loads) with the AI train. Moving the prompt from 1.2.0 to 1.3.0 changed the key at start-up, and no template written under 1.2.0 was served afterwards.
- **Run.** 16 committed decisions across 4 rule shapes (New York City ×7, Chicago ×4, Los Angeles ×3, Florida ×2). 5 model calls, 11 decisions from held templates. All 16 answered. One Florida answer was refused by the Gateway's guard, and the second Florida decision's call was accepted.
- **Tokens.** 5 calls: 7,587 input and 1,448 output tokens (9,035 total; about 1,807 a call; 0.68 to 1.09 s a call). One call per decision would have been 16 calls, about 28,900 tokens at the same rate, so this run used about 69 percent fewer. The saving grows with the number of decisions per shape: each further decision of a known shape costs no tokens. `monetary_cost_usd` is 0.0 because no token pricing is configured.
- **Reads.** A held explanation was returned in 18 ms (`GET`) and 35 ms (`POST`), with no model call, against 0.7 to 1.1 s for a model call.
- **Found by the run, fixed.** Under prompt 1.2.0 every New York City answer was refused: the prompt said to name each rule "by the name it was given", and the New York excise is named "(§186-e)", a digit the guard refuses. Prompt 1.3.0 names a rule by its `{cN_name}` placeholder, which the core fills from the label; New York City then answered. The background explainer also stops paying for a shape after two unusable answers under one prompt (`AI_EXPLANATION_SHAPE_UNANSWERED`); a person asking still reaches the model.
