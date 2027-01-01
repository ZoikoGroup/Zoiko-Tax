"""A deterministic fake ModelRuntime for development and e2e testing.

This runtime returns canned, predictable results without calling any real
model provider. It is the only runtime that may be used without a reviewed
provider approval, vault credentials or an entry in the egress allow-list
(ADR-0006 §2.1, ADR-0017 §2.5).

Rules this module must never break (ADR-0006):
  - ``confidence`` is always a canonical decimal string in [0, 1]. Never a
    float. Never ``"1.0000000000001"``. The gateway wire encoder will reject
    anything else (``_CONFIDENCE`` in ``wire.py``).
  - Results land in ``Result``, which carries no fiscal types. There is no
    path from ``Result`` to any type under ``internal/domain/fiscal``
    (ADR-0006 §2.6).
  - Transient failures map to ``RuntimeUnavailableError``; a missing runtime
    maps to ``RuntimeNotConfiguredError``. No other exception crosses the
    seam.

Usage in local development::

    from ztax_gateway.fake_runtime import FakeRuntime
    gateway = Gateway(registry, routes, FakeRuntime(), region, train)

Usage in tests — inject the canned table::

    runtime = FakeRuntime(
        canned={
            ("classification-review", Kind.CLASSIFICATION_PROPOSAL): Result(
                proposed_code="GST-DIGITAL-SERVICE",
                confidence="0.9500",
            ),
        }
    )
"""

from __future__ import annotations

import difflib
import json
from dataclasses import replace

from .change_summary_reply import CHANGE_SUMMARY_USE_CASE, parse_page_change
from .runtime import (
    Result,
    Route,
    RuntimeUnavailableError,
)
from .wire import Call, Kind

# ---------------------------------------------------------------------------
# Default canned results — one per Kind.
#
# These are the fallback answers returned when no use-case-specific entry is
# registered.  They satisfy ``check_result`` in runtime.py:
#   SUGGESTION        → text must be non-empty
#   EXTRACTION        → fields must be non-empty
#   CLASSIFICATION_PROPOSAL → proposed_code must be non-empty
#
# Confidence is "0.9000" — a canonical decimal string in [0, 1], never a
# float (ADR-0006 §2.3 and wire._CONFIDENCE).
# ---------------------------------------------------------------------------
_DEFAULT_SUGGESTION = Result(
    text="[fake] This is a canned suggestion from the fake runtime.",
    confidence="0.9000",
)

_DEFAULT_EXTRACTION = Result(
    fields={"extracted_key": "[fake] canned-value"},
    confidence="0.9000",
)

_DEFAULT_PROPOSAL = Result(
    proposed_code="FAKE-UNCLASSIFIED",
    confidence="0.9000",
)

_DEFAULTS: dict[Kind, Result] = {
    Kind.SUGGESTION: _DEFAULT_SUGGESTION,
    Kind.EXTRACTION: _DEFAULT_EXTRACTION,
    Kind.CLASSIFICATION_PROPOSAL: _DEFAULT_PROPOSAL,
}

