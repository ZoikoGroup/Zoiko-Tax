"""Groq-backed ModelRuntime adapter -- DEMO ONLY.

DEMO ONLY. Never production. Synthetic public data only. No authority.

This adapter implements the same ``ModelRuntime`` seam as
``ztax_gateway.fake_runtime.FakeRuntime`` (``run(route, call) -> Result``), but
calls a real, provider-hosted model (Groq's OpenAI-compatible chat completions
endpoint) instead of returning a canned answer. It exists only to let a
one-off demo show a real model sitting behind the existing governed Gateway;
it is not wired into any server, not referenced from intelligence/src, and
carries no vault credential, egress allow-list entry or reviewed provider
approval (ADR-0006 S2.1, ADR-0017 S2.5). Deleting this file removes the
adapter entirely.

Standard library only -- no provider SDK. ``GROQ_API_KEY`` and ``GROQ_MODEL``
are read from the environment at construction time; a run that never got a
model configured never phones home. The key is used only inside the
``Authorization`` header of the one HTTPS request this module ever makes; it
is never printed, logged, or embedded in an exception message. Prompts are
likewise never printed or logged -- only lengths and classification results
belong in demo output (see live_demo.py).

``GROQ_MODEL`` must name one exact, pinned model string. The four floating
aliases REQ-0027 already forbids ("latest", "default", "stable", "preview")
are refused here too, before any call is made, for the same reason: a model
name that silently moves is not a model the operator actually reviewed.
"""

from __future__ import annotations

import copy
import hashlib
import json
import logging
import os
import time
import urllib.error
import urllib.request
from dataclasses import replace
from pathlib import Path

from ztax_gateway.governance import UseCaseRegistry
from ztax_gateway.production_gates import PromptProfileRegistry
from ztax_gateway.runtime import (
    Result,
    Route,
    RoutingTable,
    RuntimeUnavailableError,
    json_int,
    token_count,
)
from ztax_gateway.wire import Call, Kind

__all__: list[str] = [
    "GATEWAY_RUNTIME_TIMEOUT_SECONDS",
    "GroqDemoConfigError",
    "GroqDemoRuntime",
    "build_request",
    "permitted_kinds",
    "system_prompt_for",
]

log = logging.getLogger("ztax_gateway.groq_demo_runtime")

_API_URL = "https://api.groq.com/openai/v1/chat/completions"
_TIMEOUT_SECONDS = 3

# The Gateway's total deadline for one runtime call (passed to build_gateway as
# runtime_timeout_seconds). Must stay BELOW the Go caller's outer deadline (5 s,
# ZTAX_AI_GATEWAY_DEADLINE default "5s") and ABOVE the runtime's own per-step limit
# _TIMEOUT_SECONDS, so a slow but valid reply is not cut off by the Gateway.
# Ordering enforced by tests/test_deadline_ordering.py and checked here by
# tests/test_live_demo_timeout_wiring.py. Starting point; to be re-checked after real models.
GATEWAY_RUNTIME_TIMEOUT_SECONDS = 4

# Groq returns 403 to the default Python-urllib User-Agent. A fixed,
# identifying value avoids that, and is not a secret.
_USER_AGENT = "ztax-live-demo/1.0"

# Mirrors production_registries.py's _MODEL_VERSION_ALIASES (REQ-0027): a
# model name that floats is not a model that was actually reviewed.
_FLOATING_ALIASES = frozenset({"latest", "default", "stable", "preview"})

# Groq does not return a calibrated probability in a chat completion. This is
# a fixed placeholder, not a model-derived value -- the same discipline
# FakeRuntime uses for its own canned confidence.
_FIXED_CONFIDENCE = "0.5000"

# The reply is not streamed, so the whole generation time counts against the
# 3 s runtime timeout. At a slow 200 tokens/s a full 256-token reply is about
# 1.3 s and a full 384-token reply about 1.9 s. These are estimates, not
# measurements. Both stay inside the 3 s model limit, 4 s gateway limit and
# the Go side's 5 s deadline. These are ceilings, not targets: a short answer
# still stops early. "reasoning_effort": "low" is a Groq request field for
# reasoning-capable models; a model that does not recognise it ignores it.
_REASONING_EFFORT = "low"
_MAX_TOKENS = 256

