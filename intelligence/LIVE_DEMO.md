# Live Groq demo -- DEMO ONLY

A temporary way to show a real, pinned Groq-hosted model sitting behind the
existing governed Gateway, with nothing else about the stack changed.
**Never for production. Synthetic data only. Not part of CI.**

## 1. Add two lines to your local `.env`

`.env` is already gitignored, so the key is not committed. The overlay then
passes the key into the `ztax-model-gateway` container as a plain environment
variable, read from your local `.env`. That is a **demo-only deviation from
ADR-0017**, not something it permits. Add:

```
GROQ_API_KEY=your-own-groq-api-key
GROQ_MODEL=llama-3.1-8b-instant
```

`GROQ_MODEL` must name one exact, pinned model -- not `latest`, `default`,
`stable` or `preview`; `groq_demo_runtime.py` refuses those before making any
call.

## 2. Start the demo stack

From the repo root, with the base stack already configured per the main
[`docker-compose.yml`](../docker-compose.yml) instructions (`.env` copied
from `.env.example` and filled in):

```bash
docker compose -f docker-compose.yml -f docker-compose.live-demo.yml up --build -d
```

This changes only the `ztax-model-gateway` service: it now runs
[`intelligence/tools/serve_live_demo.py`](tools/serve_live_demo.py) instead
of the fake runtime, calling out to Groq for real. `ztax-core` and `ztax-web`
are unchanged and need no edits -- their existing wiring already points at
`ztax-model-gateway:8443` insecurely in development.

## 3. Open the frontend

```
open http://localhost:13000     # set WEB_PORT=13000 in .env (the base default is 3000)
```

Sign in, open **Intelligence**, and submit a subject reference and
description (catalog text only -- never customer data; the description goes
to the Model Gateway and, this time, on to Groq).

### What to expect

- **A proposal**: if the model's reply passes the output check, the page
  says "The AI suggested a code" and shows the proposed code, a confidence
  line that reads "Not calibrated", the provenance table (use
  case, model profile, provider profile, prompt profile, AI train) and
  "took N seconds". On the base stack (fake runtime with `BASE_STACK_CANNED`),
  it answers the synthetic approved code `ontology:telecom/voice/mobile`
  (`server.py::_runtime()`, `tests/test_fake_runtime.py::TestBaseStackCanned`)
  and shows the badge "Test runtime: not a real AI answer" (`frontend/src/pages/intelligence/viewOfProposal.ts`);
  with this Groq overlay it does not.
  On this
  main Intelligence page (the Go-to-gRPC path), the output check is
  **format-only**: the code must start with `ontology:` and name something
  after it. The Go path has an approved-list check built in
  `backend/internal/app/classification.go`, but that check is **off** unless the
  environment variable `ZTAX_ONTOLOGY_APPROVED_LIST` names a file; no demo stack
  sets that variable on the Go path, so no stack runs it. The check applies to the
  synthetic list only. The screen note "whether that code is a real ontology node
  is not verified here" remains accurate for all current demo stacks. For the
  approved-list check that is active on the HTTP demo route, see
  [Section 6](#6-optional-classification-with-the-approved-list-check-democlassify)
  below (`POST /demo/classify`). Source: `backend/internal/app/classification.go`,
  `backend/internal/app/classification_test.go`.
- **A review-required result**: unlike the base stack fake runtime (which
  returns the approved synthetic code `ontology:telecom/voice/mobile`), a real,
  unconstrained model's free-text answer can fail even that format check. The
  page then ends in the headline "Set aside for a person to review", with the
  sentence "The AI did not give a usable suggestion for this item. Classify it
  by hand. Deterministic processing is unaffected. Nothing was changed." and
  "took N seconds". No code and no reason code is shown. This is the governed
  boundary working as designed (`backend/internal/app/classification.go`), not
  a bug in the demo. (The reason, `AI_PROPOSAL_NOT_AN_ONTOLOGY_NODE`, is in
  the API response only, not on the screen.)
- A provider failure, a timeout, or a malformed reply ends the page in the
  headline "The AI could not be reached", with the sentence "Try again in a
  moment. If it keeps happening, classify the item by hand. Deterministic
  processing is unaffected. Nothing was changed." and "took N seconds", rather
  than an error page -- the governed path degrades to review, it does not
  crash. (`AI_GATEWAY_UNAVAILABLE` is in the API response and gateway logs
  only, not on the screen.) If the AI has not answered after 3 seconds, the
  page first shows "Still waiting for the AI" with "The AI is taking longer
  than usual." (the Go call times out at 5 seconds; the screen cuts off at
  10 seconds; source: `frontend/src/pages/intelligence/viewOfProposal.ts`,
  `frontend/tests/intelligence.test.mjs`).