# ---------------------------------------------------------------------------
# Base-stack canned table — used by _runtime() in server.py when
# ZTAX_GATEWAY_RUNTIME=fake so the base stack returns a real-looking
# PROPOSED answer on the Intelligence screen.  The code is on the synthetic
# approved list (config/approved_ontology.live-demo.json) and passes the Go-
# path format check (OntologyID.Validate).  The fallback _DEFAULT_PROPOSAL
# ("FAKE-UNCLASSIFIED") is intentionally left unchanged so all other callers
# of FakeRuntime() — tests, the evaluation harness — keep their existing
# default behaviour.
# ---------------------------------------------------------------------------
BASE_STACK_CANNED: dict[tuple[str, Kind], Result] = {
    ("classification-review", Kind.CLASSIFICATION_PROPOSAL): Result(
        proposed_code="ontology:telecom/voice/mobile",
        confidence="0.9000",
    ),
    # Explainer canned answers for the base stack.  The explain() function in
    # tools/report_ai_http.py sends Kind.EXTRACTION for all explain use cases;
    # the reply's fields dict must carry "explanation" and "cited_ids".
    #
    # A fixed answer cites a fixed row id. When the request carries readable rows,
    # FakeRuntime.run cites the first row it was given instead (see
    # _citing_the_row_sent), so the base stack can pass the explanation checks against
    # the very rows the core sent. When the request carries no readable rows, the fixed
    # id stands, and check_guard rejects it as a foreign citation
    # (GUARD_FOREIGN_CITATION): the explain button then returns ABSTAINED rather than
    # EXPLAINED, which is acceptable because the base stack has no real model. See
    # test_fake_runtime.py for the recorded guard outcomes.
    ("explain-report-figure", Kind.EXTRACTION): Result(
        fields={
            "explanation": (
                "[fake] Canned base-stack answer for explain-report-figure. "
                "No model was called. "
                "This figure is taken from the synthetic demo fixture (FIG-001)."
            ),
            "cited_ids": '["FIG-001"]',
            "abstain": "false",
            "reason": "",
        },
        confidence="0.9000",
    ),
    ("explain-obligation-row", Kind.EXTRACTION): Result(
        fields={
            "explanation": (
                "[fake] Canned base-stack answer for explain-obligation-row. "
                "No model was called. "
                "This obligation row is taken from the synthetic demo fixture (OBL-001)."
            ),
            "cited_ids": '["OBL-001"]',
            "abstain": "false",
            "reason": "",
        },
        confidence="0.9000",
    ),
    # explain-decision-rules (PROVISIONAL): digit-free text with placeholders the core
    # fills in. Like the other explainers it cites the row id it is given (see
    # _citing_the_row_sent); the fixed id below stands only when no row is readable.
    ("explain-decision-rules", Kind.EXTRACTION): Result(
        fields={
            "explanation": (
                "[fake] Canned base-stack answer for explain-decision-rules. "
                "No model was called. "
                "The amount for {c1_id} is {c1_amount}."
            ),
            "cited_ids": '["DEC-001"]',
            "abstain": "false",
            "reason": "",
        },
        confidence="0.9000",
    ),
    # The page-change summary. The sentence below stands only when the two texts cannot be
    # read; otherwise the words that changed are quoted (see _citing_the_row_sent), so the
    # base stack's answer depends on the pages it was given.
    (CHANGE_SUMMARY_USE_CASE, Kind.EXTRACTION): Result(
        fields={
            "summary": "[fake] No model was called. The wording of this section changed.",
            "abstain": "false",
            "reason": "",
        },
        confidence="0.9000",
    ),
    ("explain-shadow-variance", Kind.EXTRACTION): Result(
        fields={
            "explanation": (
                "[fake] Canned base-stack answer for explain-shadow-variance. "
                "No model was called. "
                "This shadow assurance row is taken from the synthetic demo fixture (SHD-001)."
            ),
            "cited_ids": '["SHD-001"]',
            "abstain": "false",
            "reason": "",
        },
        confidence="0.9000",
    ),
}


# The explainers whose base-stack canned answer cites a fixed row id. When the request
# carries rows, the fake cites the first row it was given instead, so the base stack
# can pass the explanation checks against the very rows the core sent.
_ROW_EXPLAINERS = frozenset(
    {
        "explain-report-figure",
        "explain-obligation-row",
        "explain-shadow-variance",
        "explain-decision-rules",
    }
)


def _first_row_id(raw: bytes) -> str | None:
    """The id of the first row in the request, or ``None`` if the rows cannot be read.

    The core sends ``{"kind": ..., "rows": [ {...} ]}`` and the demo service sends a bare
    JSON array of rows. Every row must be an object with a non-empty string ``id``;
    anything else returns ``None`` and the fixed canned answer stands.
    """
    try:
        doc = json.loads(raw)
    except (ValueError, RecursionError, TypeError):
        return None
    rows = doc.get("rows") if isinstance(doc, dict) else doc
    if not isinstance(rows, list) or not rows:
        return None
    for row in rows:
        if not isinstance(row, dict) or not isinstance(row.get("id"), str) or not row["id"]:
            return None
    return str(rows[0]["id"])


# The placeholders the fake prefers when the row lists them, in this order. A decision with
# no components lists none of the per-component names (c1_amount ...), only the document ones.
_PREFERRED_PLACEHOLDERS = (
    "c1_amount",
    "customer_tax",
    "net",
    "customer_total",
    "provider_accrual",
    "reverse_charge",
    "bundle_id",
    "currency",
)


def _decision_sentence(raw: bytes) -> str:
    """One digit-free sentence for a decision, using only a placeholder the row lists.

    With ``c1_id`` and ``c1_amount`` offered it names the first component. With only
    document-level names (a decision with no components) it uses the first one it knows. With
    none, or rows it cannot read, it says so in plain words and uses no placeholder.
    """
    offered: set[str] = set()
    listed = False
    try:
        doc = json.loads(raw)
        rows = doc.get("rows") if isinstance(doc, dict) else doc
        names = rows[0].get("placeholders") if isinstance(rows, list) and rows else None
        if isinstance(names, list):
            listed = True
            offered = {n for n in names if isinstance(n, str)}
    except (ValueError, RecursionError, TypeError, AttributeError, IndexError):
        offered = set()
    if not listed or {"c1_id", "c1_amount"} <= offered:
        # No list at all (an older caller): the names the core's first component would offer.
        return "The amount for {c1_id} is {c1_amount}."
    for name in _PREFERRED_PLACEHOLDERS:
        if name in offered:
            return f"The figure for this decision is {{{name}}}."
    return "The rules for this decision are shown in the exact result."


