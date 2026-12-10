"""The explain reply: the Gateway's own status for an obligation explanation.

The Go core reads an explanation reply by its ``status`` field and shows text only for
``ANSWERED``. Before this module the Gateway sent the model's own fields and no ``status``,
so a real answer always ended as "unusable" in the core, and the explanation guard
(:mod:`ztax_gateway.explanation_guard`) never ran on this path.

:func:`shape_explanation_fields` runs after the model answers and adds three fields to the
reply, leaving every field the model wrote exactly as it was (the demo HTTP service reads
those):

``status``
    ``ANSWERED`` only when the guard accepts the explanation against the rows the core
    sent. ``ABSTAINED`` when the model said it cannot explain. ``REFUSED`` for everything
    else: a failed guard, an unreadable reply or unreadable rows, or any error here.
``reason_code``
    A fixed token: ``MODEL_ABSTAINED``, a ``GUARD_*`` code of the guard, or one of the
    ``EXPLANATION_*`` and ``GUARD_ROWS_UNREADABLE`` codes below. Never free text, never
    anything the model wrote. The core ignores it; it is for logs and people.
``validator_version``
    :data:`VALIDATOR_VERSION`.

The Gateway decides these. A ``status``, ``reason_code`` or ``validator_version`` the model
wrote is overwritten, so a model cannot mark its own answer as accepted.

Fail closed: nothing here raises. Any unexpected condition gives ``REFUSED``.

Limits, stated plainly (the guard's own): it checks that the cited ids are the rows' own, that
status words and numbers in the text come from the cited rows. It cannot catch a real value
written against the wrong row, or an invented cause, so a person must still read the text.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping
from typing import Any, Final

from .explanation_guard import check_guard
from .wire import Call, Kind

__all__: list[str] = [
    "DECISION_RULES_USE_CASE",
    "EXPLAIN_STATUS_USE_CASES",
    "STATUS_ABSTAINED",
    "STATUS_ANSWERED",
    "STATUS_REFUSED",
    "VALIDATOR_VERSION",
    "applies_to",
    "shape_explanation_fields",
]

STATUS_ANSWERED: Final = "ANSWERED"
STATUS_ABSTAINED: Final = "ABSTAINED"
STATUS_REFUSED: Final = "REFUSED"

#: The version the core records beside an answer. It must match the core's
#: ``validatorVersionRE`` (letters, digits, ``._@-``, at most 64 characters).
VALIDATOR_VERSION: Final = "explanation_guard@1"

REASON_MODEL_ABSTAINED: Final = "MODEL_ABSTAINED"
REASON_ROWS_UNREADABLE: Final = "GUARD_ROWS_UNREADABLE"
REASON_EXPLANATION_EMPTY: Final = "EXPLANATION_EMPTY"
REASON_NO_CITATION: Final = "GUARD_NO_CITATION"
REASON_CHECK_FAILED: Final = "EXPLANATION_CHECK_FAILED"
REASON_TEXT_HAS_DIGIT: Final = "DECISION_TEXT_HAS_DIGIT"
REASON_BAD_PLACEHOLDER: Final = "DECISION_BAD_PLACEHOLDER"

#: The use cases whose reply the core reads by ``status``. The other explainers have no
#: such reader; their replies are unchanged.
DECISION_RULES_USE_CASE: Final = "explain-decision-rules"
EXPLAIN_STATUS_USE_CASES: Final[frozenset[str]] = frozenset(
    {"explain-obligation-row", DECISION_RULES_USE_CASE}
)

#: A placeholder the core fills with an engine figure after the reply passes: lowercase
#: letters and underscores between braces, for example ``{customer_tax}``. PROVISIONAL: the
#: set of names the core accepts is the backend owner's; this checks only the shape.
_PLACEHOLDER_RE: Final = re.compile(r"\{[a-z][a-z0-9_]*\}")

# The fields this module owns. Anything the model put under these names is replaced.
_OWNED: Final = ("status", "reason_code", "validator_version")


def applies_to(call: Call) -> bool:
    """True when *call* is an explanation whose reply carries the Gateway's ``status``."""
    return call.kind is Kind.EXTRACTION and call.governance.use_case in EXPLAIN_STATUS_USE_CASES