- **Time and concurrency limits**: the demo Gateway gives up on a model call
  after 4 seconds (starting point, to be re-checked after real models), and at most 8 model calls run at once. A call that hits
  either limit is refused with "model runtime unavailable" and one evidence
  record, and the screen ends in "The AI could not be reached", as above.
  When all 8 slots are busy, the gRPC status is `RESOURCE_EXHAUSTED`; a timeout
  or a provider error stays `UNAVAILABLE`. The reason (`AI_GATEWAY_UNAVAILABLE`)
  and the detail text are the same for both.
- **Confidence is a fixed placeholder** (`0.5000`, set in
  `groq_demo_runtime.py`). Groq returns no probability, so the number is not
  the model's score and means nothing. The Intelligence page does not show it:
  it shows "Not calibrated".

## 4. Stop the demo

```bash
docker compose -f docker-compose.yml -f docker-compose.live-demo.yml down
```

Afterwards, `docker compose up -d` (the base file alone, no overlay) returns
the stack to the fake runtime.

## 5. Optional: the synthetic Reports explanation demo

The same `up` command also starts a second, unrelated demo on the
`ztax-model-gateway` container: a small HTTP endpoint
([`intelligence/tools/report_ai_http.py`](tools/report_ai_http.py)) that
explains one row of a synthetic Reports dashboard (KPI figures, an
obligations register, a Shadow Assurance comparison -- all fake, generated
by [`intelligence/tools/report_fixture.py`](tools/report_fixture.py)),
through the same governed Gateway and the same real model.

```bash
curl http://127.0.0.1:18090/demo/fixture                       # the whole fixture, as JSON
curl -X POST http://127.0.0.1:18090/demo/explain \
  -H 'Content-Type: application/json' \
  -d '{"kind": "obligation-row", "ids": ["OBL-001"]}'
```