# The most of the changed words the fake quotes, well inside the summary limit.
_FAKE_QUOTE_CHARS = 200


def _fake_change_sentence(raw: bytes) -> str | None:
    """One sentence quoting the words that changed, or ``None`` if there is nothing to quote."""
    change = parse_page_change(raw)
    if change is None:
        return None
    old, new = change.old_text.split(), change.new_text.split()
    added: list[str] = []
    removed: list[str] = []
    matcher = difflib.SequenceMatcher(None, old, new, autojunk=False)
    for tag, i1, i2, j1, j2 in matcher.get_opcodes():
        if tag != "equal":
            removed.extend(old[i1:i2])
            added.extend(new[j1:j2])
    if added:
        return f"[fake] No model was called. New wording: {' '.join(added)[:_FAKE_QUOTE_CHARS]}"
    if removed:
        gone = " ".join(removed)[:_FAKE_QUOTE_CHARS]
        return f"[fake] No model was called. Removed wording: {gone}"
    return None


def _citing_the_row_sent(canned: Result, use_case: str, call: Call) -> Result:
    """``canned`` with its citation changed to the row the request carried.

    Only the base-stack explainer answers change, and only when the request carries
    readable rows. The text is rewritten without the fixed id, because an id with digits
    in the text would fail the guard's number check. Any other answer, including one a test
    supplied, is returned as it is.
    """
    if use_case == CHANGE_SUMMARY_USE_CASE and canned is BASE_STACK_CANNED.get(
        (use_case, call.kind)
    ):
        sentence = _fake_change_sentence(call.input)
        if sentence is None:
            return canned
        return replace(canned, fields={**(canned.fields or {}), "summary": sentence})
    if (
        call.kind is not Kind.EXTRACTION
        or use_case not in _ROW_EXPLAINERS
        or canned is not BASE_STACK_CANNED.get((use_case, call.kind))
        or canned.fields is None
    ):
        return canned
    row_id = _first_row_id(call.input)
    if row_id is None:
        return canned
    fields = dict(canned.fields)
    fields["cited_ids"] = json.dumps([row_id])
    if use_case == "explain-decision-rules":
        # Digit-free text; the core fills the placeholders after its checks. Only a
        # placeholder the row lists is used, because the core refuses any other name.
        fields["explanation"] = (
            "[fake] Canned base-stack answer for explain-decision-rules. "
            f"No model was called. {_decision_sentence(call.input)}"
        )
    else:
        fields["explanation"] = (
            f"[fake] Canned base-stack answer for {use_case}. No model was called. "
            "The cited row is the one supplied with this request."
        )
    return replace(canned, fields=fields)


class FakeRuntime:
    """A deterministic fake ModelRuntime for development and e2e testing.

    Accepts an optional ``canned`` mapping of ``(use_case_id, Kind)`` to the
    ``Result`` that should be returned.  Falls back to the module-level
    defaults when no entry matches.

    To simulate a transient failure, pass the use-case id strings to
    ``fail_on``.  When the call's use-case id is in ``fail_on``, the runtime
    raises ``RuntimeUnavailableError`` — the only retryable error
    (ADR-0006 §2.4).
    """

    def __init__(
        self,
        canned: dict[tuple[str, Kind], Result] | None = None,
        fail_on: frozenset[str] | None = None,
    ) -> None:
        """
        Args:
            canned: Optional ``{(use_case_id, Kind): Result}`` override table.
            fail_on: Optional set of use-case ids that always raise
                ``RuntimeUnavailableError``.  Simulates a transient provider
                failure for specific use cases.
        """
        self._canned: dict[tuple[str, Kind], Result] = dict(canned or {})
        self._fail_on: frozenset[str] = frozenset(fail_on or set())

    def run(self, route: Route, call: Call) -> Result:
        """Return the canned result for *call*, or the kind default.

        Raises:
            RuntimeUnavailableError: if the call's use case is in
                ``fail_on``.  This is the only retryable failure category
                (ADR-0006 §2.4, runtime.RuntimeUnavailableError).
        """
        use_case = call.governance.use_case
        if use_case in self._fail_on:
            raise RuntimeUnavailableError(
                f"fake runtime: simulated transient failure for {use_case!r}"
            )
        key = (use_case, call.kind)
        if key in self._canned:
            return _citing_the_row_sent(self._canned[key], use_case, call)
        return _DEFAULTS[call.kind]
