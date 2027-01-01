"""The Gateway's gRPC server: the far end of the Go/Python boundary.

One method, ``/ztax.gateway.v1.ModelGateway/Invoke``, carrying the JSON
messages of ``contracts/schemas/ai/gateway-call`` and ``gateway-reply``
(ADR-0006 §2.1; README.md, "The transport", records the codec). Every call
goes through the four steps ``service.guarded`` enforces, in this order:

    1. Decode the call and reconstruct the governance context. A message that
       is not a valid call is refused as a malformed context.
    2. ``authorise`` — refuse before the payload is touched.
    3. Run the routed model.
    4. Log the crossing with the redacted context (``guarded`` does this).

Refusals and failures leave as gRPC status codes, with the estate reason code
in the ``ztax-reason`` trailing metadata so the Go client can rebuild the exact
``errs.Error``. The status detail never carries the input or the output.

Transport security is mTLS (ADR-0006 §2.1). ``serve`` refuses to listen
without it unless the process is explicitly a local development Gateway.
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import logging
import math
import os
import sys
import threading
import time
from concurrent import futures
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any, Final, NoReturn

import grpc

from .change_summary_reply import CHANGE_SUMMARY_USE_CASE, shape_change_summary_fields
from .evidence_sink import EvidenceSink, LoggingEvidenceSink
from .explanation_reply import applies_to as explanation_applies_to
from .explanation_reply import shape_explanation_fields
from .fake_runtime import BASE_STACK_CANNED, FakeRuntime
from .gateway_metrics import GatewayMetrics
from .governance import (
    UNREGISTERED_USE_CASE,
    GovernanceRefusedError,
    Refusal,
    UseCase,
    UseCaseRegistry,
)
from .invocation_check_event import (
    AnswerCheckedEvent,
    CheckEventSink,
    CheckReason,
    LoggingCheckEventSink,
    Verdict,
)
from .invocation_evidence import (
    GuardrailResult,
    InvocationEvidenceBuilder,
    InvocationEvidenceRecord,
    InvocationOutcome,
    TokenPricing,
    UsageMetrics,
    _new_invocation_id,
)
from .production_gates import PromptProfileRegistry
from .provenance import AuthorityOutcome, Provenance, RiskTier
from .reply_checks import ReplyCheckError, check_input, run_reply_checks
from .runtime import (
    ModelRuntime,
    Result,
    Route,
    RoutingTable,
    RuntimeNotConfiguredError,
    RuntimeUnavailableError,
    UnconfiguredRuntime,
    UnroutedUseCaseError,
    check_result,
    token_count,
)
from .service import guarded
from .wire import Call, Reply, WireError, decode_call, encode_reply

log = logging.getLogger("ztax_gateway")

SERVICE = "ztax.gateway.v1.ModelGateway"
METHOD = "Invoke"
FULL_METHOD = f"/{SERVICE}/{METHOD}"
REASON_KEY = "ztax-reason"
# Trailing metadata that names the evidence record a call left behind: the
# ``ai_invocation_id`` of the PROPOSE or BLOCK record. It is set only when that record
# was written. It is a random UUID4 hex string and carries nothing from the caller. The
# reply body does not change; a client that ignores trailers sees the same bytes.
INVOCATION_ID_KEY = "ztax-invocation-id"

# The transport's own reason codes. Their Go twins are registered in
# backend/internal/adapter/gateway (ReasonGatewayNotConfigured,
# ReasonGatewayUnavailable).
REASON_NOT_CONFIGURED = "AI_GATEWAY_NOT_CONFIGURED"
REASON_UNAVAILABLE = "AI_GATEWAY_UNAVAILABLE"
# Fixed caller-facing details. Exception text never reaches the caller on any path
# that reports a malformed call, a runtime that is not configured, an unrouted use
# case, an unavailable runtime, a failed evidence write or a residency refusal: a
# runtime, a sink or a caller's own bytes can put provider, store or caller text in
# an exception, so each of these paths returns one of the constants below instead.
# A governance refusal returns the detail the governance check wrote; some of those
# details name the use case the caller sent (known gap, tracked separately).
DETAIL_CALL_MALFORMED = "call is malformed"
DETAIL_NOT_CONFIGURED = "model runtime is not configured"
DETAIL_RESIDENCY_REFUSED = "call is from a region this Gateway does not serve"
DETAIL_RUNTIME_UNAVAILABLE = "model runtime unavailable"
DETAIL_EVIDENCE_WRITE_FAILED = "evidence write failed"
# Detail of the BLOCK record written when a runtime raises an error the Gateway has no
# name for. Fixed text: the record never carries the exception's text or class name.
RECORD_DETAIL_UNEXPECTED_ERROR = "runtime raised an unexpected error"
# What the classification prompt tells a model to answer when no approved code fits. It is
# not an ontology node, so it is sent on as "no code" and never as a suggestion.
NO_CODE_ANSWER = "ontology:none"

# Most runtime calls that may be in flight at once when a runtime timeout is set.
# A call that times out leaves its worker running until the runtime returns, so
# the count includes abandoned workers: with every slot taken a new call fails
# closed at once instead of queueing behind a hung runtime.
RUNTIME_MAX_IN_FLIGHT: Final = 8
_RUNTIME_TIMED_OUT = "runtime: call timed out"
_RUNTIME_BUSY = "runtime: no free slot for a call"
_TOKEN_RUNTIME_BUSY: Final = "runtime_busy"
_RUNTIME_NO_WORKER = "runtime: a worker could not be started"

# PRIV-001 valid privacy class labels (P0 through P7).
_VALID_DATA_CLASSES: Final[frozenset[str]] = frozenset(f"P{i}" for i in range(8))


@dataclass(frozen=True)
class GatewayError(Exception):
    """A call the Gateway will not complete, as a status and a reason."""

    code: grpc.StatusCode
    reason: str
    detail: str
    # The ``ai_invocation_id`` of the evidence record written for this call. None when no
    # record exists: a call that could not be decoded, or a sink that failed to write.
    invocation_id: str | None = None


class RecordedId:
    """Receives the id of the evidence record a call wrote, whatever way the call ends.

    ``invoke_with_id`` fills it for every path that wrote a record, including the one
    where it re-raises the runtime's own error (which cannot carry an id). ``value``
    stays None while no record has been written.
    """

    __slots__ = ("value",)

    def __init__(self) -> None:
        self.value: str | None = None


_REFUSAL_STATUS = {r: grpc.StatusCode.PERMISSION_DENIED for r in Refusal}
_REFUSAL_STATUS[Refusal.MALFORMED_CONTEXT] = grpc.StatusCode.INVALID_ARGUMENT

_NS_PER_MS: Final = 1_000_000


def _monotonic_ns() -> int:
    """The clock the usage latency is measured with.

    A module-level function so a test can replace it and never has to sleep.
    """
    return time.monotonic_ns()


class _CallTiming:
    """What one runtime call left behind for the evidence record.

    ``ms`` is the whole milliseconds the call took, set when it ends however it ends.
    ``input_tokens`` and ``output_tokens`` are the provider's counts, set only after
    a result came back and only when each is a valid count; None otherwise. Counts
    only: no text from the result is ever kept here.
    """

    __slots__ = ("input_tokens", "ms", "output_tokens")

    def __init__(self) -> None:
        self.ms = 0
        self.input_tokens: int | None = None
        self.output_tokens: int | None = None


class _UnexpectedRuntimeError(Exception):
    """Carries an error the runtime raised that the Gateway has no name for.

    Private to this module: ``_run`` raises it (outside its ``except`` block) so that
    ``invoke_with_id`` can write one BLOCK record, then re-raises ``original`` exactly
    as before. It has no message of its own.
    """

    def __init__(self, original: Exception) -> None:
        super().__init__()
        self.original = original


# Errors the runtime path may raise on purpose; each has its own handling in
# ``invoke_with_id``. Anything else that is an ``Exception`` is "unexpected".
_EXPECTED_RUNTIME_FAILURES: Final = (
    GovernanceRefusedError,
    GatewayError,
    RuntimeNotConfiguredError,
    RuntimeUnavailableError,
    UnroutedUseCaseError,
)


class Gateway:
    """The Gateway's request handling, independent of the transport."""

    def __init__(
        self,
        registry: UseCaseRegistry,
        routes: RoutingTable,
        runtime: ModelRuntime,
        region: str,
        ai_train_version: str,
        *,
        evidence_sink: EvidenceSink | None = None,
        kill_state_path: Path | None = None,
        prompt_profile_registry: PromptProfileRegistry | None = None,
        check_event_sink: CheckEventSink | None = None,
        runtime_timeout_seconds: float | None = None,
        token_pricing: TokenPricing | None = None,
        metrics: GatewayMetrics | None = None,
    ) -> None:
        if not region or not ai_train_version:
            raise ValueError("gateway: a Gateway names its region and its AI train version")
        if runtime_timeout_seconds is not None and not _valid_timeout(runtime_timeout_seconds):
            raise ValueError("gateway: runtime_timeout_seconds must be None or a positive number")
        self._registry = registry
        self._routes = routes
        self._runtime = runtime
        self._region = region
        self._train = ai_train_version
        # Ch.17 §21: default to the structured-log sink; callers may inject
        # InMemoryEvidenceSink in tests for direct record assertions. The optional file
        # sink is chosen by gateway_factory.build_gateway, never here.
        self._evidence_sink: EvidenceSink = evidence_sink or LoggingEvidenceSink()
        # WP5: optional registry for resolving prompt labels to PromptProfile hashes.
        self._prompt_registry: PromptProfileRegistry | None = prompt_profile_registry
        # WP5: sink for AnswerCheckedEvents; defaults to the logging sink.
        self._check_event_sink: CheckEventSink = check_event_sink or LoggingCheckEventSink()
        # Live kill switch (AI-09): the registry file is re-read on every call and
        # parsed only when its bytes change. None disables it (tests, embedding).
        self._kill_state_path = kill_state_path
        # None keeps the runtime call synchronous on the caller's thread. When set,
        # the call runs in a daemon worker thread bounded by ``_runtime_slots``.
        self._runtime_timeout = runtime_timeout_seconds
        # Explicit per-1,000-token prices, or None: with None the cost stays 0.0.
        self._token_pricing = token_pricing
        self._runtime_slots = threading.BoundedSemaphore(RUNTIME_MAX_IN_FLIGHT)
        self._kill_lock = threading.Lock()
        self._kill_digest: str | None = None
        self._kill_by_file: set[str] = set()
        self._global_kill_by_file = False
        self._metrics: GatewayMetrics = (
            metrics
            if metrics is not None
            else GatewayMetrics(
                registered_use_cases=registry.ids(),
                ai_train=ai_train_version,
                runtime_kind=_runtime_kind_name(runtime),
                pricing_configured=token_pricing is not None,
                slots_in_use_fn=self._slots_in_use,
                killed_fn=lambda: self._registry.global_kill_engaged,
            )
        )

    @property
    def metrics(self) -> GatewayMetrics:
        """In-memory metrics aggregator for this Gateway."""
        return self._metrics

    def _slots_in_use(self) -> int:
        available = int(getattr(self._runtime_slots, "_value", RUNTIME_MAX_IN_FLIGHT))
        return max(0, RUNTIME_MAX_IN_FLIGHT - available)

    def _observe_record(self, record: InvocationEvidenceRecord) -> None:
        try:
            self._metrics.observe_record(record)
        except Exception:
            log.warning("gateway: metrics observer failed")

    def _observe_check_block(self, reason: CheckReason) -> None:
        try:
            self._metrics.observe_check_block(reason)
        except Exception:
            log.warning("gateway: metrics observer failed")

    def _observe_runtime_error(self, kind: str) -> None:
        try:
            self._metrics.observe_runtime_error(kind)
        except Exception:
            log.warning("gateway: metrics observer failed")

    def _observe_explanation(self, fields: dict[str, str]) -> None:
        """Count one explanation outcome: its status and the fixed reason code the guard set."""
        try:
            self._metrics.observe_explanation(
                fields.get("status", ""), fields.get("reason_code", "")
            )
        except Exception:
            log.warning("gateway: metrics observer failed")

    def record_answer_check(
        self,
        invocation_id: str,
        verdict: Verdict,
        reason_code: CheckReason,
        validator_version: str,
    ) -> None:
        """Append one :class:`AnswerCheckedEvent` to the check-event sink (WP5).

        Builds the event from the supplied fields and writes it to
        ``self._check_event_sink``.  Never edits the original evidence record.

        Parameters
        ----------
        invocation_id:
            The ``ai_invocation_id`` from the original evidence record.
        verdict:
            The check conclusion (:class:`~ztax_gateway.invocation_check_event.Verdict`).
        reason_code:
            Why the verdict was reached (:class:`~ztax_gateway.invocation_check_event.CheckReason`).
        validator_version:
            The version string of the validator that ran (e.g. ``"explanation_guard@1"``).
        """
        from datetime import UTC, datetime

        event = AnswerCheckedEvent(
            evidence_id=invocation_id,
            verdict=verdict,
            reason_code=reason_code,
            validator_version=validator_version,
            created_at=datetime.now(UTC),
        )
        self._check_event_sink.write_check_event(event)

    def invoke(self, data: bytes) -> bytes:
        """Run one call and return the encoded reply.

        Delegates to :meth:`invoke_with_id`, so the two entry points cannot
        diverge: every refusal, record and error is produced in one place.
        """
        return self.invoke_with_id(data)[0]

    @staticmethod
    def _decode(data: bytes) -> Call:
        """Decode a call, or raise a GatewayError with a fixed detail.

        The WireError is swallowed inside the ``with`` and the GatewayError is
        raised after it, so the error handed to the transport has no
        ``__cause__`` and no ``__context__``: nothing in it can lead back to the
        caller's bytes (the wire messages echo JSON errors and caller values).
        """
        call: Call | None = None
        with contextlib.suppress(WireError):
            call = decode_call(data)
        if call is None:
            raise GatewayError(
                grpc.StatusCode.INVALID_ARGUMENT,
                Refusal.MALFORMED_CONTEXT.value,
                DETAIL_CALL_MALFORMED,
            )
        return call

    def invoke_with_id(
        self, data: bytes, *, recorded: RecordedId | None = None
    ) -> tuple[bytes, str | None]:
        """Run one call and also return the ``ai_invocation_id`` for check events.

        Returns ``(reply_bytes, invocation_id)``. A call that does not succeed raises, and
        the id of the BLOCK record it left behind is on ``GatewayError.invocation_id``
        (and in ``recorded``, which also covers the runtime's own error that is re-raised
        as it is). The id is made once, right after the call is decoded, and is the id of
        the record that is written. When no record exists (a call that cannot be
        decoded, or a sink that failed to write) there is no id. Each call's id is local
        to that call; this method is safe to call concurrently.
        """
        if recorded is not None:
            recorded.value = None  # a reused slot never keeps the previous call's id
        call = self._decode(data)
        ledger = recorded if recorded is not None else RecordedId()
        invocation_id = _new_invocation_id()

        g = call.governance
        route: Route | None
        try:
            route = self._routes.route(g.use_case)
        except UnroutedUseCaseError:
            route = None
        unrouted = "unrouted"
        provenance = Provenance(
            use_case=g.use_case,
            model_profile=route.model_profile if route else unrouted,
            provider_profile=route.provider_profile if route else unrouted,
            prompt_profile=route.prompt_profile if route else unrouted,
            region=g.region,
            data_class=g.highest_data_class(),
            risk_tier=g.risk_tier,
            authority_outcome=g.authority_outcome,
            ai_train_version=self._train,
            data_classes=g.data_classes,
        )

        # What a refusal record may hold. A use-case id the registry does not know is
        # whatever the caller sent, and so is the region of a call from another cell:
        # neither is copied into the evidence record (the record names this cell's own
        # region instead, the place that took the decision).
        refusal_provenance = provenance
        if self._registry.get(g.use_case) is None:
            refusal_provenance = replace(refusal_provenance, use_case=UNREGISTERED_USE_CASE)

        if g.region != self._region:
            # ADR-0006 §2.8: residency is per cell. A call from another cell's
            # region has reached the wrong Gateway, whatever the use case
            # permits. The detail is fixed text: it names neither region.
            ledger.value = self._seal_block(
                replace(refusal_provenance, region=self._region),
                call.input,
                refusal_code=Refusal.RESIDENCY_REFUSED.value,
                invocation_id=invocation_id,
            )
            raise GatewayError(
                grpc.StatusCode.PERMISSION_DENIED,
                Refusal.RESIDENCY_REFUSED.value,
                DETAIL_RESIDENCY_REFUSED,
                ledger.value,
            )

        timing = _CallTiming()

        def work(_: UseCase) -> Reply:
            if route is None:
                raise UnroutedUseCaseError("use case has no route")
            return self._run(route, call, timing)

        # Ch.17 §21: produce exactly one tamper-evident evidence record per
        # invocation, written to the sink *before* the reply bytes are returned.
        self._refresh_kill_state()

        # S4-A: input injection screen — before the runtime is called.
        # A BLOCK verdict writes a BLOCK evidence record and a check event,
        # then raises GatewayError(UNAVAILABLE) so no reply is returned.
        try:
            check_input(call)
        except ReplyCheckError as _inp_exc:
            ledger.value = self._seal_block(
                provenance,
                call.input,
                refusal_code=REASON_UNAVAILABLE,
                invocation_id=invocation_id,
            )
            self._observe_check_block(_inp_exc.reason)
            if ledger.value is not None:
                try:
                    from datetime import UTC, datetime

                    from .invocation_check_event import AnswerCheckedEvent

                    self._check_event_sink.write_check_event(
                        AnswerCheckedEvent(
                            evidence_id=ledger.value,
                            verdict=Verdict.BLOCK,
                            reason_code=_inp_exc.reason,
                            validator_version="gateway_checks@1",
                            created_at=datetime.now(UTC),
                        )
                    )
                except Exception:
                    pass  # check event is best-effort; never raise
            raise GatewayError(
                grpc.StatusCode.UNAVAILABLE,
                REASON_UNAVAILABLE,
                DETAIL_RUNTIME_UNAVAILABLE,
                ledger.value,
            ) from _inp_exc

        # The two "not configured" failures are recorded in flags and handled
        # after the try statement, so the error raised for the caller is not
        # raised inside an ``except`` block and carries no ``__context__``.
        not_configured = False
        no_route = False
        unexpected: Exception | None = None
        try:
            reply = guarded(self._registry, provenance, work)
        except GovernanceRefusedError as refusal:
            # Governance refused: seal a BLOCK record so the refusal is
            # auditable, then re-raise as a GatewayError for the transport.
            caller_err = GatewayError(
                _REFUSAL_STATUS[refusal.refusal], refusal.refusal.value, refusal.detail
            )
            ledger.value = self._seal_block(
                refusal_provenance,
                call.input,
                refusal_code=refusal.refusal.value,
                original_error=caller_err,
                invocation_id=invocation_id,
            )
            raise _with_id(caller_err, ledger.value) from refusal
        except RuntimeNotConfiguredError:
            # Gap 1: the cell has no approved runtime.
            not_configured = True
        except UnroutedUseCaseError:
            # Gap 2: a deployment defect - the registry permits what routing
            # cannot serve.
            no_route = True
        except RuntimeUnavailableError as exc:
            ledger.value = self._seal_block(
                provenance,
                call.input,
                refusal_code=REASON_UNAVAILABLE,
                latency_ms=timing.ms,
                invocation_id=invocation_id,
            )
            # S4-B/D: if the refusal came from a reply check, write a targeted
            # check event (best-effort, never raising).
            if isinstance(exc, ReplyCheckError):
                self._observe_check_block(exc.reason)
            else:
                # A runtime may name its failure with a fixed token (provider_429,
                # truncated ...); without one the kind stays "unavailable".
                self._observe_runtime_error(exc.token or "unavailable")
            if isinstance(exc, ReplyCheckError) and ledger.value is not None:
                try:
                    from datetime import UTC, datetime

                    from .invocation_check_event import AnswerCheckedEvent

                    self._check_event_sink.write_check_event(
                        AnswerCheckedEvent(
                            evidence_id=ledger.value,
                            verdict=Verdict.BLOCK,
                            reason_code=exc.reason,
                            validator_version="gateway_checks@1",
                            created_at=datetime.now(UTC),
                        )
                    )
                except Exception:
                    pass  # best-effort
            # A busy refusal alone is sent as RESOURCE_EXHAUSTED so the core can tell "all
            # slots taken, try again" from a provider failure. The reason and the detail
            # text are the same as for every other runtime failure.
            status = (
                grpc.StatusCode.RESOURCE_EXHAUSTED
                if exc.token == _TOKEN_RUNTIME_BUSY
                else grpc.StatusCode.UNAVAILABLE
            )
            raise GatewayError(
                status,
                REASON_UNAVAILABLE,
                DETAIL_RUNTIME_UNAVAILABLE,
                ledger.value,
            ) from exc
        except _UnexpectedRuntimeError as failure:
            # ADR-0006 §2.7: the crossing is evidenced even when the runtime fails in a
            # way nobody named. Handled after the try statement.
            unexpected = failure.original
        if not_configured or no_route:
            self._observe_runtime_error("unrouted" if no_route else "not_configured")
            self._refuse_not_configured(
                provenance, call, ledger, invocation_id, no_route=no_route
            )
        if unexpected is not None:
            self._observe_runtime_error("unexpected")
            # One BLOCK record, the same shape as the runtime-unavailable one (verdict
            # AI_GATEWAY_UNAVAILABLE) with a fixed detail and no exception text. If the
            # sink fails here the failure is logged and the error below is unchanged.
            ledger.value = self._seal_block(
                provenance,
                call.input,
                refusal_code=REASON_UNAVAILABLE,
                detail=RECORD_DETAIL_UNEXPECTED_ERROR,
                latency_ms=timing.ms,
                invocation_id=invocation_id,
            )
            # The caller sees exactly what it saw before this record existed: the
            # original error (the transport turns it into UNAVAILABLE / "internal error").
            raise unexpected

        # Successful invocation: seal a PROPOSE record (the authority-derived
        # default) and write it to the sink before encode_reply is called.
        ledger.value = self._seal_success(
            provenance,
            call.input,
            reply,
            latency_ms=timing.ms,
            input_tokens=timing.input_tokens,
            output_tokens=timing.output_tokens,
            invocation_id=invocation_id,
        )
        # S4-D: write a PASS check event (best-effort, never raising).
        try:
            from datetime import UTC, datetime

            from .invocation_check_event import AnswerCheckedEvent

            self._check_event_sink.write_check_event(
                AnswerCheckedEvent(
                    evidence_id=ledger.value,
                    verdict=Verdict.PASS,
                    reason_code=CheckReason.CHECKS_PASSED,
                    validator_version="gateway_checks@1",
                    created_at=datetime.now(UTC),
                )
            )
        except Exception:
            pass  # best-effort
        return encode_reply(reply), ledger.value

    def _refuse_not_configured(
        self,
        provenance: Provenance,
        call: Call,
        ledger: RecordedId,
        invocation_id: str,
        *,
        no_route: bool,
    ) -> NoReturn:
        """Seal a BLOCK record, then raise UNIMPLEMENTED / AI_GATEWAY_NOT_CONFIGURED.

        Called outside any ``except`` block. The detail is a fixed constant:
        the runtime's own text (which a custom runtime chooses) is never used.
        For an unrouted use case the missing route is logged for the operator
        (use case id only), since the caller cannot be told.
        """
        if no_route:
            log.error(
                "gateway: registered use case without a route",
                extra={"use_case": call.governance.use_case},
            )
        caller_err = GatewayError(
            grpc.StatusCode.UNIMPLEMENTED, REASON_NOT_CONFIGURED, DETAIL_NOT_CONFIGURED
        )
        ledger.value = self._seal_block(
            provenance,
            call.input,
            refusal_code=REASON_NOT_CONFIGURED,
            original_error=caller_err,
            invocation_id=invocation_id,
        )
        raise _with_id(caller_err, ledger.value)

    def _refresh_kill_state(self) -> None:
        """Bring the registry's kill state in line with the registry file.

        Reads ONLY ``killed`` and ``global_kill``; ``suspended``, authority, risk
        tier and data classes stay as ``load_config`` set them. Fails closed: a
        file that cannot be read or parsed engages the global kill ("kill state
        unreadable") until a later read parses cleanly. Runs before ``guarded``,
        so a kill takes effect on the next call and never reaches the runtime.
        """
        if self._kill_state_path is None:
            return
        with self._kill_lock:
            try:
                raw = self._kill_state_path.read_bytes()
            except OSError:
                self._kill_digest = None  # re-parse as soon as it is readable again
                self._apply_kill_state(None)
                return
            digest = hashlib.sha256(raw).hexdigest()
            if digest == self._kill_digest:
                return
            self._kill_digest = digest
            self._apply_kill_state(_parse_kill_state(raw))

    def _apply_kill_state(self, state: tuple[bool, frozenset[str]] | None) -> None:
        """Apply parsed kill state (None = unreadable). Kills first, releases last."""
        if state is None and not self._global_kill_by_file:
            log.error("gateway: kill state unreadable; global kill engaged")
        want_global = state is None or state[0]
        want_killed = state[1] if state is not None else frozenset()
        if want_global and not self._registry.global_kill_engaged:
            self._registry.engage_global_kill()
            self._global_kill_by_file = True
        for use_case_id in want_killed - self._kill_by_file:
            self._registry.kill(use_case_id)
        for use_case_id in self._kill_by_file - want_killed:
            self._registry.revive(use_case_id)
        self._kill_by_file = set(want_killed)
        if not want_global and self._global_kill_by_file:
            self._registry.release_global_kill()
            self._global_kill_by_file = False

    def _call_runtime(self, route: Route, call: Call) -> Result:
        """Run the runtime, within ``runtime_timeout_seconds`` when one is set.

        Without a timeout this is the plain synchronous call. With one, the call
        runs in a daemon thread (so a hung runtime cannot keep the process alive
        at exit) and the number of runtime calls in flight is capped at
        ``RUNTIME_MAX_IN_FLIGHT``. It fails closed with RuntimeUnavailableError
        when no slot is free (no queueing), when the thread cannot start, and on
        timeout. A result that arrives after the timeout is dropped: nothing
        reads it, so it is never sealed or returned. Anything the runtime raises
        (any ``BaseException``) is stored by the worker and re-raised, the same
        object, by the waiting thread, as in the no-timeout mode; it never reaches
        ``threading.excepthook``.

        A slot is released exactly once per acquire: by the worker when the runtime
        returns, or at once if the worker could not be started.
        """
        timeout = self._runtime_timeout
        if timeout is None:
            return self._runtime.run(route, call)
        if not self._runtime_slots.acquire(blocking=False):
            # Named like the provider failures: one warning line with a fixed token, and the
            # same token as the runtime-errors metric kind. No input or subject is logged.
            log.warning("runtime_failure token=%s", _TOKEN_RUNTIME_BUSY)
            raise RuntimeUnavailableError(_RUNTIME_BUSY, token=_TOKEN_RUNTIME_BUSY)
        # Everything from here until the worker thread has really started is inside
        # the try statement, so ANY failure releases the slot, once. After the
        # thread has started the slot belongs to the worker: its ``finally``
        # releases it when the runtime returns, and nothing here may free it earlier.
        slot_released: threading.Lock | None = None
        thread: threading.Thread | None = None
        done_event: threading.Event
        outcome: list[Result | BaseException] = []
        start_failed = False
        try:
            # Taken (and never given back) by whoever releases the slot first, so
            # the worker and a failure path can never both release it.
            lock = threading.Lock()
            slot_released = lock
            done_event = threading.Event()
            outcome = []

            def release_slot() -> None:
                if lock.acquire(blocking=False):
                    self._runtime_slots.release()

            def worker() -> None:
                try:
                    try:
                        outcome.append(self._runtime.run(route, call))
                    except BaseException as exc:  # re-raised by the waiting thread, same object
                        outcome.append(exc)
                    done_event.set()
                finally:
                    release_slot()

            thread = threading.Thread(target=worker, name="ztax-gateway-runtime", daemon=True)
            thread.start()
        except BaseException as exc:
            if thread is not None and thread.ident is not None:
                # The worker thread began running: it owns the slot now.
                pass
            elif slot_released is None:
                # Not even the lock exists, so no worker can: release directly.
                self._runtime_slots.release()
            elif slot_released.acquire(blocking=False):
                # No worker ever ran: release, once.
                self._runtime_slots.release()
            if not isinstance(exc, Exception):
                raise  # KeyboardInterrupt, SystemExit: not ours to turn into a refusal
            start_failed = True
        # Raised after the except block, so it carries no __context__ (the error
        # from the failed start can hold OS text).
        if start_failed:
            raise RuntimeUnavailableError(_RUNTIME_NO_WORKER)
        if not done_event.wait(timeout):
            raise RuntimeUnavailableError(_RUNTIME_TIMED_OUT)
        result = outcome[0]
        if isinstance(result, BaseException):
            raise result
        return result

    def _run(self, route: Route, call: Call, timing: _CallTiming | None = None) -> Reply:
        """Run the routed model and shape its reply.

        ``timing`` receives the whole milliseconds spent in :meth:`_call_runtime`
        (including a wait for a slot or for the timeout), however that call ends.
        An ``Exception`` the Gateway has no name for, from the runtime or from the
        output check, is logged once by class name only and re-raised wrapped in a
        private error so the caller can write one evidence record for it.
        """
        unexpected: Exception  # set only by the except block below
        try:
            started = _monotonic_ns()
            try:
                result = self._call_runtime(route, call)
            finally:
                if timing is not None:
                    timing.ms = max(0, (_monotonic_ns() - started) // _NS_PER_MS)
            check_result(call.kind, result)
            # S4-B: reply checks — after check_result, before Reply is built.
            # ReplyCheckError is a RuntimeUnavailableError subclass and therefore
            # in _EXPECTED_RUNTIME_FAILURES; it propagates to invoke_with_id's
            # RuntimeUnavailableError handler which writes the BLOCK record.
            run_reply_checks(result, call.kind)
            if timing is not None:
                # Counts only, each checked here too: a runtime may return anything.
                timing.input_tokens = token_count(result.input_tokens)
                timing.output_tokens = token_count(result.output_tokens)
            # An explanation carries the Gateway's own status, run through the guard on the
            # rows the core sent, and a page-change summary carries it after its safety
            # checker; every other reply keeps the runtime's fields as they are.
            if call.governance.use_case == CHANGE_SUMMARY_USE_CASE:
                fields = shape_change_summary_fields(result.fields, call.input)
            elif explanation_applies_to(call):
                fields = shape_explanation_fields(
                    result.fields, call.input, call.governance.use_case
                )
            else:
                fields = dict(result.fields or {})
            if explanation_applies_to(call):
                self._observe_explanation(fields)
            # A summary reply carries only the checked fields: the model's free text,
            # payload and code never pass, because nothing checks them.
            unchecked = call.governance.use_case != CHANGE_SUMMARY_USE_CASE
            proposed_code = result.proposed_code if unchecked else ""
            # A model may add a capital letter or a full stop to the same answer.
            if proposed_code.lower().rstrip(".") == NO_CODE_ANSWER:
                proposed_code = ""
            return Reply(
                model_profile=route.model_profile,
                provider_profile=route.provider_profile,
                prompt_profile=route.prompt_profile,
                ai_train_version=self._train,
                text=result.text if unchecked else "",
                payload=result.payload if unchecked else "",
                fields=fields,
                proposed_code=proposed_code,
                confidence=result.confidence,
            )
        except _EXPECTED_RUNTIME_FAILURES:
            raise
        except Exception as exc:
            # Class name only: the text and traceback can carry provider text.
            log.error(
                "gateway: runtime raised an unexpected error error_type=%s",
                type(exc).__name__,
                extra={"error_type": type(exc).__name__},
            )
            unexpected = exc
        # Raised after the except block, so it carries no __context__ or __cause__.
        raise _UnexpectedRuntimeError(unexpected)

    # ------------------------------------------------------------------
    # Evidence helpers (Ch.17 §21)
    # ------------------------------------------------------------------

    def _seal_success(
        self,
        provenance: Provenance,
        input_bytes: bytes,
        reply: Reply,
        *,
        latency_ms: int = 0,
        input_tokens: int | None = None,
        output_tokens: int | None = None,
        invocation_id: str | None = None,
    ) -> str:
        """Build and write a successful-invocation evidence record.

        The outcome is derived from the authority outcome so that the
        evidence vocabulary (PROPOSE / PRIORITIZE / REVIEW / …) matches
        what the governed context declared.

        WP5 (Decision D-09): the prompt content hash is set here — only when
        the call actually reaches the model runtime.  BLOCK records (refused or
        killed before the runtime) must never carry the hash, because evidence
        must not claim a prompt was used when it was not.

        Returns the ``ai_invocation_id`` of the sealed record so the caller can
        emit a linked check event without touching shared state. When the sink fails
        the record does not exist and this raises instead: no id is ever returned for it.
        """
        outcome = InvocationOutcome.from_authority_outcome(provenance.authority_outcome)
        builder = InvocationEvidenceBuilder(
            provenance=provenance,
            invocation_outcome=outcome,
            registry=self._registry,
            ai_invocation_id=invocation_id,
        )
        builder.set_input(input_bytes)
        # Serialise the reply to bytes for the output hash; this is the same
        # canonical form the Go caller will receive, so the hash is verifiable.
        reply_bytes = encode_reply(reply)
        builder.set_output(reply_bytes)
        builder.add_guardrail(GuardrailResult("governance.authority", "PASS"))
        # Latency is measured here. Tokens are the provider's own counts when it gave
        # valid ones, else 0. Cost is computed only when prices were configured and
        # both counts are present, else 0.0: no price is ever assumed.
        cost = 0.0
        pricing = self._token_pricing
        if pricing is not None and input_tokens is not None and output_tokens is not None:
            cost = pricing.cost_usd(input_tokens, output_tokens)
        builder.set_usage(
            UsageMetrics(
                latency_ms=latency_ms,
                input_tokens=input_tokens or 0,
                output_tokens=output_tokens or 0,
                monetary_cost_usd=cost,
            )
        )
        # WP5 Part A: resolve the route's prompt label to a PromptProfile and
        # set the content hash on the builder.  No registry or no matching
        # profile: leave the hash None and log one warning; never fail the call.
        if self._prompt_registry is not None:
            profile = self._prompt_registry.get(provenance.prompt_profile)
            if profile is not None:
                builder.set_prompt_content_hash(profile.content_hash)
            else:
                log.warning(
                    "gateway: no PromptProfile for label %r; prompt_content_hash will be None",
                    provenance.prompt_profile,
                )
        record = builder.build()
        self._write_sink(record)
        return record.ai_invocation_id

    def _seal_block(
        self,
        provenance: Provenance,
        input_bytes: bytes,
        *,
        refusal_code: str,
        original_error: GatewayError | None = None,
        detail: str = "",
        latency_ms: int = 0,
        invocation_id: str | None = None,
    ) -> str | None:
        """Build and write a BLOCK evidence record for a governance refusal.

        Returns the ``ai_invocation_id`` of the record, or None when the sink failed and
        the record does not exist.

        A BLOCK record has no output hash (rule 5: a blocked invocation
        produced no output).  The builder skips the governance gate for BLOCK
        records because the refusal is exactly what we are recording.

        Parameters
        ----------
        original_error:
            When set, a sink failure must NOT replace the caller's error; the
            original GatewayError is re-raised instead (Gap 4).  Pass None
            only for paths (residency, RuntimeUnavailable) that already own
            the final error at the call site.
        """
        builder = InvocationEvidenceBuilder(
            provenance=provenance,
            invocation_outcome=InvocationOutcome.BLOCK,
            registry=self._registry,
            ai_invocation_id=invocation_id,
        )
        builder.set_input(input_bytes)
        builder.add_guardrail(GuardrailResult("governance.authority", refusal_code, detail))
        # Latency is set only for a call that reached the runtime; a refusal before
        # it keeps the zero default. Tokens and cost are never populated here.
        builder.set_usage(UsageMetrics(latency_ms=latency_ms))
        record = builder.build()
        written = self._write_sink_block(record, original_error=original_error)
        return record.ai_invocation_id if written else None

    def _write_sink_block(
        self,
        record: InvocationEvidenceRecord,
        *,
        original_error: GatewayError | None,
    ) -> bool:
        """Write a BLOCK record to the sink. Returns True when it was written.

        Gap 4: if the sink raises while recording a refusal or a runtime
        failure, the caller's error must not be replaced.  Log the sink
        failure and re-raise *original_error* when one is provided; otherwise
        fall through to the UNAVAILABLE path (residency / runtime-failure own
        their error at the call site and set original_error=None).
        """
        failed = False
        # Count the call before the write: a call whose record cannot be written
        # still happened, and it is the one an operator most needs to see.
        self._observe_record(record)
        try:
            self._evidence_sink.write(record)
        except Exception as exc:
            # Class name only: the exception text and traceback can carry
            # provider or store text, which must not reach the logs.
            log.error(
                "gateway: evidence sink write failed (BLOCK record)",
                extra={
                    "use_case": record.caller_security_context_ref,
                    "error_type": type(exc).__name__,
                },
            )
            failed = True
        # Raised after the except block, so the sink's exception is not attached
        # to the caller's error as its ``__context__``.
        if failed and original_error is not None:
            raise original_error from None
        # residency / runtime-failure paths: the caller raises after us,
        # so simply return; the caller raises the right error.
        return not failed

    def _write_sink(self, record: InvocationEvidenceRecord) -> None:
        """Write a PERMIT record to the sink.

        Ch.17 §21 fail-closed: if the sink raises on a *permitted* call, do
        not return the reply.  Log the failure and surface it through the
        existing runtime-failure error path with no new reason code
        (StatusCode.UNAVAILABLE, REASON_UNAVAILABLE).
        """
        self._observe_record(record)  # counted even if the write below fails
        try:
            self._evidence_sink.write(record)
        except Exception as exc:
            log.error(
                "gateway: evidence sink write failed",
                extra={
                    "use_case": record.caller_security_context_ref,
                    "error_type": type(exc).__name__,
                },
            )
            raise GatewayError(
                grpc.StatusCode.UNAVAILABLE, REASON_UNAVAILABLE, DETAIL_EVIDENCE_WRITE_FAILED
            ) from exc


def _valid_timeout(value: object) -> bool:
    """True for a positive, finite int or float (not a bool) that a wait can take.

    The upper bound is ``threading.TIMEOUT_MAX``: a larger value would be accepted
    here and then raise OverflowError when the wait starts. Never raises: an int too
    large for a float (``10**400``), or a subclass that raises, is simply not valid.
    """
    try:
        if isinstance(value, bool) or not isinstance(value, int | float):
            return False
        as_float = float(value)
        return math.isfinite(as_float) and 0 < as_float <= threading.TIMEOUT_MAX
    except Exception:
        # Anything odd (a subclass whose __float__ or __class__ raises, an int too
        # large for a float, ...) is simply not a valid timeout.
        return False


def _with_id(err: GatewayError, invocation_id: str | None) -> GatewayError:
    """``err`` with the id of the record written for it; ``err`` itself when none was."""
    return err if invocation_id is None else replace(err, invocation_id=invocation_id)


def _abort(context: grpc.ServicerContext, err: GatewayError) -> NoReturn:
    trailer = [(REASON_KEY, err.reason)]
    if err.invocation_id is not None:
        trailer.append((INVOCATION_ID_KEY, err.invocation_id))
    context.set_trailing_metadata(tuple(trailer))
    context.abort(err.code, err.detail)
    raise AssertionError("unreachable: abort raises")


def handler(gateway: Gateway) -> grpc.GenericRpcHandler:
    """The generic handler for the one method. Requests and responses are the
    raw JSON bytes; the codec is ``wire``."""

    def invoke(request: bytes, context: grpc.ServicerContext) -> bytes:
        recorded = RecordedId()
        try:
            reply, invocation_id = gateway.invoke_with_id(request, recorded=recorded)
        except GatewayError as err:
            _abort(context, err)
        except Exception as exc:
            # The class name is in the message itself, so a plain log format shows it. Never
            # the text or the traceback: both can carry provider text.
            log.error(
                "gateway: unhandled error error_type=%s",
                type(exc).__name__,
                extra={"error_type": type(exc).__name__},
            )
            _abort(
                context,
                GatewayError(
                    grpc.StatusCode.UNAVAILABLE,
                    REASON_UNAVAILABLE,
                    "internal error",
                    recorded.value,
                ),
            )
        if invocation_id is not None:
            context.set_trailing_metadata(((INVOCATION_ID_KEY, invocation_id),))
        return reply

    return grpc.method_handlers_generic_handler(
        SERVICE, {METHOD: grpc.unary_unary_rpc_method_handler(invoke)}
    )


@dataclass(frozen=True)
class TLS:
    """The server's mTLS material. Client certificates are required."""

    cert_chain: bytes
    private_key: bytes
    client_ca: bytes


def serve(
    gateway: Gateway,
    address: str,
    tls: TLS | None,
    *,
    insecure_local: bool = False,
    max_workers: int = 16,
) -> tuple[grpc.Server, int]:
    """Start a server and return it with the port it bound. Without TLS it
    refuses to listen unless ``insecure_local`` says this is a development
    Gateway."""
    if tls is None and not insecure_local:
        raise ValueError("gateway: refusing to serve without mTLS (ADR-0006 §2.1)")
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=max_workers))
    server.add_generic_rpc_handlers((handler(gateway),))
    if tls is not None:
        creds = grpc.ssl_server_credentials(
            [(tls.private_key, tls.cert_chain)],
            root_certificates=tls.client_ca,
            require_client_auth=True,
        )
        port = server.add_secure_port(address, creds)
    else:
        port = server.add_insecure_port(address)
    if port == 0:
        raise OSError(f"gateway: could not bind {address}")
    server.start()
    return server, port