The reply's `outcome` is one of `EXPLAINED` (the reply passed the guard
below), `ABSTAINED` (the model itself abstained, or the deterministic guard in
`report_ai_http.py` rejected the reply -- a real model answer is overruled
here, not trusted), or `REVIEW_REQUIRED` (the Gateway itself could not help,
same reasons as the classification demo above; the reply carries only the
Gateway's reason code, never provider text).

What the guard checks: at least one row id is cited and every cited id exists
in the rows supplied; every number equals a value in those rows exactly (or is
a percentage that recomputes, or a year / day quoting a supplied date); and any
lifecycle or payment status word (`PAID`, `OVERDUE`, `SETTLED`...) is the status
of a cited row. What it **cannot** do is prove a sentence is true: swapped
numbers and invented causes still pass, and a person must read the text.

The **Reports (demo)** page in the web app uses this endpoint. It needs the
web app on `http://localhost:13000` (CORS allows only that origin) and this
service on `127.0.0.1:18090`; the page's Explain buttons call it from your
browser.

**The report service is unauthenticated and loopback-only.** It has no login;
the compose overlay publishes it on `127.0.0.1` only. Never forward, tunnel or
otherwise expose that port. Its use cases (`explain-*`) are registered at risk
tier T1 and data class P0 only. In the development registry
(`config/registry.dev.json`), all four explainers (`explain-report-figure`,
`explain-obligation-row`, `explain-shadow-variance`, `explain-decision-rules`) are registered on the fake
route (`model:fake-v1`, `provider:fake`, prompt profile `prompt:explain-*-v1`)
with fixed canned answers beginning with `[fake]`
(`src/ztax_gateway/fake_runtime.py::BASE_STACK_CANNED`, verified by
`tests/test_fake_runtime.py::TestExplainersInDevRegistry`). An obligation explain route is present in the Go router (`POST /v1/obligations/{obligationId}/explanation` in `backend/internal/transport/http/router.go`, read from source, not run here), while the other explainers remain reachable only via this sample HTTP service and its Reports (demo) UI panel.

## 6. Optional: classification with the approved-list check (/demo/classify)

The demo HTTP server ([`intelligence/tools/report_ai_http.py`](tools/report_ai_http.py))
also provides `POST /demo/classify`, which validates model-proposed classification
codes against an approved ontology list using `apply_ontology_guard()`
([`intelligence/tools/report_ai_http.py`](tools/report_ai_http.py), wrapping [`ontology_guard.py`](src/ztax_gateway/ontology_guard.py)).

### What it shows

A real model proposes an ontology class for catalog text through `Gateway.invoke_with_id()`.
The ontology guard then checks the proposal against the approved list:
- A code present and currently effective ends as **`PROPOSED`** (`CHECKS_PASSED`).
- A code not in the list, expired, not yet effective, or prefixed with a Markdown heading
  marker (`#`) ends as **`ABSTAIN`** with the corresponding reason code
  (`GUARD_ONTOLOGY_UNKNOWN`, `GUARD_ONTOLOGY_EXPIRED`, or `GUARD_ONTOLOGY_NOT_YET_EFFECTIVE`).
- On `ABSTAIN`, the response **never returns the rejected code** or any model text.
- The demo route strips leading and trailing whitespace from the model's proposed code before passing it to the guard; the guard itself requires an exact match and the returned code is the stripped, checked code.

### Approved list configuration

The guard reads the approved list path from the **`ZTAX_ONTOLOGY_APPROVED_LIST`** environment
variable. A synthetic demo list is provided at
[`intelligence/config/approved_ontology.live-demo.json`](config/approved_ontology.live-demo.json)
(`list_version: "synthetic-demo-v0"`). **The list is synthetic** (8 telecom codes for demonstration;
the authoritative list awaits the real approved ontology list (decision D-05 in the Intelligence Completion Plan, which is not stored in this repository) and **confidence is not calibrated** (`confidence_calibrated: false`).

The list is mounted read-only into the container, and `ZTAX_ONTOLOGY_APPROVED_LIST` is set to the
mounted path, both in `docker-compose.live-demo.yml` (service `ztax-model-gateway`):

```yaml
volumes:
  - ./intelligence/config/approved_ontology.live-demo.json:/etc/ztax/ai/approved_ontology.json:ro
environment:
  ZTAX_ONTOLOGY_APPROVED_LIST: /etc/ztax/ai/approved_ontology.json
```

**Set this variable before the server starts.** Without it the approved-list check does not run
(`NOT_CONFIGURED`), so an unknown code is not caught. The live-demo overlay sets it; the base
compose file does not. Any other way of starting the server must set it too.

> [!WARNING]
> If the list file is invalid or unreadable, the HTTP server (`report_ai_http.py`) exits with code 2
> before it opens its port. The container stays up, because the other process keeps it running, but
> port 18090 stops answering. Both `/demo/explain` and `/demo/classify` then fail. So after every
> deploy, call `/demo/classify` and expect `PROPOSED` or `ABSTAIN`. `NOT_CONFIGURED` means the
> variable is not set in the running container.

### Invocation and response shapes

```bash
# Passes (voice mobile is on the demo approved list):
curl -X POST http://127.0.0.1:18090/demo/classify \
  -H 'Content-Type: application/json' \
  -d '{"subject_ref": "sku:DEMO-VOICE-PLAN", "description": "Mobile voice calling subscription for mobile phones (synthetic demo)"}'

# Set aside (5G plan code not on the synthetic list → ABSTAIN):
curl -X POST http://127.0.0.1:18090/demo/classify \
  -H 'Content-Type: application/json' \
  -d '{"subject_ref": "sku:DEMO-PLAN-5G-UNLIMITED", "description": "Unlimited 5G mobile plan with 20 GB mobile hotspot and international roaming (synthetic demo data)"}'
```

The four response shapes are (all have the same seven keys, plus `proposed_code` on `PROPOSED` only):

1. **`PROPOSED`** (code approved and effective):
   ```json
   {
     "outcome": "PROPOSED",
     "evidence_id": "019318f0-...",
     "verdict": "PASS",
     "reason_code": "CHECKS_PASSED",
     "list_version": "synthetic-demo-v0",
     "proposed_code": "ontology:telecom/voice/mobile",
     "confidence_calibrated": false,
     "synthetic": true
   }
   ```

2. **`ABSTAIN`** (code unknown, expired, future, or heading-marked — rejected code is omitted):
   ```json
   {
     "outcome": "ABSTAIN",
     "evidence_id": "019318f0-...",
     "verdict": "ABSTAIN",
     "reason_code": "GUARD_ONTOLOGY_UNKNOWN",
     "list_version": "synthetic-demo-v0",
     "confidence_calibrated": false,
     "synthetic": true
   }
   ```

   > **Exact-match rule:** `check_code` requires the code string to be exactly
   > as it appears in the approved list. A code with leading spaces, a trailing
   > newline or tab returns `ABSTAIN / GUARD_ONTOLOGY_UNKNOWN`. Callers must
   > strip whitespace before the check; the guard never strips for them.
   > (Regression tests: `tests/test_ontology_guard.py::test_check_code_padded_with_spaces_is_unknown`
   > and `test_check_code_trailing_newline_is_unknown`.)
   >
   > **Loader validation and error safety:** `load_approved_list` (`src/ztax_gateway/ontology_guard.py`)
   > validates the JSON payload structure before any check runs. If the list is malformed, has unknown keys,
   > or contains huge-number or deeply nested input (`ValueError`, `RecursionError`), it raises `OntologyGuardError`
   > with the fixed message `"ontology_guard: payload is not valid JSON"` raised with `from None` so no
   > internal exception or caller text is chained.

3. **`NOT_CONFIGURED`** (`ZTAX_ONTOLOGY_APPROVED_LIST` is unset):
   ```json
   {
     "outcome": "NOT_CONFIGURED",
     "evidence_id": null,
     "verdict": "ABSTAIN",
     "reason_code": "GUARD_ONTOLOGY_NOT_CONFIGURED",
     "list_version": null,
     "confidence_calibrated": false,
     "synthetic": true
   }
   ```

4. **`REFUSED`** (the Gateway refused the call, or an unexpected error was caught; no model text is returned):
   ```json
   {
     "outcome": "REFUSED",
     "evidence_id": null,
     "verdict": "BLOCK",
     "reason_code": "AI_KILL_SWITCH_ENGAGED",
     "list_version": "synthetic-demo-v0",
     "confidence_calibrated": false,
     "synthetic": true
   }
   ```
   `list_version` is the approved list's version when a list is loaded, otherwise `null`.

### Status codes, error texts and limits

- **Every outcome is HTTP 200**, including `REFUSED` and `NOT_CONFIGURED`. Read `outcome`, not the status.
- **400** with a fixed text, and nothing of the request echoed:

  | Case | `error` text |
  |---|---|
  | Content-Length is not a non-negative whole number | `invalid content length` |
  | Body over 32 KiB | `request body too large` |
  | Body is not JSON | `request body is not JSON` |
  | JSON body that is not an object (`null`, list, string, number) | `request body must be an object` |
  | `subject_ref` missing, not a string or blank | `subject_ref must be a non-empty string` |
  | `subject_ref` over 512 characters | `subject_ref is too long` |
  | `description` missing, not a string or blank | `description must be a non-empty string` |
  | `description` over 1000 characters | `description is too long` |

- **404** `{"error": "not found"}` for any other path. The 32 KiB body limit and the Content-Length rule also apply to `POST /demo/explain`.
- **Limits:** 32 KiB request body, 512 characters for `subject_ref`, 1000 characters for `description`.
- **Unexpected runtime errors:** Any unhandled exception during `POST /demo/classify` or `POST /demo/explain` returns HTTP 200 with a fixed refusal (`REFUSED` with `reason_code: "AI_GATEWAY_UNAVAILABLE"` for classify; `REVIEW_REQUIRED` with `reason: "AI_GATEWAY_UNAVAILABLE"` for explain). The server logs only the exception class name (`type(exc).__name__`), never exception details, stack traces or payload data.

### Reason codes the frontend can meet

| Outcome | `reason_code` values |
|---|---|
| `PROPOSED` | `CHECKS_PASSED` |
| `ABSTAIN` | `GUARD_ONTOLOGY_UNKNOWN`, `GUARD_ONTOLOGY_EXPIRED`, `GUARD_ONTOLOGY_NOT_YET_EFFECTIVE` |
| `NOT_CONFIGURED` | `GUARD_ONTOLOGY_NOT_CONFIGURED` |
| `REFUSED` | From `governance.py`: `AI_UNKNOWN_USE_CASE`, `AI_USE_CASE_SUSPENDED`, `AI_KILL_SWITCH_ENGAGED`, `AI_AUTHORITY_REFUSED`, `AI_RISK_TIER_EXCEEDED`, `AI_RESIDENCY_REFUSED`, `AI_MALFORMED_CONTEXT`, `AI_DATA_CLASS_REFUSED`. From `server.py`: `AI_GATEWAY_UNAVAILABLE`, `AI_GATEWAY_NOT_CONFIGURED`. |

`REFUSED` passes the Gateway's reason through, so this set may grow. A client should treat an unknown `reason_code` as a refusal, not as an error. `AI_GATEWAY_NOT_CONFIGURED` (the model runtime is not configured) is a different thing from the `NOT_CONFIGURED` outcome (no approved list).

> **Outcome names are not final.** The lead has not yet confirmed the AIGOV-001 §11 vocabulary. No set of outcome or reason names should be treated as approved.

### Evidence record vs answer-checked event

Two separate records are logged:
1. **Gateway evidence record**: `Gateway.invoke_with_id()` emits one record (private
   append-only storage; not sealed and not tamper-evident)
   via logger `ztax_gateway.evidence` at level `INFO`. The outcome recorded there is always
   `PROPOSE` (reflecting the authority state at model invocation time).
2. **Linked answer-checked event**: `_record_answer_check_safe()` records an `AnswerCheckedEvent`
   with validator `ontology_guard@1`, linked to the evidence record by `ai_invocation_id`.
   When `ZTAX_EVIDENCE_FILE_PATH` is set, `FileEvidenceSink` appends check events to the file;
   if the append fails, it raises `FileSinkError` and fails closed with `AI_GATEWAY_UNAVAILABLE`
   (`report_ai_http.py`, `src/ztax_gateway/evidence_file_sink.py`). When unset, the file sink is
   not active and the logging sink remains primary (unchanged).
   The actual guard decision (`PASS` or `ABSTAIN`) lives in this check event, **not** in the initial
   gateway evidence record.

### Status of pending items

The following items remain strictly pending and are not yet completed:
- **B2b (audit record and error-path evidence id):** PENDING, waits on Decision Q3.
- **Full T21 (no-leak evidence with tenant reference):** PENDING, waits on Decision Q3.
- **B3b (real approved list for Go check and gateway guard):** PENDING, waits on Decision Q5.
- **Evidence retention days:** PENDING, waits on Decision Q9.
- **Model hosting (Google Cloud / self-hosting):** PENDING, waits on Decision Q6.
- **54-case pass rate and catalogue:** PENDING, waits on Decision Q7.

### Manual check list for the classify panel

The panel is on the Reports (demo) page. There are no frontend tests, so run these by hand after a
change. Use synthetic text only. Never publish or forward port 18090.

1. **Accepted code.** Click Classify with the prefilled text. Expect "Proposed", a code from the
   synthetic list, "Confidence: not calibrated", the "Synthetic demo data" badge, and the sentence
   that the list is synthetic and not the approved ontology list.
2. **Set-aside code.** Use a description the model will not map to an approved code (or a stub that
   returns an unknown code). Expect "Set aside — not classified", a fixed sentence, no code on the
   page, and an evidence id or "Evidence id not available".
3. **Not configured.** Start the server without `ZTAX_ONTOLOGY_APPROVED_LIST`. Expect "Not configured"
   and "Synthetic demo data only."
4. **Rejected input.** Clear a field and submit (the browser blocks it), then send a request that is
   too long with curl. In the page, a rejected request shows "The request was not accepted. Check the
   fields and try again." and no server text.
5. **Slow service.** The page waits for `DEMO_AI_TIMEOUT_MS` (30 seconds), while the gateway enforces a 4-second deadline per model call (`GATEWAY_RUNTIME_TIMEOUT_SECONDS`; starting point, to be re-checked after real models). When a call exceeds 30 seconds, the frontend shows the timeout text with a "Try again" button. Pressing it resubmits the form; there is no automatic retry. The address the page calls is the constant `DEMO_AI_BASE_URL` in `frontend/src/platform/demoAi.ts`, so a stand-in service has to answer on `127.0.0.1:18090` (with the real one stopped) and allow the origin `http://localhost:13000`.
6. **Unknown outcome.** With a stand-in service that answers `{"outcome": "SOMETHING_NEW", ...}` and
   valid other fields, the page shows "Result could not be interpreted" and no error.
7. **Keyboard only.** Tab to the two fields and the button, press Enter to submit, and tab to
   "Try again" when it shows. The result is read out by a screen reader (one live region).
8. **No rejected code anywhere.** For a set-aside result, search the page text and the network
   response in the browser tools. The rejected code must not appear in either.

## 7. Demo script

This script maps the five demonstration capabilities to what is operational in the codebase today:

| Step | Action | What actually happens today |
|---|---|---|
| **1. Classify** | Submit item description on the Intelligence UI page or via `POST /demo/classify`. | • **Main page (Go gRPC path):** Runs format check only (`ontology:*`). The Go path has an approved-list check built (`backend/internal/app/classification.go`) but it is off unless `ZTAX_ONTOLOGY_APPROVED_LIST` names a file; no demo stack sets it on the Go path. UI disclaimer *"whether that code is a real ontology node is not verified here"* is correct for all current stacks.<br>• **HTTP endpoint (`/demo/classify`):** Runs the approved-list check against `config/approved_ontology.live-demo.json`; returns `PROPOSED` or `ABSTAIN`. |
| **2. Explain** | Open Reports (demo) page and click Explain on any row. | `report_ai_http.py` (`POST /demo/explain`) runs `explanation_guard`. Checks model reply against cited row IDs, numbers, and statuses; returns `EXPLAINED` or `ABSTAINED`. |
| **3. Kill switch** | Edit `intelligence/config/registry.live-demo.json` in place to add a use case to `"killed"` or set `"global_kill": true`. | Python gateway re-reads flags on the next request without container restart (`Gateway._refresh_kill_state`). Call is immediately refused with `KILL_SWITCH_ENGAGED` / `REVIEW_REQUIRED` (explain route). The classify route answers `REFUSED` with `AI_KILL_SWITCH_ENGAGED`. |
| **4. Evidence & events** | Inspect container logs (`docker compose logs ztax-model-gateway`). | Every model invocation writes one `PROPOSE` record (`ztax_gateway.evidence`; private append-only storage, not sealed) with prompt hash, latency, and token metrics (`UsageMetrics`, with `prompt_tokens` and `completion_tokens` captured from hosted providers; zero when unreported). `TokenPricing` calculates cost in USD with price caps. Answer checks append a linked `AnswerCheckedEvent` naming the invocation ID. |
| **5. Governed fallback** | Cause a model failure, timeout (>4 s), or format error. | The UI never crashes with an unhandled exception. It degrades gracefully to human review (screen: "Set aside for a person to review" or "The AI could not be reached"; in API responses and logs: `AI_PROPOSAL_NOT_AN_ONTOLOGY_NODE`, `AI_GATEWAY_UNAVAILABLE`, `REVIEW_REQUIRED`), proving fail-closed governance. The classify route answers `REFUSED` with `AI_GATEWAY_UNAVAILABLE`. Release gates run the full 21-case adversarial suite (`ADV-001` through `ADV-021`) by default. |

## Fallback: no frontend, no Docker

If the stack won't come up in time, these run from a terminal with no compose
change at all. Only the first uses a real model:

```bash
cd intelligence
python tools/live_demo.py        # REAL Groq model (calls Groq; needs GROQ_API_KEY / GROQ_MODEL)
python tools/step10_demo.py      # NO model at all -- the boundary claims on their own
```

`live_demo.py` loads `config/registry.live-demo.json` and labels its routes with
your `GROQ_MODEL`, so its provenance names the real model (evaluation on synthetic data only; not an approved model). `step10_demo.py`
only runs the existing Python and Go test suites against the base stack fake runtime; no live model is connected on that path.

## Evaluation harness and gold-set tools

- **`tools/evaluate_gateway.py`**: Runs evaluation against a gold set. The `--approved-list` flag requires `--as-of`; the approved list is read as raw bytes; failures print one fixed message. Two eligibility pre-checks guard against evaluating all-draft or all-synthetic stores. Synthetic runs produce `evidence_grade == "PIPELINE_CHECK"`. The draft gold file cannot be evaluated in automated pipelines because it contains no `REVIEWED` cases (`tests/test_evaluate_gateway.py`). Under Task S6, `evaluate_gateway.py` accepts `--runtime local` to target an OpenAI-compatible local model runtime configured via environment variables (`ZTAX_LOCAL_RUNTIME_ENDPOINT`, `ZTAX_LOCAL_RUNTIME_MODEL`), targeting a local OpenAI-compatible endpoint. The runtime enforces loopback-only by default (`127.0.0.0/8` or `::1`; `"localhost"` accepted by name without resolving it); other hosts are permitted only by exact entry in `ZTAX_LOCAL_RUNTIME_ALLOWED_HOSTS` over https; IPv4-mapped IPv6 and non-canonical numeric forms are always refused; redirects (HTTP 301, 302, 303, 307, 308) are refused; the runtime is not wired into the gateway, server or compose yet (proven by `tests/test_local_runtime.py` and `tests/test_local_runtime_host_check.py`). Host check enforcement is active: loopback only by default (`127.0.0.0/8` or `::1`; `"localhost"` accepted by name without resolving it); other hosts only by exact entry in `ZTAX_LOCAL_RUNTIME_ALLOWED_HOSTS` over https; IPv4-mapped IPv6 literals, non-canonical numeric forms (dword, hex, octal, short), trailing dots, percent-encodings, backslashes, and redirects (HTTP 301, 302, 303, 307, 308) are strictly refused.
- **`tools/gold_set_status.py`**: Read-only tool reporting benchmark case status and coverage. Exporting review sheets (`--review-sheet`) includes write-protection that prevents overwriting any input gold-set file (`tests/test_gold_set_status.py`). Under Task S2, when `--gold` specifies a slot file (`gold/assistant.v0.slots.json`), it reports 54 total slots, 54 EMPTY, 0 REVIEWED, and READINESS indicating it is not usable as evaluation evidence; `--approved-list` and `--review-sheet` are rejected for slot files (`tests/test_gold_set_status.py::TestSlotFileStatus`).
- **`LocalModelRuntime` & Prompt Single-Source**: Under Task S3, `tools/groq_demo_runtime.py` loads prompt templates from `config/prompt_profiles.live-demo.json` instead of hardcoded strings (`tests/test_groq_demo_runtime.py::test_single_source_proof_changed_word_in_tmp_profile_propagates`). One copy remains in `src/ztax_gateway/local_runtime.py` to preserve isolation between `src` and `tools` (`tests/test_local_runtime.py`). `LocalModelRuntime` enforces loopback-only by default; `"localhost"` is accepted by name without resolving it; other hosts are allowed only by exact entry in `ZTAX_LOCAL_RUNTIME_ALLOWED_HOSTS` over https; redirects are refused; the runtime is not wired into the gateway, server or compose yet (proven by `tests/test_local_runtime.py` and `tests/test_local_runtime_host_check.py`). Host check enforcement is active: loopback only by default (`127.0.0.0/8` or `::1`; `"localhost"` accepted by name without resolving it); other hosts only by exact entry in `ZTAX_LOCAL_RUNTIME_ALLOWED_HOSTS` over https; IPv4-mapped IPv6 literals, non-canonical numeric forms (dword, hex, octal, short), trailing dots, percent-encodings, backslashes, and redirects (HTTP 301, 302, 303, 307, 308) are strictly refused. It is wired as an evaluation option in `tools/evaluate_gateway.py` (`--runtime local`).
- **Assistant 54-Slot Fixture & Draft Thresholds**: Under Task S2, `gold/assistant.v0.slots.json` provides 54 empty placeholder slots (`ASST-001` to `ASST-054`) with status `EMPTY` and 0 reviewed cases; `gold/thresholds.v0.draft.json` records DRAFT evaluation profiles where every metric value is null and nothing reads it (`tests/test_gold_slots_file.py`, `tests/test_thresholds_draft.py`).

## Prompt profiles

- **Required env var:** `ZTAX_GATEWAY_PROMPT_PROFILES` names the prompt-profile file. There is no default path and no fallback.
- **Mount:** the compose overlay mounts `config/prompt_profiles.live-demo.json` read-only (`:ro`) at `/etc/ztax/ai/prompt_profiles.json`, next to the registry, and sets the variable to that path.
- **Approved codes in the classification prompt:** the profile holds the placeholder `{{approved_codes}}`, not a list. At start-up it is filled with the codes of the approved list that are in force today, read from the file `ZTAX_ONTOLOGY_APPROVED_LIST` names (the overlay mounts `config/approved_ontology.live-demo.json` and sets it). Expired and not-yet-effective codes are left out. Without the variable the load fails with a fixed message. The prompt hash and version on the record are those of the filled-in text (`tests/test_prompt_approved_codes.py`).
- **Startup fails closed:** `serve_live_demo.py` and `report_ai_http.py` exit with status 2 if the variable is unset, the file is missing or invalid, a route's `prompt_profile` label has no profile, or a profile's text differs from the text the runtime sends. A profile that no route uses only logs one warning.
- **Read once, never live:** the profiles are read at startup only, so after editing the file the service must be restarted. The single-file mount has the same edit-in-place caveat as the registry mount (see the warning under "Kill switch"): a replaced file may not show up inside the container.
- **`live_demo.py`** reads the same variable (and exits with status 1 on the same failures), so set it before running it from a terminal.

## Kill switch

The Python gateway monitors its registry file (`config/registry.live-demo.json`) for live kill-switch changes:

- **Per-call sync without restart:** Before every call, the gateway re-reads its registry file (`Gateway._refresh_kill_state` in `server.py`). When the file's bytes change, it syncs `"killed"` (a list of use case ids) and `"global_kill"` (`true` or `false`). Any kill takes effect on the next call, with no restart required.
- **Releasing a kill:** Removing an id from `"killed"`, or setting `"global_kill"` back to `false`, restores service on the next call. Only kills that the file set are released.
- **Fail closed:** If the file is missing, unreadable, malformed JSON, or a key has the wrong type, the gateway engages the global kill until the file parses cleanly again.
- **Missing keys:** Missing `"killed"` or `"global_kill"` keys mean "not killed".
- **Startup-only keys:** `"suspended"` and every other registry key are still read only at start-up, so changing them needs a restart of the `ztax-model-gateway` container.
- **Go side:** The Go services still read the kill keys at start-up only.

> [!WARNING]
> **Edit the registry file IN PLACE:** Open the file, change it, and save to the same file. Do not replace the file (such as copying a new file over it, or an editor that saves by writing a new file and renaming it). The registry is mounted into the container as a single file, and a replaced file may not show up inside the container, so you could believe a use case is stopped when the gateway never saw the change.

### Verification in Demo

For demo verification: call a killed use case, see it refused with the expected error, and check `EVIDENCE.md` / audit log to confirm no prompt content hash was sealed and no check event was written (because killed calls abort before reaching generation).

## Rules

- **Each person uses their own `GROQ_API_KEY`.** Never share one, never put
  it in `.env.example`, never commit `.env`.
- **Rotate the key after the demo.** It was used for a live, unreviewed,
  temporary exercise -- treat it as spent.

## Deviations

### Raw fetch in `frontend/src/platform/demoAi.ts`

| Field | Detail |
|---|---|
| **What** | A single hand-written `fetch` call to the demo AI service, with one `// eslint-disable-next-line no-restricted-globals` comment on that line. |
| **Which rule** | ADR-0019 C4 ("the fiscal surface is reached through the SDK"). |
| **Why not a violation** | The demo AI service (`intelligence/tools/report_ai_http.py`) is not a ZoikoTax API endpoint and has no OpenAPI contract. C4 governs hand-written fetches against ZoikoTax's own fiscal API. This fetch reaches an uncontracted, synthetic-only, demo-only service that is explicitly labelled as such. |
| **Compensating controls** | (1) The exception is in exactly one file (`demoAi.ts`) and the lint disable is on exactly one line. (2) The service returns only synthetic, advisory data -- never a determination, obligation, or fiscal decision. (3) The fetch never throws: all errors are returned as typed failure results so a downed service cannot break the surrounding page. (4) Response shape is validated by the caller before any value is used. (5) CORS is limited to `http://localhost:13000` in `report_ai_http.py`. (6) The service binds to `0.0.0.0` inside the container but is published on `127.0.0.1` only (see `docker-compose.live-demo.yml`). |
| **Removal condition** | Delete the Reports (demo) page and `frontend/src/platform/demoAi.ts` together. The lint exception disappears with the file. |
| **Approver** | Lane N |
| **Expiry / removal date** | TBD - to be set by Lane N |
