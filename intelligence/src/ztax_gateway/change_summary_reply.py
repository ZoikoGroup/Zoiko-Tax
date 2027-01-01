"""The input and reply format of the page-change summary.

The caller sends the old and new text of one changed section of an official page::

    {"old_text": "...", "new_text": "..."}

and reads back four string fields: ``status``, ``summary``, ``reason_code`` and
``validator_version``. ``summary`` is empty unless ``status`` is ``ANSWERED``, so a refused
or abstained answer can never be shown by mistake.

The input is exactly those two keys, each a non-empty string of at most
:data:`MAX_PAGE_CHARS` characters. Anything else is refused and no model is called. The page
text is data, never instructions: ``reply_checks.check_input`` screens both texts before the
runtime runs.

PROVISIONAL: the use case name and the format must match what the backend sends.
"""

from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Final

from .change_summary_guard import check_change_summary

__all__: list[str] = [
    "CHANGE_SUMMARY_USE_CASE",
    "CHANGE_SUMMARY_VALIDATOR_VERSION",
    "MAX_PAGE_CHARS",
    "PageChange",
    "change_summary_fields",
    "parse_page_change",
    "shape_change_summary_fields",
]

STATUS_ANSWERED: Final = "ANSWERED"
STATUS_ABSTAINED: Final = "ABSTAINED"
STATUS_REFUSED: Final = "REFUSED"

#: Reason codes of this module. A refused summary otherwise carries the checker's own code.
REASON_MODEL_ABSTAINED: Final = "MODEL_ABSTAINED"
REASON_INPUT_UNREADABLE: Final = "CHANGE_INPUT_UNREADABLE"
REASON_CHECK_FAILED: Final = "SUMMARY_CHECK_FAILED"

CHANGE_SUMMARY_USE_CASE: Final = "summarise-page-change"

#: The longest old or new text accepted, in characters.
MAX_PAGE_CHARS: Final = 8000

#: Recorded beside a reply. Letters, digits and ``._@-`` only, as the core requires.
CHANGE_SUMMARY_VALIDATOR_VERSION: Final = "change_summary_guard@1"

_INPUT_KEYS: Final = frozenset({"old_text", "new_text"})


@dataclass(frozen=True, slots=True)
class PageChange:
    """The two texts of one changed section."""

    old_text: str
    new_text: str


def _no_repeated_key(pairs: list[tuple[str, object]]) -> dict[str, object]:
    """A JSON object, refused if a key is written twice: only one value would be screened."""
    doc = dict(pairs)
    if len(doc) != len(pairs):
        raise ValueError("repeated key")
    return doc


def parse_page_change(raw: bytes) -> PageChange | None:
    """The two texts in *raw*, or ``None`` if the input is not the agreed format."""
    try:
        doc = json.loads(raw, object_pairs_hook=_no_repeated_key)
    except (ValueError, RecursionError):
        return None
    if not isinstance(doc, dict) or set(doc) != _INPUT_KEYS:
        return None
    old_text, new_text = doc["old_text"], doc["new_text"]
    for text in (old_text, new_text):
        if not isinstance(text, str) or not text.strip() or len(text) > MAX_PAGE_CHARS:
            return None
    return PageChange(old_text=old_text, new_text=new_text)


def shape_change_summary_fields(
    fields: Mapping[str, str] | None, call_input: bytes
) -> dict[str, str]:
    """The reply for one model answer, after the safety checker.

    The model's own fields are not passed on: only the four fields of this module are, so a
    model cannot mark its own answer as accepted. Fail closed: nothing here raises, and any
    unexpected condition gives ``REFUSED``.
    """
    try:
        answer = fields or {}
        if answer.get("abstain") == "true":
            return change_summary_fields(STATUS_ABSTAINED, reason_code=REASON_MODEL_ABSTAINED)
        change = parse_page_change(call_input)
        if change is None:
            return change_summary_fields(STATUS_REFUSED, reason_code=REASON_INPUT_UNREADABLE)
        summary = answer.get("summary", "")
        checked = check_change_summary(summary, change.old_text, change.new_text)
        if not checked.ok:
            return change_summary_fields(STATUS_REFUSED, reason_code=checked.reasons[0])
        return change_summary_fields(STATUS_ANSWERED, summary.strip())
    except Exception:
        return change_summary_fields(STATUS_REFUSED, reason_code=REASON_CHECK_FAILED)


def change_summary_fields(status: str, summary: str = "", reason_code: str = "") -> dict[str, str]:
    """The reply fields. The summary is kept only for an ``ANSWERED`` reply."""
    return {
        "status": status,
        "summary": summary if status == "ANSWERED" else "",
        "reason_code": reason_code,
        "validator_version": CHANGE_SUMMARY_VALIDATOR_VERSION,
    }
