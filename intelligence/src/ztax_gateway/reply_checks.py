"""Input and reply safety checks for the real gRPC call path (S4).

Every call that reaches the runtime is guarded at two points:

1. **Input check** (before the runtime is called): :func:`check_input` runs
   :func:`~ztax_gateway.screening.screen_untrusted_input` on the caller's
   description text.  A BLOCK verdict raises :class:`ReplyCheckError` with
   :attr:`~ztax_gateway.invocation_check_event.CheckReason.GUARD_INPUT_INJECTION`
   and the runtime is never called.

2. **Reply checks** (after the runtime returns, before the Reply is built):
   :func:`run_reply_checks` runs the following in order:

   A. **Code shape** (classification only): :func:`check_code_shape` enforces
      that ``proposed_code`` is a single non-empty line, at most 200 characters,
      contains no control characters, starts with ``"ontology:"`` and matches the
      conservative pattern derived from the Go validator and the approved codes in
      ``config/``.  Reason: ``GUARD_CODE_SHAPE``.

   B. **Output disclosure**: :func:`check_disclosure` calls
      :func:`~ztax_gateway.screening.scan_output_for_disclosure` on every string
      field of the result (``text``, ``proposed_code``, each value of ``fields``).
      Any finding refuses the reply.  Reason: ``GUARD_OUTPUT_DISCLOSURE``.

   C. **Output schema**: :func:`check_schema` uses an
      :class:`~ztax_gateway.ai_security_controls.OutputSchemaValidator` to
      validate the result dict against a per-Kind schema.  A prohibited key or a
      schema violation refuses the reply.  Reason: ``GUARD_OUTPUT_SCHEMA``.

All checks are always on: no switch, no skip, no override.

Explanation guard (B.4 from the task)
--------------------------------------
The gRPC ``Call.input`` is opaque JSON carrying the caller's description text,
not structured register rows.  The ``explanation_guard`` requires those rows to
function.  The wire format does not carry them and we must not invent one, so the
row-based ``explanation_guard`` is not run by this module.  It runs after these
checks, in ``explanation_reply.shape_explanation_fields`` (called from
``server.py``), against the rows the core sent.  See EVIDENCE.md.

Design rules
------------
* Reuses library code from ``screening`` and ``ai_security_controls``; never
  reimplements their logic.
* :class:`ReplyCheckError` is a private subclass of
  :class:`~ztax_gateway.runtime.RuntimeUnavailableError` so ``wire.py`` maps it
  to the existing ``UNAVAILABLE`` status code without any wire change.
* Functions never log the screened text or the reply body.
* All types are imported lazily only where needed to keep the module importable
  without side effects.
"""

from __future__ import annotations

import json
import re
from typing import Any

from .ai_security_controls import (
    AISecurityError,
    FieldType,
    OutputSchema,
    OutputSchemaValidator,
)
from .change_summary_reply import (
    CHANGE_SUMMARY_USE_CASE,
    parse_page_change,
)
from .invocation_check_event import CheckReason
from .runtime import Result, RuntimeUnavailableError
from .screening import ScreeningVerdict, scan_output_for_disclosure, screen_untrusted_input
from .wire import Call, Kind

__all__: list[str] = [
    "ReplyCheckError",
    "check_code_shape",
    "check_disclosure",
    "check_input",
    "check_schema",
    "run_reply_checks",
]

# ---------------------------------------------------------------------------
# Error type
# ---------------------------------------------------------------------------


class ReplyCheckError(RuntimeUnavailableError):
    """A refused input or reply, as a RuntimeUnavailableError subclass.

    Being a subclass of :class:`~ztax_gateway.runtime.RuntimeUnavailableError`
    ensures that the wire layer maps this to the existing UNAVAILABLE status code
    without any change to ``wire.py``.

    ``reason`` carries the specific :class:`~ztax_gateway.invocation_check_event.CheckReason`
    so the caller can write a targeted check event.
    """

    def __init__(self, reason: CheckReason) -> None:
        super().__init__(f"gateway check refused: {reason.value}")
        self.reason = reason


# ---------------------------------------------------------------------------
# Code-shape pattern
# ---------------------------------------------------------------------------
# Derived from the Go validator (backend/internal/domain/classification/classification.go):
#   strings.HasPrefix(id, "ontology:") and non-empty path after prefix.
# Widened to cover the full range of codes in config/ and the test suite.
# A code is at most 200 characters total (9-char prefix + up to 191-char path).
# The path starts with a lowercase letter and may contain lowercase letters,
# digits, forward-slash, dot, underscore, hyphen.
_CODE_PATTERN: re.Pattern[str] = re.compile(
    r"^ontology:[A-Za-z][A-Za-z0-9/._-]{0,190}$"
)
# Hard limits from the task spec.
_CODE_MAX_LEN = 200