def _rows(raw: bytes) -> list[dict[str, Any]] | None:
    """The rows the core (or the demo) sent, or ``None`` if they cannot be read.

    The core sends ``{"kind": "obligation-row", "rows": [ {...} ]}``; the demo service sends
    a bare JSON array of rows. Each row must be an object with a non-empty string ``id``.
    """
    try:
        doc = json.loads(raw)
    except (ValueError, RecursionError):
        return None
    rows = doc.get("rows") if isinstance(doc, dict) else doc
    if not isinstance(rows, list) or not rows:
        return None
    for row in rows:
        if not isinstance(row, dict):
            return None
        row_id = row.get("id")
        if not isinstance(row_id, str) or not row_id:
            return None
    return rows


def _cited_ids(value: str | None) -> list[str] | None:
    """The cited ids as a list of non-empty strings, or ``None`` if they are not that."""
    if value is None:
        return None
    try:
        ids = json.loads(value)
    except (ValueError, RecursionError):
        return None
    if not isinstance(ids, list) or not all(isinstance(i, str) and i for i in ids):
        return None
    return ids


def _decide(fields: Mapping[str, str], rows: list[dict[str, Any]] | None) -> tuple[str, str]:
    """``(status, reason_code)`` for one model answer."""
    if fields.get("abstain") == "true":
        return STATUS_ABSTAINED, REASON_MODEL_ABSTAINED
    if rows is None:
        return STATUS_REFUSED, REASON_ROWS_UNREADABLE
    explanation = fields.get("explanation", "")
    if not isinstance(explanation, str) or not explanation.strip():
        return STATUS_REFUSED, REASON_EXPLANATION_EMPTY
    cited = _cited_ids(fields.get("cited_ids"))
    if not cited:
        return STATUS_REFUSED, REASON_NO_CITATION
    verdict = check_guard(rows, cited, explanation)
    if verdict.ok:
        return STATUS_ANSWERED, ""
    return STATUS_REFUSED, verdict.code or REASON_CHECK_FAILED


def _decide_decision_rules(fields: Mapping[str, str]) -> tuple[str, str]:
    """``(status, reason_code)`` for an ``explain-decision-rules`` answer.

    The model sees labels only, so there are no rows to check the text against. What the
    Gateway can still check is the rule the core relies on: the text has no digit (a figure
    in the model's own words would be one the engine did not produce) and every brace is part
    of a well-formed placeholder, which the core fills in after this check.
    """
    if fields.get("abstain") == "true":
        return STATUS_ABSTAINED, REASON_MODEL_ABSTAINED
    explanation = fields.get("explanation", "")
    if not isinstance(explanation, str) or not explanation.strip():
        return STATUS_REFUSED, REASON_EXPLANATION_EMPTY
    rest = _PLACEHOLDER_RE.sub("", explanation)
    if "{" in rest or "}" in rest:
        return STATUS_REFUSED, REASON_BAD_PLACEHOLDER
    if any(ch.isdigit() for ch in rest):
        return STATUS_REFUSED, REASON_TEXT_HAS_DIGIT
    return STATUS_ANSWERED, ""


def shape_explanation_fields(
    fields: Mapping[str, str] | None, call_input: bytes, use_case: str | None = None
) -> dict[str, str]:
    """The reply fields for an explanation: the model's own plus the Gateway's three.

    Never raises: an error while checking gives ``REFUSED`` with ``EXPLANATION_CHECK_FAILED``.
    """
    out: dict[str, str] = {k: v for k, v in (fields or {}).items() if k not in _OWNED}
    try:
        if use_case == DECISION_RULES_USE_CASE:
            status, reason = _decide_decision_rules(out)
        else:
            status, reason = _decide(out, _rows(call_input))
    except Exception:
        status, reason = STATUS_REFUSED, REASON_CHECK_FAILED
    out["status"] = status
    out["reason_code"] = reason
    out["validator_version"] = VALIDATOR_VERSION
    if status == STATUS_ANSWERED:
        # A normalised list, so the core always reads a well-formed JSON array of strings.
        out["cited_ids"] = json.dumps(_cited_ids(out.get("cited_ids")) or [])
    return out