# How many characters of a refused raw reply go into the local DEBUG log line
# (never the request body, never the key, and never an exception message --
# see run()). Provider text is not put in any exception, because a Gateway
# error detail can travel on to a caller.
_LOG_SNIPPET_CHARS = 120

# The real grammar the Go backend enforces for a proposed ontology node
# (backend/internal/domain/classification/classification.go, OntologyID.Validate)
# is stated only in the shipped profile file (prompt_profiles.live-demo.json);
# this module no longer holds a copy. The approved codes the prompt offers are filled
# in from the approved list file at load time (prompt_profile_file.py), never typed here.

_SYSTEM_PROMPTS: dict[Kind, str] = {
    Kind.EXTRACTION: (
        "You are a DEMO ONLY extraction assistant with no authority over any "
        "real decision. Reply concisely with the extracted information only."
    ),
    Kind.SUGGESTION: (
        "You are a DEMO ONLY suggestion assistant with no authority over any "
        "real decision. Reply with a brief suggestion only."
    ),
}

# The three report-explanation use cases (registry.live-demo.json only; see
# report_ai_http.py and report_fixture.py) use Kind.EXTRACTION on the wire,
# but need a different system prompt and a different reply shape than the
# generic EXTRACTION case above, so they are matched by use case id rather
# than by kind.
_REPORT_EXPLANATION_USE_CASES: frozenset[str] = frozenset(
    {
        "explain-report-figure",
        "explain-obligation-row",
        "explain-shadow-variance",
        "explain-decision-rules",
    }
)

# A JSON reply needs more headroom than a short code or phrase.
_REPORT_EXPLANATION_MAX_TOKENS = 1024

# Elapsed-time threshold (ms) above which a WARNING is emitted to alert that
# the call is approaching the Go side's 5 s deadline.
_SLOW_CALL_MS = 2000

# ---------------------------------------------------------------------------
# Profile IDs used in the bare (no-registry) fallback path.
# ---------------------------------------------------------------------------

_PROFILE_CLASSIFICATION = "prompt:classification-review-v1"
_PROFILE_EXPLAIN = "prompt:explain-report-figure-v1"
# explain-decision-rules sends labels, not rows, and asks for digit-free text with
# placeholders, so it has its own prompt profile.
_PROFILE_DECISION_RULES = "prompt:explain-decision-rules-v1"
_DECISION_RULES_USE_CASE = "explain-decision-rules"
# The page-change summary has its own prompt and reply shape, and takes one kind only.
_PROFILE_PAGE_CHANGE = "prompt:summarise-page-change-v1"
_PAGE_CHANGE_USE_CASE = "summarise-page-change"

# Loaded lazily and cached: the shipped profile file.  The path is taken from
# the ZTAX_GATEWAY_PROMPT_PROFILES environment variable when it is set and
# non-empty; otherwise it falls back to the repo-relative path at
# intelligence/config/prompt_profiles.live-demo.json.
_SHIPPED_PROFILE_PATH = (
    Path(__file__).resolve().parent.parent / "config" / "prompt_profiles.live-demo.json"
)
_LOADED_PROFILES: PromptProfileRegistry | None = None

_ERR_NO_SHIPPED_FILE = (
    "groq demo runtime: the shipped prompt-profile file could not be loaded"
)
# The most common cause of the error above: the profile offers the approved codes and the
# setting that names the approved list is not set. Fixed text; names only the setting.
_ERR_APPROVED_LIST_UNSET = (
    "groq demo runtime: the prompt profile needs the approved list, "
    "and ZTAX_ONTOLOGY_APPROVED_LIST is not set"
)