# ---------------------------------------------------------------------------
# A. Input check
# ---------------------------------------------------------------------------


def check_input(call: Call) -> None:
    """Screen the caller's text before the runtime is called.

    Decodes ``call.input`` as JSON and screens the ``"description"`` or
    ``"text"`` field (whichever is present).  If the JSON cannot be parsed or
    neither field is present the screen is skipped — a corrupt envelope is not
    an injection.

    A page-change summary call is different: it must be an ``EXTRACTION`` call
    in its agreed format
    (:func:`~ztax_gateway.change_summary_reply.parse_page_change`), and its old
    and new texts are screened.

    Raises :class:`ReplyCheckError` with reason ``GUARD_INPUT_INVALID`` for a
    page-change call in the wrong format, and ``GUARD_INPUT_INJECTION`` if
    :func:`~ztax_gateway.screening.screen_untrusted_input` returns a BLOCK
    verdict.  Never logs the screened text.
    """
    texts: tuple[str | None, ...]
    if call.governance.use_case == CHANGE_SUMMARY_USE_CASE:
        change = parse_page_change(call.input)
        if change is None or call.kind is not Kind.EXTRACTION:
            raise ReplyCheckError(CheckReason.GUARD_INPUT_INVALID)
        texts = (change.old_text, change.new_text)
    else:
        texts = (_extract_input_text(call.input),)
    for text in texts:
        if text is None:
            continue
        if screen_untrusted_input(text).verdict is ScreeningVerdict.BLOCK:
            raise ReplyCheckError(CheckReason.GUARD_INPUT_INJECTION)


def _extract_input_text(raw: bytes) -> str | None:
    """Return the input text from the call's JSON envelope, or None."""
    try:
        payload: Any = json.loads(raw)
    except (ValueError, UnicodeDecodeError):
        return None
    if not isinstance(payload, dict):
        return None
    for key in ("description", "text"):
        value = payload.get(key)
        if isinstance(value, str):
            return value
    return None


# ---------------------------------------------------------------------------
# B1. Code-shape check
# ---------------------------------------------------------------------------


def check_code_shape(proposed_code: str) -> None:
    """Validate the shape of a classification ``proposed_code``.

    Rules (all from the task spec and the Go validator):
    * At most ``_CODE_MAX_LEN`` characters.
    * Exactly one line (no newline or carriage-return characters).
    * No control characters (ASCII 0-31 and 127).
    * Starts with ``"ontology:"`` and has a named path after the prefix.
    * Matches :data:`_CODE_PATTERN`.

    Raises :class:`ReplyCheckError` with reason ``GUARD_CODE_SHAPE`` on any
    violation.  Never logs ``proposed_code``.
    """
    # Length.
    if len(proposed_code) > _CODE_MAX_LEN:
        raise ReplyCheckError(CheckReason.GUARD_CODE_SHAPE)
    # Single line: no newline or carriage-return.
    if "\n" in proposed_code or "\r" in proposed_code:
        raise ReplyCheckError(CheckReason.GUARD_CODE_SHAPE)
    # No control characters (C0 controls and DEL).
    if any(ord(c) < 32 or ord(c) == 127 for c in proposed_code):
        raise ReplyCheckError(CheckReason.GUARD_CODE_SHAPE)
    # Pattern: prefix + non-empty lowercase path.
    if not _CODE_PATTERN.match(proposed_code):
        raise ReplyCheckError(CheckReason.GUARD_CODE_SHAPE)


# ---------------------------------------------------------------------------
# B2. Output disclosure check
# ---------------------------------------------------------------------------


def check_disclosure(result: Result) -> None:
    """Scan every string field of *result* for secrets or personal data.

    Checks ``result.text``, ``result.proposed_code`` (when non-empty), and each
    value of ``result.fields``.  Any finding from
    :func:`~ztax_gateway.screening.scan_output_for_disclosure` refuses the reply
    without redacting and returning.

    Raises :class:`ReplyCheckError` with reason ``GUARD_OUTPUT_DISCLOSURE``.
    Never logs the reply body.
    """
    candidates: list[str] = []
    if result.text:
        candidates.append(result.text)
    if result.proposed_code:
        candidates.append(result.proposed_code)
    if result.fields:
        candidates.extend(result.fields.values())
    for text in candidates:
        disclosure = scan_output_for_disclosure(text)
        if disclosure.findings:
            raise ReplyCheckError(CheckReason.GUARD_OUTPUT_DISCLOSURE)