def _parse_kill_state(raw: bytes) -> tuple[bool, frozenset[str]] | None:
    """``(global_kill, killed)`` from registry bytes, or None if unreadable.

    Only these two keys are read. A missing key means "not killed" (the schema
    treats both as optional and Go reads them the same way); a wrong type is
    unreadable.
    """
    try:
        doc = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return None
    if not isinstance(doc, dict):
        return None
    global_kill = doc.get("global_kill", False)
    killed = doc.get("killed", [])
    if not isinstance(global_kill, bool) or not isinstance(killed, list):
        return None
    if not all(isinstance(k, str) and k for k in killed):
        return None
    return global_kill, frozenset(killed)


def load_config(path: Path) -> tuple[UseCaseRegistry, RoutingTable]:
    """Read the registry and routing from a JSON file.

    The file is a reviewed AI-train artifact with the schema::

        {
          "use_cases": [
            {
              "use_case_id":          str,
              "owner":                str,
              "description":          str,
              "max_risk_tier":        str,   # T0-T4
              "max_authority":        str,   # A0-A4
              "permitted_regions":    [str], # optional; empty = no region allowed
              "permitted_data_classes": [str], # required; missing = ValueError
              "suspended":            bool,  # optional; default false
              "route": {
                "model_profile":    str,
                "provider_profile": str,
                "prompt_profile":   str
              }
            }
          ]
        }

    A ``"suspended": true`` entry is registered with its ``suspended`` flag
    set, so the Gateway refuses it with ``AI_USE_CASE_SUSPENDED`` rather than
    ``AI_UNKNOWN_USE_CASE``.

    The top-level ``"killed"`` (list of use case ids) and ``"global_kill"``
    (bool) keys are NOT read here. A running Gateway reads them live, from the
    same file, before every call (``Gateway._refresh_kill_state``), so a kill
    needs no restart.
    """
    doc: dict[str, Any] = json.loads(path.read_text(encoding="utf-8"))
    registry = UseCaseRegistry()
    routes: dict[str, Route] = {}
    for entry in doc.get("use_cases", []):
        uc_id = entry["use_case_id"]
        if "permitted_data_classes" not in entry:
            raise ValueError(
                f"load_config: use case {uc_id!r} is missing 'permitted_data_classes'"
            )
        dc_raw = entry["permitted_data_classes"]
        if not isinstance(dc_raw, list):
            raise ValueError(
                f"load_config: use case {uc_id!r} 'permitted_data_classes' "
                "must be a JSON array"
            )
        for label in dc_raw:
            if not isinstance(label, str):
                raise ValueError(
                    f"load_config: use case {uc_id!r} data class {label!r} is not a string"
                )
            if label not in _VALID_DATA_CLASSES:
                raise ValueError(
                    f"load_config: use case {uc_id!r} data class {label!r} "
                    f"is not a valid PRIV-001 label (expected one of {sorted(_VALID_DATA_CLASSES)})"
                )
        max_risk_tier = RiskTier(entry["max_risk_tier"])
        if max_risk_tier == RiskTier.T4:
            raise ValueError(
                f"load_config: use case {uc_id!r} declares max_risk_tier 'T4', "
                "which is refused unconditionally (REQ-0107)"
            )
        uc = UseCase(
            use_case_id=uc_id,
            owner=entry["owner"],
            description=entry["description"],
            max_risk_tier=max_risk_tier,
            max_authority=AuthorityOutcome(entry["max_authority"]),
            permitted_regions=frozenset(entry.get("permitted_regions", [])),
            permitted_data_classes=frozenset(dc_raw),
            suspended=bool(entry.get("suspended", False)),
        )
        registry.register(uc)
        r = entry["route"]
        routes[uc.use_case_id] = Route(
            r["model_profile"], r["provider_profile"], r["prompt_profile"]
        )
    return registry, RoutingTable(routes)


