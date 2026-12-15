"""In-memory gateway metrics aggregator and Prometheus text formatter (S6).

Reuses :func:`~ztax_gateway.observability.record_signals` to extract latency,
token counts, and monetary cost from each :class:`InvocationEvidenceRecord`.
Never stores or emits prompts, replies, subject references, keys, or paths.
"""

from __future__ import annotations

import re
import threading
from collections.abc import Callable, Iterable
from typing import Final

from .invocation_check_event import CheckReason
from .invocation_evidence import InvocationEvidenceRecord, InvocationOutcome
from .observability import TelemetrySignal, record_signals

__all__: list[str] = [
    "LATENCY_BUCKETS_MS",
    "MAX_LABEL_VALUES",
    "GatewayMetrics",
]

LATENCY_BUCKETS_MS: Final[tuple[int, ...]] = (
    50,
    100,
    250,
    500,
    1000,
    2000,
    3000,
    4000,
    5000,
)
MAX_LABEL_VALUES: Final[int] = 64

# The Gateway's own statuses for an explanation, and the shape of a fixed reason token.
_EXPLANATION_STATUSES: Final[frozenset[str]] = frozenset({"ANSWERED", "ABSTAINED", "REFUSED"})
_REASON_TOKEN_RE: Final = re.compile(r"[A-Z][A-Z0-9_]{0,63}|none")

_S4_CHECK_REASONS: Final[frozenset[str]] = frozenset(
    {
        CheckReason.GUARD_INPUT_INJECTION.value,
        CheckReason.GUARD_OUTPUT_DISCLOSURE.value,
        CheckReason.GUARD_CODE_SHAPE.value,
        CheckReason.GUARD_OUTPUT_SCHEMA.value,
    }
)


def _escape_label(value: str) -> str:
    """Escape a Prometheus label value."""
    return value.replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n")


def _format_labels(pairs: tuple[tuple[str, str], ...]) -> str:
    if not pairs:
        return ""
    inner = ",".join(f'{k}="{_escape_label(v)}"' for k, v in pairs)
    return "{" + inner + "}"


class _LabelCap:
    """Track up to ``MAX_LABEL_VALUES`` distinct label values; overflow to ``'other'``."""

    def __init__(self, limit: int = MAX_LABEL_VALUES) -> None:
        self._limit = limit
        self._seen: set[str] = set()

    def resolve(self, value: str) -> str:
        if value in self._seen:
            return value
        if len(self._seen) < self._limit:
            self._seen.add(value)
            return value
        return "other"