# Provider-controlled finish_reason values that are safe to log verbatim.
# Any other value is logged as "other" so provider-specific text never enters
# the log.
_SAFE_FINISH_REASONS: frozenset[str] = frozenset(
    {"stop", "length", "content_filter", "tool_calls", "function_call"}
)


def _failure(message: str, token: str) -> RuntimeUnavailableError:
    """The error for a provider failure, logged once at warning with its fixed token.

    *token* is one of a small fixed set (``provider_429``, ``provider_timeout``,
    ``truncated`` ...). Nothing the provider or the model wrote is logged or carried.
    """
    log.warning("provider_failure token=%s", token)
    return RuntimeUnavailableError(message, token=token)


def _safe_finish_reason(doc: object) -> str:
    """Extract finish_reason from a decoded reply, sanitized to a known value or 'other'."""
    try:
        reason = doc["choices"][0].get("finish_reason")  # type: ignore[index]
    except (KeyError, IndexError, TypeError):
        return "other"
    if isinstance(reason, str) and reason in _SAFE_FINISH_REASONS:
        return reason
    return "other"


def _max_tokens_for(call: Call) -> int:
    """The max_tokens ceiling that was sent for *call*."""
    if call.governance.use_case in (*_REPORT_EXPLANATION_USE_CASES, _PAGE_CHANGE_USE_CASE):
        return _REPORT_EXPLANATION_MAX_TOKENS
    return _MAX_TOKENS


def _approved_list_is_the_cause(profile_path: Path) -> bool:
    """True when the profile file asks for the approved codes and the setting is not set.

    Reads the file only to look for the placeholder; nothing from it, and no path, is ever
    put in a message. Any read problem means "not the cause", so the generic message stands.
    """
    from ztax_gateway.prompt_profile_file import APPROVED_CODES_PLACEHOLDER, ENV_APPROVED_LIST

    if os.environ.get(ENV_APPROVED_LIST, "").strip():
        return False
    try:
        return APPROVED_CODES_PLACEHOLDER in profile_path.read_text(encoding="utf-8")
    except (OSError, UnicodeError):
        return False


def _shipped_profiles() -> PromptProfileRegistry:
    """Return the PromptProfileRegistry loaded from the shipped config file.

    The file path is resolved in this order:
    1. The ZTAX_GATEWAY_PROMPT_PROFILES environment variable (when set and
       non-empty).
    2. The repo-relative fallback _SHIPPED_PROFILE_PATH.

    Raises GroqDemoConfigError with ONE fixed message if the chosen file
    cannot be loaded. The error carries no path, no file content and no
    exception text. __cause__ and __context__ are None (raised outside the
    except block). Loaded once and cached thereafter.
    """
    global _LOADED_PROFILES
    if _LOADED_PROFILES is not None:
        return _LOADED_PROFILES
    from ztax_gateway.prompt_profile_file import load_prompt_profiles

    env_path = os.environ.get("ZTAX_GATEWAY_PROMPT_PROFILES", "").strip()
    profile_path = Path(env_path) if env_path else _SHIPPED_PROFILE_PATH

    _failed = False
    try:
        result = load_prompt_profiles(profile_path)
    except Exception:
        _failed = True
        result = None  # type: ignore[assignment]
    if _failed:
        raise GroqDemoConfigError(
            _ERR_APPROVED_LIST_UNSET
            if _approved_list_is_the_cause(profile_path)
            else _ERR_NO_SHIPPED_FILE
        )
    _LOADED_PROFILES = result
    return _LOADED_PROFILES


# With a prompt registry, a route that sends the generic per-kind prompt may
# receive only this kind: its profile pins exactly one system prompt, and the
# other kinds' prompts differ from it. Fixed text; never echoes input or prompt.
_KIND_REFUSED = "groq demo runtime: this route does not accept that kind"
_NO_PROFILE = "groq demo runtime: no prompt profile for this route"
_PINNED_KIND = Kind.CLASSIFICATION_PROPOSAL


class GroqDemoConfigError(ValueError):
    """GROQ_API_KEY or GROQ_MODEL is missing or names a floating alias.

    Raised before any network call is made.
    """


