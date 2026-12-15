# Intelligence Fabric

Python. Release train `AI`. Separate trust zone, separate cadence, separate approver.

This directory holds the **Governed Model Gateway** — the only path between the Go fiscal core and any model provider ([ADR-0006](../adr/ADR-0006-go-python-boundary-and-model-gateway.md) §2.1).

## Why this is a directory and not a repository

ADR-0007 §2.1 makes the estate one repository with class-labelled top-level directories, and §5.3 registers that as a deviation from the eight-repository mandate, with an expiry at W1 exit. This directory extends that deviation's scope to a ninth class; the extension is recorded in ADR-0007 §5.3 rather than absorbed quietly, because the ADR is explicit that the reading "should not be allowed to become permanent by inattention."

**Co-location is not integration.** Every separation ADR-0006 requires is a runtime property and none of it depends on where source files live:

| Separation | Where it is enforced |
|---|---|
| Separate process and deployable | Deployment |
| Separate network zone | Cell network policy denies Go workloads egress to provider endpoints |
| gRPC over mTLS as the only transport | §2.1 — no HTTP, no shared database, cache or filesystem |
| No conversion from AI types to fiscal types | `depguard`, CI-blocking, on the Go side |
| Separate credentials and vault namespace | ADR-0017 §2.5 |

The cost that *is* real is coarse access control: everyone with repository access reads everything, including prompt profiles and model configuration. ADR-0007 §5.2 names it, CODEOWNERS narrows write authority, and the W1 exit review is where extraction gets decided.

## What is here

```
src/ztax_gateway/
  governance.py            the enforcement point — ADR-0006 §2.5's three refusals
  provenance.py            the governance context, mirroring ai.Provenance on the Go side
  decimal_wire.py          the fiscal boundary — ADR-0006 §2.3, canonical strings only
  service.py               guarded(): the four steps every call takes
  wire.py                  the JSON wire form, strict both ways
  runtime.py               routing and the model-runtime seam
  fake_runtime.py          development-only canned runtime (see "The model runtime is a seam")
  server.py                the gRPC server (see "The transport")
  tool_broker.py           ToolCatalog, authorise(), guarded() — Chapter 17 §13, §16
  classifier.py            SKU/ontology classifier, A3 constrained auto-accept guard
  rag.py                   Provenance RAG over spec documents — Chapter 17 §9, §10
  citation.py              tamper-evident source citation references
  change_intelligence.py   ChangeCandidate extraction — Chapter 17 §8
  human_review.py          ReviewQueue, ReviewDecision, EvidencePanel — Chapter 17 §20
  invocation_evidence.py   InvocationEvidenceRecord, no-CoT ledger — Chapter 17 §14, §21
  capacity.py              CapacityLedger, QuotaPolicy, FinOpsReport — Chapter 17 §23
  observability.py         AuditBuffer, TelemetrySignal, OpenTelemetry — Chapter 17 §22
  resilience.py            ProviderRegistry, FallbackRouter, DegradedMode — Chapter 17 §6, §24
  evaluation.py            Evaluator, EvaluationRuleset — Chapter 17 §19
  evaluation_adversarial.py adversarial harness, ADV-001..021, ReleaseGate — Chapter 17 §28
  evaluation_quality.py    GoldSetStore, MetricEngine, ModelComparator — Chapter 17 §19
  evaluation_runner.py     EvaluationRunner — Chapter 17 §19
  evaluation_evidence.py   EvaluationEvidenceRecord — Chapter 17 §19, §21
  ai_security_controls.py  OutputSchemaValidator, TenantScopedIndex — Chapter 17 §28
  production_registries.py AIReleaseManifest, ManifestRegistry — Chapter 17 §14
  production_gates.py      release gates G-AIARCH-01..21 — Chapter 17 §31
  release_lifecycle.py     9-state lifecycle machine — Chapter 17 §29
  privacy_source_rights.py source-rights and privacy controls — Chapter 17 §15
  explanation.py           CustomerExplanationService — Chapter 17 §12
  drift.py                 BehaviorFingerprint, DriftDetector — Chapter 17 §19, §21
  hosted_runtime.py        HostedRuntime: hosted OpenAI-compatible model, synthetic data only (see "The hosted runtime")
  gateway_factory.py       build_gateway(): prompt profiles, evidence file, token pricing, runtime deadline
  reply_checks.py          input screen and reply checks on the gRPC path (GUARD_* reasons)
  explanation_guard.py     checks an explanation against cited rows (demo path; not on the gRPC path)
  ontology_guard.py        approved-list check with effective dates (used on POST /demo/classify; Go has its own check, off unless ZTAX_ONTOLOGY_APPROVED_LIST names a file)
  evidence_file_sink.py    append-only evidence file, fails closed when its write fails
  invocation_check_event.py AnswerCheckedEvent, a linked event that never edits the original record
  gateway_metrics.py       in-memory counters and latency histogram (Prometheus text)
  health_server.py         optional /healthz, /readyz and /metrics (see "Health and metrics")
```