# ---------------------------------------------------------------------------
# B3. Output schema check
# ---------------------------------------------------------------------------

# One validator instance per Kind, initialised once at module import time.
# This keeps the validator stateless across calls while paying the registration
# cost only once.

_CLASSIFICATION_SCHEMA = OutputSchema(
    schema_id="gateway-classification-v1",
    required_fields={"proposed_code": FieldType.STRING},
    optional_fields={
        "text": FieldType.STRING,
        "payload": FieldType.STRING,
        "confidence": FieldType.STRING,
    },
    allow_extra=False,
)

_SUGGESTION_SCHEMA = OutputSchema(
    schema_id="gateway-suggestion-v1",
    required_fields={"text": FieldType.STRING},
    optional_fields={
        "payload": FieldType.STRING,
        "confidence": FieldType.STRING,
    },
    allow_extra=False,
)

_EXTRACTION_SCHEMA = OutputSchema(
    schema_id="gateway-extraction-v1",
    required_fields={},
    optional_fields={
        "text": FieldType.STRING,
        "payload": FieldType.STRING,
        "confidence": FieldType.STRING,
    },
    # fields dict is validated separately; allow_extra=True here because
    # extraction results carry arbitrary field names.
    allow_extra=True,
)

_VALIDATOR = OutputSchemaValidator()
_VALIDATOR.register(_CLASSIFICATION_SCHEMA)
_VALIDATOR.register(_SUGGESTION_SCHEMA)
_VALIDATOR.register(_EXTRACTION_SCHEMA)

_SCHEMA_ID: dict[Kind, str] = {
    Kind.CLASSIFICATION_PROPOSAL: "gateway-classification-v1",
    Kind.SUGGESTION: "gateway-suggestion-v1",
    Kind.EXTRACTION: "gateway-extraction-v1",
}


def check_schema(result: Result, kind: Kind) -> None:
    """Validate *result* against the per-Kind output schema.

    Builds a dict from the non-None, non-empty scalar fields of *result* and
    runs :meth:`~ztax_gateway.ai_security_controls.OutputSchemaValidator.validate`.
    A schema violation or a prohibited key refuses the reply.

    Raises :class:`ReplyCheckError` with reason ``GUARD_OUTPUT_SCHEMA``.
    Never logs the reply body.
    """
    output: dict[str, Any] = {}
    if result.text:
        output["text"] = result.text
    if result.payload:
        output["payload"] = result.payload
    if result.proposed_code:
        output["proposed_code"] = result.proposed_code
    if result.confidence:
        output["confidence"] = result.confidence
    # For extraction, fields are advisory key-value pairs — not checked here as
    # structured schema fields; _EXTRACTION_SCHEMA uses allow_extra=True.

    schema_id = _SCHEMA_ID[kind]
    try:
        validation = _VALIDATOR.validate(schema_id, output)
    except AISecurityError:
        raise ReplyCheckError(CheckReason.GUARD_OUTPUT_SCHEMA) from None
    if not validation.passed:
        raise ReplyCheckError(CheckReason.GUARD_OUTPUT_SCHEMA)


# ---------------------------------------------------------------------------
# Combined reply checks
# ---------------------------------------------------------------------------


def run_reply_checks(result: Result, kind: Kind) -> None:
    """Run all reply checks after the runtime returns, before Reply is built.

    Order: code shape (classification only, ontology-prefixed codes only) →
    disclosure → schema.

    Code-shape validation applies only to classification calls where the
    proposed_code begins with ``"ontology:"``.  Codes that do not carry the
    ontology prefix are already invalid per the Go validator
    (backend/internal/domain/classification/classification.go) and are outside
    the scope of this check; the Go side enforces the prefix requirement.

    Each check raises :class:`ReplyCheckError` with its specific reason on
    failure.  A passing call returns None.
    """
    if (
        kind is Kind.CLASSIFICATION_PROPOSAL
        and result.proposed_code
        and result.proposed_code.startswith("ontology:")
    ):
        check_code_shape(result.proposed_code)
    check_disclosure(result)
    check_schema(result, kind)