def _env(name: str) -> str:
    return os.environ.get(name, "").strip()


def _resolve_config() -> tuple[str, str]:
    """Read and validate the two required environment variables.

    Raises GroqDemoConfigError -- and makes no call -- if either is missing
    or if GROQ_MODEL names a floating alias.
    """
    api_key = _env("GROQ_API_KEY")
    model = _env("GROQ_MODEL")
    if not api_key:
        raise GroqDemoConfigError(
            "GROQ_API_KEY is not set; the demo runtime will not be constructed "
            "and no call will be made"
        )
    if not model:
        raise GroqDemoConfigError(
            "GROQ_MODEL is not set; the demo runtime will not be constructed "
            "and no call will be made"
        )
    if model.lower() in _FLOATING_ALIASES:
        raise GroqDemoConfigError(
            f"GROQ_MODEL={model!r} is a floating alias; this demo refuses to "
            "pin an undeclared, silently-moving model (mirrors REQ-0027)"
        )
    return api_key, model


def system_prompt_for(use_case_id: str, kind: Kind) -> str:
    """The system prompt sent for *use_case_id* and *kind*. Pure.

    The three report-explanation use cases send one prompt whatever the kind;
    every other use case sends the generic prompt for its kind.
    Uses the shipped profile file as the single source for classification and
    explain prompts. EXTRACTION and SUGGESTION prompts stay in _SYSTEM_PROMPTS.
    """
    profiles = _shipped_profiles()
    if use_case_id == _PAGE_CHANGE_USE_CASE:
        profile = profiles.get(_PROFILE_PAGE_CHANGE)
        if profile is not None:
            return profile.system_prompt
    elif use_case_id in _REPORT_EXPLANATION_USE_CASES:
        profile = profiles.get(
            _PROFILE_DECISION_RULES
            if use_case_id == _DECISION_RULES_USE_CASE
            else _PROFILE_EXPLAIN
        )
        if profile is not None:
            return profile.system_prompt
    elif kind == Kind.CLASSIFICATION_PROPOSAL:
        profile = profiles.get(_PROFILE_CLASSIFICATION)
        if profile is not None:
            return profile.system_prompt
    return _SYSTEM_PROMPTS[kind]


def permitted_kinds(use_case_id: str) -> tuple[Kind, ...]:
    """Kinds a route may receive when a prompt registry is in force.

    The explain routes send one prompt for every kind, so every kind is
    allowed. Any other route is pinned to ``CLASSIFICATION_PROPOSAL``, the one
    kind whose prompt its profile holds.
    """
    if use_case_id in _REPORT_EXPLANATION_USE_CASES:
        return tuple(Kind)
    if use_case_id == _PAGE_CHANGE_USE_CASE:
        return (Kind.EXTRACTION,)
    return (_PINNED_KIND,)


def build_request(
    model: str, api_key: str, call: Call, *, system_prompt: str | None = None
) -> urllib.request.Request:
    """Build the HTTPS request for one call. Pure -- makes no network call.

    The request body pins ``model`` exactly as given (no alias resolution on
    the wire either). The API key appears only in the Authorization header
    of the returned Request object, never in a log or print statement.

    ``system_prompt``: when given, overrides the prompt resolved from the
    shipped profile file. The existing three-argument call still works
    and resolves the prompt from the shipped file (single source).
    """
    system = (
        system_prompt
        if system_prompt is not None
        else system_prompt_for(call.governance.use_case, call.kind)
    )
    if call.governance.use_case in (*_REPORT_EXPLANATION_USE_CASES, _PAGE_CHANGE_USE_CASE):
        max_tokens = _REPORT_EXPLANATION_MAX_TOKENS
    else:
        max_tokens = _MAX_TOKENS
    user = call.input.decode("utf-8", errors="replace")
    payload = {
        "model": model,
        "messages": [
            {"role": "system", "content": system},
            {"role": "user", "content": user},
        ],
        "temperature": 0,
        "reasoning_effort": _REASONING_EFFORT,
        "max_tokens": max_tokens,
    }
    data = json.dumps(payload).encode("utf-8")
    return urllib.request.Request(
        _API_URL,
        data=data,
        method="POST",
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {api_key}",
            "User-Agent": _USER_AGENT,
        },
    )