def _runtime_kind_name(runtime: ModelRuntime) -> str:
    if isinstance(runtime, UnconfiguredRuntime):
        return "unconfigured"
    if isinstance(runtime, FakeRuntime):
        return "fake"
    cls_name = type(runtime).__name__
    if cls_name == "HostedRuntime":
        return "hosted"
    # Matched by class-name prefix only: this module must stay free of any
    # reference to that runtime's module (a test guards that it is unwired).
    if cls_name.startswith("LocalModel"):
        return "local"
    return cls_name


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _runtime() -> ModelRuntime:
    """Resolve the model runtime from the environment.

    ``ZTAX_GATEWAY_RUNTIME`` controls which runtime is started:

    * ``"unconfigured"`` (default) — ``UnconfiguredRuntime``, which refuses
      every call.  This is the safe default for any unreviewed deployment.
    * ``"fake"`` — ``FakeRuntime``, which returns canned answers without
      calling any real provider.  Allowed **only** when
      ``ZTAX_ENVIRONMENT == "development"``; any other environment exits with
      a non-zero code because a fake runtime must never run in production.
    * ``"hosted"`` — ``HostedRuntime``, backed by a hosted OpenAI-compatible
      provider (Groq).  Allowed **only** for synthetic data and when several
      guards are met; see the checks below.

    Any other value is also refused with a non-zero exit, so a typo in the
    env var fails loudly rather than silently falling back to an unsafe state.
    """
    runtime_name = _env("ZTAX_GATEWAY_RUNTIME", "unconfigured")
    if runtime_name == "unconfigured":
        return UnconfiguredRuntime()
    if runtime_name == "fake":
        if _env("ZTAX_ENVIRONMENT") != "development":
            print(
                "gateway: ZTAX_GATEWAY_RUNTIME=fake is only permitted when "
                "ZTAX_ENVIRONMENT=development",
                file=sys.stderr,
            )
            raise SystemExit(2)
        return FakeRuntime(canned=BASE_STACK_CANNED)
    if runtime_name == "hosted":
        # Lazy import: keeps the hosted module out of the module-level import path so
        # that importing server or gateway_factory alone does not trigger the full
        # hosted dependency chain (preserving isolation checks).
        from .hosted_runtime import (
            ENV_SYNTHETIC_ONLY as _HR_SYNTHETIC_ONLY,
        )
        from .hosted_runtime import (
            HostedRuntime,
            HostedRuntimeConfigError,
        )
        # Guard 1: explicit synthetic-only acknowledgement
        if _env(_HR_SYNTHETIC_ONLY) != "true":
            print(
                f"gateway: {_HR_SYNTHETIC_ONLY}=true is required for hosted runtime",
                file=sys.stderr,
            )
            raise SystemExit(2)
        # Guard 2: environment must be set and must not be "production"
        env_name = _env("ZTAX_ENVIRONMENT")
        if not env_name or env_name == "production":
            print(
                "gateway: ZTAX_ENVIRONMENT must be set and must not be 'production' "
                "for hosted runtime",
                file=sys.stderr,
            )
            raise SystemExit(2)
        # Guard 3: prompt profiles must be set (build_gateway requires it)
        from .gateway_factory import ENV_PROMPT_PROFILES
        if not _env(ENV_PROMPT_PROFILES):
            print(
                f"gateway: {ENV_PROMPT_PROFILES} is required for hosted runtime",
                file=sys.stderr,
            )
            raise SystemExit(2)
        # Guard 4: key and model must be present (HostedRuntime.from_env validates)
        try:
            return HostedRuntime.from_env()
        except HostedRuntimeConfigError as exc:
            print(f"gateway: {exc}", file=sys.stderr)
            raise SystemExit(2) from None
    print(
        f"gateway: unknown ZTAX_GATEWAY_RUNTIME value {runtime_name!r}; "
        "expected 'unconfigured', 'fake' or 'hosted'",
        file=sys.stderr,
    )
    raise SystemExit(2)