### The enforcement point

ADR-0006 §2.5 is the Gateway's reason for existing:

> The Gateway refuses unknown use cases, refuses A5 actions regardless of what any model or tool prompt says, and applies the per-use-case kill switch. The Go caller cannot override any of this, because the decision is made after the call leaves it.

That last clause is the design constraint, and it is visible in the signatures: `authorise(registry, provenance)` takes no options, no flags and no overrides. A parameter that could relax a refusal is a parameter that will eventually be passed.

`authorise` checks in order of decreasing blast radius — kill switch, registration, authority, risk tier, residency. The order does not change which calls are permitted; it changes what an operator sees during an incident, and "unknown use case" appearing while the global kill is engaged would send somebody looking in the wrong place.

Three decisions worth knowing:

- **A5 is refused before the per-use-case ceiling is consulted**, and `UseCaseRegistry.register` refuses to register a use case that declares A5 authority. No registry state can permit it.
- **A risk tier above the ceiling is refused, not downgraded.** Downgrading would let a caller reach a lower-scrutiny path by mislabelling its own request.
- **`kill()` does not validate the identifier.** During an incident the identifier in hand may be one nobody can find in the registry, and refusing to act on it because it is unrecognised is the wrong behaviour for a kill switch.

### The decimal boundary

ADR-0006 §2.3 sends every fiscal quantity as a canonical string, with `double` and `float` forbidden in every ZoikoTax proto. `decimal_wire.parse` refuses a `float` **argument**, not just a malformed string — the failure it guards is `json.loads`, which yields a float for any JSON number, silently.

It also refuses `int`, because an int carries no scale and cannot express whether `1` or `1.00` was meant, and scale is semantic (ADR-0011 §2.2).

> The test suite caught a real bug here. `Context.create_decimal` applies its precision by **rounding**, and rounding to 34 digits is not a trapped condition — so a 35-digit value arrived silently truncated rather than refused. It now parses at arbitrary precision and checks the width explicitly, which is what the Go side does and for the same reason.

### The transport

`server.py` serves the boundary: one gRPC method, `/ztax.gateway.v1.ModelGateway/Invoke`, over mTLS (ADR-0006 §2.1). Every call takes the four steps `service.guarded` enforces, in order — decode, `authorise` before the payload is touched, run, log the crossing — and leaves as a gRPC status with the estate reason code in the `ztax-reason` trailer, so the Go client (`backend/internal/adapter/gateway/grpc.go`) rebuilds the exact `errs.Error`.

**The codec is JSON, not protobuf, and that is a deviation to record in ADR-0006.** §2.2 wants protobuf *derived* from `contracts/schemas` with a drift gate, so that there is one schema authority. No schema-to-proto generator exists, and hand-writing `.proto` files would create the second authority §2.2 forbids. So the messages are the JSON of `contracts/schemas/ai/gateway-call.schema.json` and `gateway-reply.schema.json`, carried by gRPC with a registered `ztax-json` codec. Everything §3.1 chose gRPC for survives: a typed client on both sides (the wire structs and `wire.py`, each tested against the schemas), deadline propagation, mTLS identity per call. What is deferred is protobuf's compact encoding. Replacing the codec later changes `wire.py` and the Go codec and nothing else.

Both decoders are strict: a JSON number anywhere is refused (ADR-0006 §2.3 — `json.loads` would make it a float), and so is an unknown field.

**The model runtime is a seam.** `runtime.UnconfiguredRuntime` is the production default: a permitted call answers `AI_GATEWAY_NOT_CONFIGURED` until a provider adapter is approved and wired with credentials from the Gateway's own vault namespace (ADR-0017 §2.5). The governance path is real end to end; the model is not, yet.