def _snippet(raw: bytes) -> str:
    """The first _LOG_SNIPPET_CHARS characters of a raw reply, decoded
    leniently -- for a local DEBUG log line only, never for parsing and never
    for an exception message."""
    return raw.decode("utf-8", errors="replace")[:_LOG_SNIPPET_CHARS]


def _parse_report_explanation(content: str) -> dict[str, str]:
    """Parse a report-explanation model reply into ``Result.fields``.

    Raises ValueError -- caught in ``GroqDemoRuntime.run`` and turned into a
    RuntimeUnavailableError with a fixed message -- if the reply is not the
    required JSON shape. This is a malformed-*reply* condition,
    the same family as the chat-completion-shape check in ``run`` below; it
    is not the deterministic guard, which runs downstream of a successful
    Result, in report_ai_http.py, over real fixture rows this module never
    sees.
    """
    text = content.strip()
    if text.startswith("```"):
        text = text.strip("`")
        if text.startswith("json"):
            text = text[4:]
        text = text.strip()
    doc = json.loads(text)
    if not isinstance(doc, dict):
        raise ValueError("report-explanation reply is not a JSON object")
    explanation, cited_ids = doc.get("explanation"), doc.get("cited_ids")
    abstain, reason = doc.get("abstain"), doc.get("reason", "")
    if not isinstance(explanation, str):
        raise ValueError("report-explanation reply has no string 'explanation'")
    if not isinstance(cited_ids, list) or not all(isinstance(i, str) for i in cited_ids):
        raise ValueError("report-explanation reply has no string-list 'cited_ids'")
    if not isinstance(abstain, bool):
        raise ValueError("report-explanation reply has no boolean 'abstain'")
    if not isinstance(reason, str):
        raise ValueError("report-explanation reply has a non-string 'reason'")
    return {
        "explanation": explanation,
        "cited_ids": json.dumps(cited_ids),
        "abstain": "true" if abstain else "false",
        "reason": reason,
    }


def _parse_page_change_summary(content: str) -> dict[str, str]:
    """Parse a page-change summary reply into ``Result.fields``.

    Raises ValueError for a reply that is not the required JSON shape, as
    :func:`_parse_report_explanation` does. The text is not checked here.
    """
    text = content.strip()
    if text.startswith("```"):
        text = text.strip("`")
        if text.startswith("json"):
            text = text[4:]
        text = text.strip()
    doc = json.loads(text)
    if not isinstance(doc, dict):
        raise ValueError("page-change reply is not a JSON object")
    summary, abstain, reason = doc.get("summary"), doc.get("abstain"), doc.get("reason", "")
    if not isinstance(summary, str):
        raise ValueError("page-change reply has no string 'summary'")
    if not isinstance(abstain, bool):
        raise ValueError("page-change reply has no boolean 'abstain'")
    if not isinstance(reason, str):
        raise ValueError("page-change reply has a non-string 'reason'")
    return {"summary": summary, "abstain": "true" if abstain else "false", "reason": reason}


def _result_from_content(call: Call, content: str) -> Result:
    """Map one model response string to a Result for *call*.

    *content* is never empty here -- ``GroqDemoRuntime.run`` already raises
    RuntimeUnavailableError on an empty reply before calling this function.
    """
    text = content.strip()
    if call.governance.use_case == _PAGE_CHANGE_USE_CASE:
        return Result(fields=_parse_page_change_summary(content), confidence=_FIXED_CONFIDENCE)
    if call.governance.use_case in _REPORT_EXPLANATION_USE_CASES:
        return Result(fields=_parse_report_explanation(content), confidence=_FIXED_CONFIDENCE)
    if call.kind == Kind.CLASSIFICATION_PROPOSAL:
        return Result(proposed_code=text, confidence=_FIXED_CONFIDENCE)
    if call.kind == Kind.EXTRACTION:
        fields = {"model_response": text} if text else {}
        return Result(fields=fields, confidence=_FIXED_CONFIDENCE)
    return Result(text=text, confidence=_FIXED_CONFIDENCE)