def main() -> int:
    """Run a Gateway from the environment (ADR-0017 §2.1: environment only)."""
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    config = _env("ZTAX_GATEWAY_CONFIG")
    region = _env("ZTAX_GATEWAY_REGION")
    train = _env("ZTAX_GATEWAY_AI_TRAIN")
    address = _env("ZTAX_GATEWAY_ADDRESS", "[::]:8443")
    if not (config and region and train):
        print(
            "gateway: ZTAX_GATEWAY_CONFIG, ZTAX_GATEWAY_REGION and ZTAX_GATEWAY_AI_TRAIN "
            "are required",
            file=sys.stderr,
        )
        return 2

    runtime_name = _env("ZTAX_GATEWAY_RUNTIME", "unconfigured")
    from .gateway_factory import ENV_PROMPT_PROFILES, GatewayFactoryError, build_gateway

    if runtime_name == "hosted":
        # Gateway timeout: must be strictly between the runtime 3 s and Go caller 5 s.
        timeout_raw = _env("ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS", "4.0")
        try:
            gateway_timeout = float(timeout_raw)
        except ValueError:
            print(
                "gateway: ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS must be a number",
                file=sys.stderr,
            )
            return 2
        if not (3.0 < gateway_timeout < 5.0):
            print(
                "gateway: ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS must be strictly between "
                "3.0 and 5.0 (exclusive)",
                file=sys.stderr,
            )
            return 2
        # _runtime() validates all hosted guards and exits 2 on failure.
        runtime = _runtime()
        from .hosted_runtime import hosted_route_transform

        hosted_model = _env("ZTAX_HOSTED_MODEL")
        try:
            gateway = build_gateway(
                Path(config),
                region,
                train,
                runtime_factory=lambda _profiles: runtime,
                route_transform=hosted_route_transform(hosted_model),
                runtime_timeout_seconds=gateway_timeout,
            )
        except GatewayFactoryError as exc:
            print(f"gateway: {exc}", file=sys.stderr)
            return 2
    elif _env(ENV_PROMPT_PROFILES):
        # Fake or unconfigured WITH prompt profiles: use build_gateway for consistency.
        runtime = _runtime()
        try:
            gateway = build_gateway(
                Path(config),
                region,
                train,
                runtime_factory=lambda _profiles: runtime,
            )
        except GatewayFactoryError as exc:
            print(f"gateway: {exc}", file=sys.stderr)
            return 2
    else:
        # Fake or unconfigured WITHOUT prompt profiles: keep the direct construction
        # unchanged so the base stack works with no new settings.
        log.warning(
            "gateway: ZTAX_GATEWAY_PROMPT_PROFILES is not set; "
            "the evidence file, prompt profiles and runtime timeout are off"
        )
        gateway = Gateway(
            *load_config(Path(config)),
            _runtime(),
            region,
            train,
            kill_state_path=Path(config),
        )

    cert, key, ca = (
        _env("ZTAX_GATEWAY_TLS_CERT"),
        _env("ZTAX_GATEWAY_TLS_KEY"),
        _env("ZTAX_GATEWAY_TLS_CLIENT_CA"),
    )
    tls: TLS | None = None
    if cert or key or ca:
        if not (cert and key and ca):
            print("gateway: mTLS needs a certificate, a key and a client CA", file=sys.stderr)
            return 2
        tls = TLS(Path(cert).read_bytes(), Path(key).read_bytes(), Path(ca).read_bytes())
    insecure = (
        _env("ZTAX_GATEWAY_INSECURE_LOCAL") == "true" and _env("ZTAX_ENVIRONMENT") == "development"
    )
    from .health_server import HealthServerConfigError, ReadinessProbe, start_health_server_from_env

    readiness = ReadinessProbe(
        runtime=gateway._runtime,
        registry=gateway._registry,
        evidence_sink=gateway._evidence_sink,
    )
    try:
        health_server = start_health_server_from_env(gateway.metrics, readiness)
    except HealthServerConfigError as exc:
        print(f"gateway: {exc}", file=sys.stderr)
        return 2
    except OSError:
        # Port already in use or not bindable: fixed text, no address or errno.
        print("gateway: the health server could not bind its address", file=sys.stderr)
        return 2
    server, _ = serve(gateway, address, tls, insecure_local=insecure)
    log.info(
        "gateway: serving", extra={"address": address, "region": region, "mtls": tls is not None}
    )
    try:
        server.wait_for_termination()
    finally:
        if health_server is not None:
            health_server.stop()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