`fake_runtime.py` provides a development-only alternative. `FakeRuntime` returns canned, deterministic responses for every `Kind` and never makes any real provider call. It is enabled with two environment variables:

```
ZTAX_GATEWAY_RUNTIME=fake        # selects FakeRuntime instead of UnconfiguredRuntime
ZTAX_ENVIRONMENT=development     # required guard; any other value exits non-zero
```

With neither variable set (the default), the Gateway behaves exactly as before: `UnconfiguredRuntime`. Setting `ZTAX_GATEWAY_RUNTIME=fake` in any environment other than `development` is refused at startup with a clear error and a non-zero exit code, so the fake cannot accidentally reach a real cell. Any unrecognised value of `ZTAX_GATEWAY_RUNTIME` is also refused at startup.

### The hosted runtime (synthetic data only)

`hosted_runtime.py` provides `HostedRuntime`, a hosted OpenAI-compatible model reached by API key (a Groq endpoint by default). It is **not an approved model or provider**, production is NO-GO, and it must only ever see synthetic data. `ZTAX_GATEWAY_RUNTIME=hosted` starts it, and start-up refuses (exit code 2) unless every guard holds:

| Setting | Rule |
|---|---|
| `ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY` | must be `true` (an explicit acknowledgement) |
| `ZTAX_ENVIRONMENT` | must be set and must not be `production` |
| `ZTAX_GATEWAY_PROMPT_PROFILES` | must be set |
| `ZTAX_ONTOLOGY_APPROVED_LIST` | must be set when the prompt profile file holds the `{{approved_codes}}` placeholder (the shipped classification prompt does). The approved codes are filled into the prompt from this file, the same file the core's approved-code check reads, so the two cannot differ. A missing or invalid file stops start-up with a fixed message |
| `ZTAX_HOSTED_API_KEY_FILE` or `ZTAX_HOSTED_API_KEY` | the key; a missing or empty key stops start-up, and the key never appears in logs, evidence, errors or `repr` |
| `ZTAX_HOSTED_MODEL` | an exact model name; floating names (`latest`, `default`, `stable`, `preview`) are refused, and it must match the route profile |
| `ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS` | optional; default `4.0`; must be strictly between 3 and 5 (the runtime's own limit is 3 s and the Go call is 5 s) |

The request is the model, two messages, temperature 0 and a token cap (256, or 1024 for report explanations). It sends no tools and no streaming. Redirects and oversized replies are refused.

What is proven: these guards, the start-up path and the request shape, by tests that make no network call (`tests/test_hosted_runtime.py`, `tests/test_server_main_wiring.py`). What is **not** proven: a real call from the real server to a provider and back through Go and the screen.

### How the Gateway starts

`server.main()` builds its Gateway one of three ways (pinned by `tests/test_server_main_wiring.py`):

| Path | Built through | Evidence file, prompt profiles, runtime deadline |
|---|---|---|
| `hosted` | `build_gateway` | on: prompt profiles required; evidence file only if `ZTAX_EVIDENCE_FILE_PATH` is set; deadline default 4 s |
| fake or unconfigured, `ZTAX_GATEWAY_PROMPT_PROFILES` set | `build_gateway` | same as above (deadline off unless set) |
| fake or unconfigured, no prompt profiles (the default) | direct `Gateway(...)` | off. One warning says so. A plain `docker compose up` needs no new settings. |

The evidence file is **optional**: with `ZTAX_EVIDENCE_FILE_PATH` unset the Gateway logs evidence records only and starts normally. With it set on a `build_gateway` path, an unusable path stops start-up, and a failed write refuses the call (`AI_GATEWAY_UNAVAILABLE`). The direct path never reads the evidence settings.

**One registry, two readers.** The use-case registry and routing are a reviewed AI-train file (`config/registry.dev.json` for the local stack). The Gateway loads it with `server.load_config`; the Go pre-check loads the same file with `gateway.LoadPolicy`, so the two decisions are made against one registry.

```
python -m ztax_gateway.server   # needs ZTAX_GATEWAY_CONFIG, _REGION, _AI_TRAIN and mTLS material
```

`backend/internal/adapter/gateway/e2e_python_test.go` drives the real server from Go when `ZTAX_E2E_PYTHON` names an interpreter with this package installed.

## Running it

```
pip install -e '.[dev]'
python -m pytest          # governance, codec, tools, classifiers, evaluation, RAG and more
python -m pytest --collect-only | tail -1   # the current test count (not -q: this repo's -q reporter prints per-file counts, not a total)
python -m ruff check .
python -m mypy src tests  # strict, nothing waived
```

`mypy` is strict with no waivers because the Gateway decides whether a call may proceed — a type error here is an authorization bug.

## The Tool Registry & Broker

`tool_broker.py` is the authorization gate for every tool call the AI plane
makes.  It extends the "control before content" shape of `governance.py` from
*use cases* to *tools* (Chapter 17 §13, §16).

```
src/ztax_gateway/
  tool_broker.py   ToolCatalog, authorise(), guarded(), AgentAudit
```

### Action classes

Five ordered classes, increasing in privilege:

| Class | Description |
|---|---|
| `READ` | Read-only; no side effects |
| `PREPARE` | Stages a change; does not commit it |
| `MUTATE` | Writes to a mutable store; requires an idempotency token if flagged |
| `COMMIT` | Finalises a prepared change; requires an idempotency token if flagged |
| `PRIVILEGED` | Refused unconditionally — same shape as A5 in `governance.py` |

`PRIVILEGED` cannot be registered in the `ToolCatalog`: `register()` rejects
it, so no catalog state can permit it.

### The check order

`authorise(catalog, provenance)` refuses before work happens, in decreasing
blast-radius order:

1. **Malformed context** — invalid provenance refused immediately.
2. **Kill switch** — global kill checked before per-tool, so a global kill never
   surfaces as `UNKNOWN_TOOL` during an incident.
3. **Registration** — unknown tools refused.
4. **Suspension** — a suspended tool keeps its registration (readable history).
5. **`PRIVILEGED`** — refused unconditionally before any ceiling is consulted.
6. **Action-class ceiling** — `COMMIT` is the maximum; `PRIVILEGED` is refused
   at step 5, not here.
7. **Scope verification** — the caller must hold *every* scope the tool declares.
8. **Idempotency token** — required for `MUTATE` / `COMMIT` tools flagged
   `idempotent=True`; missing token is refused rather than silently tolerated.
9. **Budget** — steps, duration, token cost, monetary cost; refused rather than
   downgraded.

### Tests

35 tests in `tests/test_tool_broker.py`.  Every refusal code is covered,
the `ToolProfile` and `ToolProvenance` immutability are verified, and the
`guarded()` helper is exercised for both the permit and the refusal path.

## What is not here

- **Any approved model provider.** `FakeRuntime` covers local development and CI, and `HostedRuntime` can reach a hosted model on synthetic data only (see "The hosted runtime"). Neither is an approved model. An approved provider requires Security/Lane C approval, written provider terms and vault credentials (ADR-0017 §2.5).
- **A proven end-to-end call.** No real call has been shown to travel screen, Go backend, Python gateway, hosted model, checked reply, evidence record and back to the screen.
- **Calibrated confidence.** Confidence is a fixed placeholder, not a measured score. The 54-case gold set is empty, so no pass rate exists.
- **Sealed evidence.** Evidence is private append-only storage: not sealed, not tamper-evident, with no retention period and no tenant reference yet (open decisions Q9 and Q3).
- **Temporal filtering in `rag.py`.** `KnowledgeBase` implements `TemporalMode.CURRENT` and `TemporalMode.AS_KNOWN_THEN` bitemporal filtering; `historical_context=True` returns `TemporalStatus.SUPERSEDED` chunks. 41 tests in `tests/test_rag_temporal_filter.py` cover these modes. What is not yet here: the embeddings-based upgrade (reserved for W2 lane L per the design notes in `rag.py`).
- **Production mTLS.** `ZTAX_GATEWAY_INSECURE_LOCAL=true` is accepted only in `development`. Any deployed cell requires mutual TLS (ADR-0006 §2.1).

## Demonstrating the AI boundary (playbook step 10)

See [EVIDENCE.md](EVIDENCE.md) for a one-page matrix of what is proven, what is not, and what is not yet built.

Run this one command from the `intelligence/` directory:

```
python tools/step10_demo.py
```

It runs the existing boundary proof tests and prints a status for each playbook
claim it defines — run `python tools/step10_demo.py --dry-run` to list them
all, or see `CLAIMS` in `tools/step10_demo.py` for the current set:

| Status | Meaning |
|---|---|
| `PASS` | Tests that prove the claim were executed and passed. |
| `PARTIAL` | Tests passed, but they prove less than the claim's full text — see that row's evidence for exactly what is and is not covered. |
| `FAIL` | At least one test failed; see the evidence column for names. |
| `NOT IMPLEMENTED` | No test exists yet for this claim (Go side not implemented yet). |
| `NOT RUN` | The tool or runtime needed to run the claim was unavailable. |

The base stack uses a fake runtime; no live model is connected on that path. (The live-demo overlay uses a hosted model on synthetic data only; neither is an approved model.) These checks show governance is independent of model output and payload content. They do not show that a real model resists injection.

Pass `--skip-go` to skip the Go rows (C8, C9), `--dry-run` to see every row without executing anything, or `--json` for machine-readable output.

## Health and metrics (optional)

Off by default: set `ZTAX_GATEWAY_HEALTH_ADDRESS` (`host:port`) to start a GET-only standard-library HTTP server on a daemon thread. Non-loopback hosts require `ZTAX_GATEWAY_HEALTH_ALLOW_NON_LOOPBACK=true` (otherwise start-up exits with code `2`).

| Endpoint | Purpose |
|---|---|
| `GET /healthz` | Returns `200 ok` while the process is serving. |
| `GET /readyz` | Returns `200 {"status":"ready"}` when configured, registry-loaded, and evidence folder is writable; otherwise `503 {"status":"not_ready","reason":"..."}` (`runtime_not_configured`, `evidence_not_writable`, or `shutting_down`). |
| `GET /metrics` | Returns Prometheus text exposition format (`ztax_gateway_*` counters, latency histogram, gauges, and info metric) with `Cache-Control: no-store`. |

What the numbers count (pinned by `tests/test_gateway_metrics.py` and `tests/test_health_server.py`): every call is counted in `ztax_gateway_calls_total`, including a call whose evidence write fails. Refusals that never reached the runtime are counted in the call and refusal counters but not in the latency histogram, which holds only calls that reached the runtime. A busy health port stops start-up with exit code `2` and a fixed message. `/metrics` has no login: keep it on loopback or behind network policy.

## Two records for each call, matched by invocation id

Each call that crosses the boundary leaves a record on both sides. The Python side is tested in this folder. The Go side below was **read from the Go source and not run** here.

| | Python Gateway | Go backend |
|---|---|---|
| Record | `InvocationEvidenceRecord`, plus linked `AnswerCheckedEvent`s | One row in `ztax.ai_transfer` (migration `000040_ai_transfer`) |
| Holds | Hashes of input and output, prompt hash, usage, guard results, outcome | Use case, region, data classes, risk tier, authority, profiles, outcome, reason, time. No input, prompt, model output or subject reference. |
| Written | Before the reply is returned. With the evidence file on, a failed write refuses the call. | Before the caller is answered. A completed call whose row cannot be written is not returned. |
| Key | `ai_invocation_id` | `invocation_id`, filled from the `ztax-invocation-id` trailer |

The two records match by joining on the invocation id. The Go row has the id only for a call that completed. The error path carries none, so a refused or failed call leaves a Go row with a NULL `invocation_id` that cannot be matched this way. With no Gateway configured, or no database store, the Go side writes a log line only. Both records are private append-only storage: not sealed, no retention period yet, and the Python record has no tenant reference yet.

Source (Go): `backend/internal/adapter/gateway/transfer.go`, `store_recorder.go`, `backend/migrations/000040_ai_transfer.up.sql`, and the recorder choice in `backend/cmd/ztax-core/main.go`.

## The rule that holds regardless

Nothing in `backend/` imports across into this directory, and nothing here imports anything fiscal. The first is guaranteed by Go and Python being different languages; the second is meant to be a CI gate, because the violation would arrive as a new import rather than as a new signature. **That gate is not in place today:** `.github/workflows/` holds only `CI.yml` and `deploy.yml`, and neither runs this directory's Python tests or an import check. Until a workflow does, run `python -m pytest`, `ruff` and `mypy` locally (see "Running it").

ADR-0007 §6 keeps extraction cheap precisely because no import reaches across a class boundary. That is what makes the W1 exit review a real choice rather than a formality.