def usage_counts(doc: object) -> tuple[int | None, int | None]:
    """The provider's (prompt, completion) token counts from a decoded reply.

    Reads ``usage.prompt_tokens`` and ``usage.completion_tokens``. Each is returned only
    if it is a non-negative whole number (not a boolean, float or string); otherwise
    that side is None. Missing or malformed usage is "the provider gave nothing": it
    never raises and never fails the call. Counts only: nothing else is read.
    """
    if not isinstance(doc, dict):
        return None, None
    usage = doc.get("usage")
    if not isinstance(usage, dict):
        return None, None
    return token_count(usage.get("prompt_tokens")), token_count(usage.get("completion_tokens"))


class GroqDemoRuntime:
    """DEMO ONLY ModelRuntime backed by a real Groq-hosted model.

    DEMO ONLY. Never production. Synthetic public data only. No authority.

    Implements the same ``run(route, call) -> Result`` seam as
    ``FakeRuntime``, so it can be substituted into an existing ``Gateway``
    with no other change. Reads GROQ_API_KEY and GROQ_MODEL once at
    construction time; raises GroqDemoConfigError immediately (before any
    network activity) if either is missing or GROQ_MODEL is a floating
    alias.
    """

    def __init__(self, prompt_registry: PromptProfileRegistry | None = None) -> None:
        self._api_key, self._model = _resolve_config()
        # When given, every call is checked against the route's profile and the
        # kinds the route may receive. When None, behaviour is unchanged.
        self._prompts = prompt_registry

    def with_prompt_registry(self, prompt_registry: PromptProfileRegistry) -> GroqDemoRuntime:
        """A copy of this runtime (same key and model) that enforces *prompt_registry*."""
        clone = copy.copy(self)
        clone._prompts = prompt_registry
        return clone

    def verify_prompts(self, use_cases: UseCaseRegistry, routes: RoutingTable) -> None:
        """Startup check: the text this runtime sends hashes to the route's profile.

        For every route and every kind it may receive, the system prompt must
        hash to the ``content_hash`` of the profile named by
        ``route.prompt_profile``. Errors name the route label only, never any
        prompt text.
        """
        if self._prompts is None:
            raise GroqDemoConfigError("groq demo runtime: no prompt registry to verify against")
        for use_case_id in use_cases.ids():
            label = routes.route(use_case_id).prompt_profile
            profile = self._prompts.get(label)
            if profile is None:
                raise GroqDemoConfigError(f"no prompt profile for route {label!r}")
            for kind in permitted_kinds(use_case_id):
                text = system_prompt_for(use_case_id, kind)
                if hashlib.sha256(text.encode("utf-8")).hexdigest() != profile.content_hash:
                    raise GroqDemoConfigError(
                        f"prompt profile does not match the runtime prompt for route {label!r}"
                    )

    def run(self, route: Route, call: Call) -> Result:
        """Run one permitted call against the real, pinned Groq model.

        Raises RuntimeUnavailableError (the Gateway's own retryable-failure
        type) on a timeout, a network error, an HTTP error status, a
        response that is not shaped like a chat completion, or an empty
        reply -- never a raw urllib or JSON exception, so the Gateway's
        existing error mapping handles this runtime exactly like any other.
        Every message is fixed text, plus the HTTP status code where there is
        one: never provider output, never the request body, never the key. A
        refusal is diagnosed by the first _LOG_SNIPPET_CHARS characters of
        the raw reply, which go to this module's logger at DEBUG only.
        """
        if self._prompts is not None:
            # Refused before any request is built or sent.
            if self._prompts.get(route.prompt_profile) is None:
                raise RuntimeUnavailableError(_NO_PROFILE)
            if call.kind not in permitted_kinds(call.governance.use_case):
                raise RuntimeUnavailableError(_KIND_REFUSED)
            # With a registry, use the profile's system_prompt as the single source.
            profile = self._prompts.get(route.prompt_profile)
            profile_prompt = profile.system_prompt if profile is not None else None
        else:
            profile_prompt = None
        request = build_request(self._model, self._api_key, call, system_prompt=profile_prompt)
        t0 = time.monotonic()
        try:
            with urllib.request.urlopen(request, timeout=_TIMEOUT_SECONDS) as response:
                raw = response.read()
        except urllib.error.HTTPError as exc:
            elapsed_ms = int((time.monotonic() - t0) * 1000)
            try:
                error_body = exc.read()
            except Exception:
                error_body = b""
            log.debug("provider HTTP %s; reply starts: %r", exc.code, _snippet(error_body))
            log.info("http_error status_code=%s elapsed_ms=%s", exc.code, elapsed_ms)
            raise _failure(
                f"groq demo runtime: provider returned HTTP {exc.code}",
                "provider_429" if exc.code == 429 else "provider_http_error",
            ) from exc
        except urllib.error.URLError as exc:
            elapsed_ms = int((time.monotonic() - t0) * 1000)
            log.debug("network error: %s", exc.reason)
            log.info("network_error elapsed_ms=%s", elapsed_ms)
            raise _failure("groq demo runtime: network error", "provider_network") from exc
        except TimeoutError as exc:
            elapsed_ms = int((time.monotonic() - t0) * 1000)
            log.info("timeout elapsed_ms=%s", elapsed_ms)
            raise _failure(
                f"groq demo runtime: request timed out after {_TIMEOUT_SECONDS}s",
                "provider_timeout",
            ) from exc

        elapsed_ms = int((time.monotonic() - t0) * 1000)

        try:
            doc = json.loads(raw, parse_int=json_int)
            content = doc["choices"][0]["message"]["content"]
            if not isinstance(content, str):
                raise TypeError("content is not a string")
        except (ValueError, RecursionError, KeyError, IndexError, TypeError) as exc:
            log.debug("reply not chat-completion shaped; reply starts: %r", _snippet(raw))
            raise _failure(
                "groq demo runtime: provider response was not shaped like a chat completion",
                "provider_bad_shape",
            ) from exc

        finish_reason = _safe_finish_reason(doc)
        _, completion_tokens = usage_counts(doc)
        max_tokens = _max_tokens_for(call)

        if not content.strip():
            log.debug("empty reply; reply starts: %r", _snippet(raw))
            log.info(
                "empty_reply finish_reason=%s completion_tokens=%s max_tokens=%s",
                finish_reason,
                completion_tokens,
                max_tokens,
            )
            raise _failure(
                "groq demo runtime: provider returned an empty reply",
                "truncated" if finish_reason == "length" else "provider_empty",
            )

        if finish_reason == "length":
            log.info(
                "reply_length_cut finish_reason=length completion_tokens=%s max_tokens=%s",
                completion_tokens,
                max_tokens,
            )

        try:
            result = _result_from_content(call, content)
        except (ValueError, RecursionError) as exc:
            log.debug("reply rejected (%s); reply starts: %r", exc, _snippet(raw))
            raise _failure(
                "groq demo runtime: provider reply was not in the required shape",
                "truncated" if finish_reason == "length" else "provider_bad_shape",
            ) from exc
        input_tokens, output_tokens = usage_counts(doc)

        log.info(
            "call_ok use_case=%s elapsed_ms=%s completion_tokens=%s finish_reason=%s max_tokens=%s",
            call.governance.use_case,
            elapsed_ms,
            completion_tokens,
            finish_reason,
            max_tokens,
        )
        if elapsed_ms >= _SLOW_CALL_MS:
            log.warning("slow call: elapsed_ms=%s; the Go side gives up at 5 s", elapsed_ms)

        return replace(result, input_tokens=input_tokens, output_tokens=output_tokens)
