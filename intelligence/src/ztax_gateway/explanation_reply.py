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
import unicodedata
from collections.abc import Mapping
from typing import Any, Final

from .explanation_guard import check_guard
from .wire import Call, Kind

__all__: list[str] = [
    "DECISION_RULES_USE_CASE",
    "DECISION_RULES_VALIDATOR_VERSION",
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

#: The version recorded beside a decision-rules answer. That check is a different one (no
#: rows; no digit, no number word, well-formed placeholders), so it must not claim
#: ``explanation_guard@1``. Same shape rule as above.
DECISION_RULES_VALIDATOR_VERSION: Final = "decision_rules_guard@1"

REASON_MODEL_ABSTAINED: Final = "MODEL_ABSTAINED"
REASON_ROWS_UNREADABLE: Final = "GUARD_ROWS_UNREADABLE"
REASON_EXPLANATION_EMPTY: Final = "EXPLANATION_EMPTY"
REASON_NO_CITATION: Final = "GUARD_NO_CITATION"
REASON_CHECK_FAILED: Final = "EXPLANATION_CHECK_FAILED"
REASON_TEXT_HAS_DIGIT: Final = "DECISION_TEXT_HAS_DIGIT"
REASON_BAD_PLACEHOLDER: Final = "DECISION_BAD_PLACEHOLDER"
REASON_TEXT_HAS_NUMBER_WORD: Final = "DECISION_TEXT_HAS_NUMBER_WORD"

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

# --- the number check for decision-rules text ------------------------------------------------
# The model is told never to write a digit or a number in words. A figure in its own words
# would be one the engine did not produce. Three layers, all fail-closed:
#   1. any character in a Unicode number category (Nd, Nl, No): fractions such as 1/2,
#      superscripts, circled digits, Roman numeral signs, digits of other scripts;
#   2. CJK numerals and a percent sign, which are not in a number category;
#   3. an English number word, after format characters are removed, the text is folded
#      (NFKC, lower case) and common look-alike letters are mapped to Latin ones.
# Known limit: a word in another language, or a number spelled with spaces between its
# letters, is not caught. A person still reads the text.
_CJK_NUMERALS: Final = frozenset("零〇一二三四五六七八九十百千万萬億兆壱弐参")
_PERCENT_SIGNS: Final = frozenset("%\uff05٪‰‱")
# Common Cyrillic and Greek letters that look like Latin ones, written as escapes.
_LOOKALIKES: Final = {
    ord(src): dst
    for src, dst in {
        "\u0430": "a",
        "\u0435": "e",
        "\u043e": "o",
        "\u0440": "p",
        "\u0441": "c",
        "\u0445": "x",
        "\u0443": "y",
        "\u0456": "i",
        "\u0455": "s",
        "\u04bb": "h",
        "\u0410": "a",
        "\u0415": "e",
        "\u041e": "o",
        "\u0420": "p",
        "\u0421": "c",
        "\u0425": "x",
        "\u0406": "i",
        "\u0422": "t",
        "\u041d": "h",
        "\u0412": "b",
        "\u03bf": "o",
        "\u039f": "o",
        "\u03bd": "v",
        "\u03b9": "i",
        "\u03b1": "a",
        "\u03c1": "p",
        "\u03c4": "t",
        "\u03c5": "u",
        "\u0391": "a",
        "\u0395": "e",
        "\u0399": "i",
        "\u03a4": "t",
        "\u0397": "h",
    }.items()
}
_NUMBER_WORDS: Final = (
    "zero|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|"
    "fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|"
    "eighty|ninety|hundred|hundreds|thousand|thousands|million|millions|billion|billions|"
    "trillion|dozen|dozens|half|halves|percent|cent|cents|nil|naught"
)
_NUMBER_WORD_RE: Final = re.compile(rf"\b(?:{_NUMBER_WORDS})\b|\bper\s+cent\b")


def _fold(text: str) -> str:
    """*text* for the number-word check: no format characters, folded, look-alikes mapped."""
    kept = "".join(ch for ch in text if unicodedata.category(ch) not in ("Cf", "Mn", "Me"))
    return unicodedata.normalize("NFKC", kept).translate(_LOOKALIKES).lower()


# "zero-rated" is a tax treatment, not a figure the model wrote.
_ZERO_RATED_RE: Final = re.compile(r"\bzero[- ]rated\b")


# The fields of a decision-rules input that hold a rule name written in plain words, wherever
# they sit under ``items`` and ``components``. ``treatment`` is not one: it is a fixed label.
_NAME_FIELDS: Final = frozenset({"name", "id", "regime", "authority", "situsRule"})
_NESTED_LISTS: Final = ("items", "components")
_MAX_NESTING: Final = 4


def _nested_names(node: dict[str, Any], found: set[str], depth: int = 0) -> None:
    """Add the name strings under ``items`` and ``components`` of *node* to *found*."""
    if depth >= _MAX_NESTING:
        return
    for list_key in _NESTED_LISTS:
        children = node.get(list_key)
        if not isinstance(children, list):
            continue
        for child in children:
            if not isinstance(child, dict):
                continue
            for field in _NAME_FIELDS:
                value = child.get(field)
                if isinstance(value, str) and len(value) >= 2:
                    found.add(value)
            _nested_names(child, found, depth + 1)


def _label_strings(raw: bytes) -> tuple[str, ...]:
    """The text values of the labels the core sent, longest first; empty if unreadable.

    A label such as ``RULE-GST-ZERO`` or ``ZERO_RATED`` may contain a number word. The model
    quoting a label it was given is not writing a number of its own, so the word check skips
    these exact strings. The digit check does not: a digit is refused even inside a label.

    Two places are read: every text value on a row itself, and the name fields
    (:data:`_NAME_FIELDS`) of each item and component under that row. Nothing else nested is
    skipped, so the same words anywhere else in the input are still refused.
    """
    try:
        doc = json.loads(raw)
    except (ValueError, RecursionError):
        return ()
    rows = doc.get("rows") if isinstance(doc, dict) else doc
    if not isinstance(rows, list):
        return ()
    found = {
        value
        for row in rows
        if isinstance(row, dict)
        for value in row.values()
        if isinstance(value, str) and len(value) >= 2
    }
    for row in rows:
        if isinstance(row, dict):
            _nested_names(row, found)
    return tuple(sorted(found, key=len, reverse=True))


def _number_reason(text: str, labels: tuple[str, ...] = ()) -> str | None:
    """The reason code if *text* carries a digit or a number written in words, else ``None``.

    *labels* are the label strings the core sent: they are left out of the number-word check
    only (see :func:`_label_strings`).
    """
    stripped = "".join(ch for ch in text if unicodedata.category(ch) != "Cf")
    if any(unicodedata.category(ch).startswith("N") for ch in stripped):
        return REASON_TEXT_HAS_DIGIT
    folded = _fold(text)
    # NFKC turns a fullwidth or circled digit into an ASCII digit, so check that too.
    if any(ch.isdigit() for ch in folded):
        return REASON_TEXT_HAS_DIGIT
    without_labels = stripped
    for label in labels:
        without_labels = without_labels.replace(label, " ")
    if any(ch in _CJK_NUMERALS or ch in _PERCENT_SIGNS for ch in without_labels):
        return REASON_TEXT_HAS_NUMBER_WORD
    folded_words = _ZERO_RATED_RE.sub(" ", _fold(without_labels))
    if _NUMBER_WORD_RE.search(folded_words):
        return REASON_TEXT_HAS_NUMBER_WORD
    return None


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


def _decide_decision_rules(
    fields: Mapping[str, str], labels: tuple[str, ...] = ()
) -> tuple[str, str]:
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
    number_reason = _number_reason(rest, labels)
    if number_reason is not None:
        return STATUS_REFUSED, number_reason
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
            status, reason = _decide_decision_rules(out, _label_strings(call_input))
        else:
            status, reason = _decide(out, _rows(call_input))
    except Exception:
        status, reason = STATUS_REFUSED, REASON_CHECK_FAILED
    out["status"] = status
    out["reason_code"] = reason
    out["validator_version"] = (
        DECISION_RULES_VALIDATOR_VERSION
        if use_case == DECISION_RULES_USE_CASE
        else VALIDATOR_VERSION
    )
    if status == STATUS_ANSWERED:
        # A normalised list, so the core always reads a well-formed JSON array of strings.
        out["cited_ids"] = json.dumps(_cited_ids(out.get("cited_ids")) or [])
    return out