class GatewayMetrics:
    """Thread-safe in-memory metrics for the gRPC Gateway.

    Protected by a single :class:`threading.Lock`.  Counting is always active;
    HTTP serving is optional and handled by :mod:`ztax_gateway.health_server`.
    """

    def __init__(
        self,
        *,
        registered_use_cases: Iterable[str] = (),
        ai_train: str = "unknown",
        runtime_kind: str = "unconfigured",
        pricing_configured: bool = False,
        slots_in_use_fn: Callable[[], int] | None = None,
        killed_fn: Callable[[], bool] | None = None,
    ) -> None:
        self._lock = threading.Lock()
        self._registered_use_cases: frozenset[str] = frozenset(registered_use_cases)
        self._ai_train = ai_train
        self._runtime_kind = runtime_kind
        self._pricing_configured = pricing_configured
        self._slots_in_use_fn = slots_in_use_fn
        self._killed_fn = killed_fn

        self._use_case_cap = _LabelCap()
        self._refusal_cap = _LabelCap()
        self._check_block_cap = _LabelCap()
        self._runtime_error_cap = _LabelCap()
        self._explanation_cap = _LabelCap()

        self._explanations_total: dict[tuple[str, str], int] = {}
        self._calls_total: dict[tuple[str, str], int] = {}
        self._refusals_total: dict[str, int] = {}
        self._check_blocks_total: dict[str, int] = {}
        self._runtime_errors_total: dict[str, int] = {}
        self._tokens_total: dict[str, int] = {"input": 0, "output": 0}
        self._cost_usd_total: float = 0.0

        self._latency_bucket_counts: list[int] = [0] * len(LATENCY_BUCKETS_MS)
        self._latency_sum: float = 0.0
        self._latency_count: int = 0

    def observe_record(self, record: InvocationEvidenceRecord) -> None:
        """Update counters and latency histogram from one written evidence record."""
        signals = record_signals(record)
        signal_map: dict[str, TelemetrySignal] = {s.name: s for s in signals}

        latency_ms = signal_map["model_ops.latency_ms"].value
        input_tokens = int(signal_map["model_ops.input_tokens"].value)
        output_tokens = int(signal_map["model_ops.output_tokens"].value)
        cost_usd = signal_map["finops.monetary_cost_usd"].value

        raw_uc = record.caller_security_context_ref
        outcome = record.invocation_outcome.value

        with self._lock:
            if raw_uc in self._registered_use_cases:
                uc_label = self._use_case_cap.resolve(raw_uc)
            else:
                uc_label = "unregistered"

            call_key = (uc_label, outcome)
            self._calls_total[call_key] = self._calls_total.get(call_key, 0) + 1

            if record.invocation_outcome is InvocationOutcome.BLOCK:
                recorded_reason = False
                for gr in record.guardrail_results:
                    if not gr.passed:
                        reason_label = self._refusal_cap.resolve(gr.verdict)
                        self._refusals_total[reason_label] = (
                            self._refusals_total.get(reason_label, 0) + 1
                        )
                        recorded_reason = True
                if not recorded_reason:
                    reason_label = self._refusal_cap.resolve("BLOCK")
                    self._refusals_total[reason_label] = (
                        self._refusals_total.get(reason_label, 0) + 1
                    )

            self._tokens_total["input"] += input_tokens
            self._tokens_total["output"] += output_tokens
            if self._pricing_configured:
                self._cost_usd_total += cost_usd

            # A BLOCK record with 0 ms was refused before the runtime ran; counting
            # it would drag the latency distribution towards zero.
            if latency_ms > 0 or record.invocation_outcome is not InvocationOutcome.BLOCK:
                self._latency_count += 1
                self._latency_sum += latency_ms
                for idx, bound in enumerate(LATENCY_BUCKETS_MS):
                    if latency_ms <= bound:
                        self._latency_bucket_counts[idx] += 1

    def observe_check_block(self, reason: CheckReason | str) -> None:
        """Increment ``ztax_gateway_check_blocks_total`` for an S4 check refusal."""
        raw = reason.value if isinstance(reason, CheckReason) else str(reason)
        reason_value = raw if raw in _S4_CHECK_REASONS else "other"
        with self._lock:
            label = self._check_block_cap.resolve(reason_value)
            self._check_blocks_total[label] = self._check_blocks_total.get(label, 0) + 1

    def observe_runtime_error(self, kind: str) -> None:
        """Increment ``ztax_gateway_runtime_errors_total`` for a runtime error kind."""
        with self._lock:
            label = self._runtime_error_cap.resolve(kind)
            self._runtime_errors_total[label] = self._runtime_errors_total.get(label, 0) + 1

    def observe_explanation(self, status: str, reason_code: str) -> None:
        """Count one explanation outcome in ``ztax_gateway_explanation_outcomes_total``.

        *status* is ``ANSWERED``, ``ABSTAINED`` or ``REFUSED`` and *reason_code* is the fixed
        token the Gateway's own guard set (empty for an answer, shown as ``none``). A value
        that is not an upper-case token is counted as ``other``, so nothing a model wrote can
        become a label.
        """
        status_label = status if status in _EXPLANATION_STATUSES else "other"
        reason_label = reason_code or "none"
        if not _REASON_TOKEN_RE.fullmatch(reason_label):
            reason_label = "other"
        with self._lock:
            reason_label = self._explanation_cap.resolve(reason_label)
            key = (status_label, reason_label)
            self._explanations_total[key] = self._explanations_total.get(key, 0) + 1

    def render_prometheus(self) -> str:
        """Render all metrics in Prometheus text exposition format."""
        slots_in_use = self._slots_in_use_fn() if self._slots_in_use_fn is not None else 0
        killed = 1 if (self._killed_fn is not None and self._killed_fn()) else 0

        with self._lock:
            calls = sorted(self._calls_total.items())
            refusals = sorted(self._refusals_total.items())
            check_blocks = sorted(self._check_blocks_total.items())
            runtime_errors = sorted(self._runtime_errors_total.items())
            explanations = sorted(self._explanations_total.items())
            in_tok = self._tokens_total["input"]
            out_tok = self._tokens_total["output"]
            cost_total = self._cost_usd_total
            pricing_configured = self._pricing_configured
            bucket_counts = list(self._latency_bucket_counts)
            latency_sum = self._latency_sum
            latency_count = self._latency_count
            ai_train = self._ai_train
            runtime_kind = self._runtime_kind

        lines: list[str] = []

        lines.append("# HELP ztax_gateway_calls_total Total gateway calls by use case and outcome.")
        lines.append("# TYPE ztax_gateway_calls_total counter")
        for (uc, outcome), count in calls:
            lbl = _format_labels((("use_case", uc), ("outcome", outcome)))
            lines.append(f"ztax_gateway_calls_total{lbl} {count}")

        lines.append("# HELP ztax_gateway_refusals_total Total gateway refusals by reason.")
        lines.append("# TYPE ztax_gateway_refusals_total counter")
        for reason, count in refusals:
            lbl = _format_labels((("reason", reason),))
            lines.append(f"ztax_gateway_refusals_total{lbl} {count}")

        lines.append(
            "# HELP ztax_gateway_check_blocks_total Total S4 input/reply check blocks by reason."
        )
        lines.append("# TYPE ztax_gateway_check_blocks_total counter")
        for reason, count in check_blocks:
            lbl = _format_labels((("reason", reason),))
            lines.append(f"ztax_gateway_check_blocks_total{lbl} {count}")

        lines.append("# HELP ztax_gateway_runtime_errors_total Total runtime errors by kind.")
        lines.append("# TYPE ztax_gateway_runtime_errors_total counter")
        for kind, count in runtime_errors:
            lbl = _format_labels((("kind", kind),))
            lines.append(f"ztax_gateway_runtime_errors_total{lbl} {count}")

        lines.append(
            "# HELP ztax_gateway_explanation_outcomes_total Explanation outcomes by status "
            "and the fixed reason code the Gateway's guard set."
        )
        lines.append("# TYPE ztax_gateway_explanation_outcomes_total counter")
        for (status, reason), count in explanations:
            lbl = _format_labels((("status", status), ("reason", reason)))
            lines.append(f"ztax_gateway_explanation_outcomes_total{lbl} {count}")

        lines.append("# HELP ztax_gateway_tokens_total Total tokens processed by direction.")
        lines.append("# TYPE ztax_gateway_tokens_total counter")
        lines.append(f'ztax_gateway_tokens_total{{direction="input"}} {in_tok}')
        lines.append(f'ztax_gateway_tokens_total{{direction="output"}} {out_tok}')

        if pricing_configured:
            lines.append("# HELP ztax_gateway_cost_usd_total Total estimated model cost in USD.")
            lines.append("# TYPE ztax_gateway_cost_usd_total counter")
            lines.append(f"ztax_gateway_cost_usd_total {cost_total:.8f}")

        lines.append("# HELP ztax_gateway_call_latency_ms Gateway call latency in milliseconds.")
        lines.append("# TYPE ztax_gateway_call_latency_ms histogram")
        for bound, count in zip(LATENCY_BUCKETS_MS, bucket_counts, strict=True):
            lines.append(f'ztax_gateway_call_latency_ms_bucket{{le="{bound}"}} {count}')
        lines.append(f'ztax_gateway_call_latency_ms_bucket{{le="+Inf"}} {latency_count}')
        lines.append(f"ztax_gateway_call_latency_ms_sum {latency_sum:.3f}")
        lines.append(f"ztax_gateway_call_latency_ms_count {latency_count}")

        lines.append(
            "# HELP ztax_gateway_runtime_slots_in_use Number of runtime slots currently in use."
        )
        lines.append("# TYPE ztax_gateway_runtime_slots_in_use gauge")
        lines.append(f"ztax_gateway_runtime_slots_in_use {slots_in_use}")

        lines.append("# HELP ztax_gateway_killed Whether the global kill switch is engaged (1/0).")
        lines.append("# TYPE ztax_gateway_killed gauge")
        lines.append(f"ztax_gateway_killed {killed}")

        lines.append("# HELP ztax_gateway_info Static gateway build and runtime metadata.")
        lines.append("# TYPE ztax_gateway_info gauge")
        info_lbl = _format_labels((("ai_train", ai_train), ("runtime", runtime_kind)))
        lines.append(f"ztax_gateway_info{info_lbl} 1")

        return "\n".join(lines) + "\n"
