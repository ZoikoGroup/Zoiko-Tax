"""Unit tests for tools/groq_demo_runtime.py -- no network, no key, ever.

DEMO ONLY source under test. These tests stub the HTTP layer
(``urllib.request.urlopen``) and never make a real connection; they run with
no GROQ_API_KEY or GROQ_MODEL set unless a test explicitly provides one via
monkeypatch, and that provided value is always a synthetic placeholder, never
a real credential shape.

tools/ is not on pythonpath (pyproject.toml's [tool.pytest.ini_options] sets
pythonpath = ["src"] only), so the module under test is loaded directly from
its file path via importlib rather than a normal import statement.
"""

from __future__ import annotations

import importlib.util
import json
import logging
import urllib.error
from dataclasses import replace
from io import BytesIO
from pathlib import Path
from types import ModuleType
from typing import Any

import pytest

from ztax_gateway.prompt_profile_file import load_prompt_profiles
from ztax_gateway.provenance import AuthorityOutcome, RiskTier
from ztax_gateway.runtime import Route, RuntimeUnavailableError
from ztax_gateway.wire import Call, Governance, Kind

# ---------------------------------------------------------------------------
# Profile file — the single source for classification and explain prompts.
# ---------------------------------------------------------------------------

_PROFILES_PATH = (
    Path(__file__).resolve().parent.parent / "config" / "prompt_profiles.live-demo.json"
)
_PROFILE_CLASSIFICATION = "prompt:classification-review-v1"
_PROFILE_EXPLAIN = "prompt:explain-report-figure-v1"


def _classification_prompt() -> str:
    profile = load_prompt_profiles(_PROFILES_PATH).get(_PROFILE_CLASSIFICATION)
    assert profile is not None
    return profile.system_prompt


def _explain_prompt() -> str:
    profile = load_prompt_profiles(_PROFILES_PATH).get(_PROFILE_EXPLAIN)
    assert profile is not None
    return profile.system_prompt


# ---------------------------------------------------------------------------
# Load tools/groq_demo_runtime.py by path (not on pythonpath).
# ---------------------------------------------------------------------------

_MODULE_PATH = Path(__file__).resolve().parent.parent / "tools" / "groq_demo_runtime.py"
_spec = importlib.util.spec_from_file_location("groq_demo_runtime", _MODULE_PATH)
assert _spec is not None and _spec.loader is not None
groq_demo_runtime: ModuleType = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(groq_demo_runtime)

GroqDemoConfigError = groq_demo_runtime.GroqDemoConfigError
GroqDemoRuntime = groq_demo_runtime.GroqDemoRuntime
build_request = groq_demo_runtime.build_request

# ---------------------------------------------------------------------------
# Fixtures / helpers
# ---------------------------------------------------------------------------

_ROUTE = Route("model:demo", "provider:groq-demo", "prompt:demo-v1")
_FAKE_KEY = "sk-demo-not-a-real-credential-0000000000"
_FAKE_MODEL = "demo-pinned-model-70b"


def _make_call(
    kind: Kind = Kind.CLASSIFICATION_PROPOSAL, input_text: str = '{"description":"demo sku"}'
) -> Call:
    return Call(
        kind=kind,
        governance=Governance(
            tenant_id="00000000-0000-0000-0000-000000000001",
            use_case="classification-review",
            authority_outcome=AuthorityOutcome.A1,
            risk_tier=RiskTier.T1,
            region="local",
            data_classes=("P0",),
        ),
        subject_ref="sku:test",
        input=input_text.encode(),
    )


class _FakeHTTPResponse:
    """Stub for the context manager urllib.request.urlopen returns."""

    def __init__(self, body: bytes) -> None:
        self._body = body

    def __enter__(self) -> _FakeHTTPResponse:
        return self

    def __exit__(self, *exc_info: object) -> None:
        return None

    def read(self) -> bytes:
        return self._body


def _chat_completion_body(content: str) -> bytes:
    return json.dumps({"choices": [{"message": {"content": content}}]}).encode()


# ---------------------------------------------------------------------------
# Missing-env refusal
# ---------------------------------------------------------------------------


def test_missing_api_key_raises_config_error(monkeypatch: pytest.MonkeyPatch) -> None:
    """No GROQ_API_KEY -> GroqDemoConfigError, construction never reaches urlopen."""
    monkeypatch.delenv("GROQ_API_KEY", raising=False)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    with pytest.raises(GroqDemoConfigError, match="GROQ_API_KEY"):
        GroqDemoRuntime()


def test_missing_model_raises_config_error(monkeypatch: pytest.MonkeyPatch) -> None:
    """No GROQ_MODEL -> GroqDemoConfigError, construction never reaches urlopen."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.delenv("GROQ_MODEL", raising=False)
    with pytest.raises(GroqDemoConfigError, match="GROQ_MODEL"):
        GroqDemoRuntime()


def test_missing_both_raises_before_touching_model_name(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("GROQ_API_KEY", raising=False)
    monkeypatch.delenv("GROQ_MODEL", raising=False)
    with pytest.raises(GroqDemoConfigError):
        GroqDemoRuntime()


# ---------------------------------------------------------------------------
# Floating-alias refusal (mirrors REQ-0027)
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("alias", ["latest", "default", "stable", "preview", "LATEST"])
def test_floating_alias_model_refused(monkeypatch: pytest.MonkeyPatch, alias: str) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", alias)
    with pytest.raises(GroqDemoConfigError, match="floating alias"):
        GroqDemoRuntime()


def test_pinned_model_name_is_accepted(monkeypatch: pytest.MonkeyPatch) -> None:
    """A model name that is not one of the four aliases constructs cleanly."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    GroqDemoRuntime()  # must not raise


# ---------------------------------------------------------------------------
# Request shape: pinned model, key only in the header, never in output
# ---------------------------------------------------------------------------


def test_build_request_pins_model_and_carries_key_only_in_header() -> None:
    call = _make_call()
    request = build_request(_FAKE_MODEL, _FAKE_KEY, call)
    assert request.full_url == "https://api.groq.com/openai/v1/chat/completions"
    assert request.get_header("Authorization") == f"Bearer {_FAKE_KEY}"
    body = json.loads(request.data)
    assert body["model"] == _FAKE_MODEL
    assert _FAKE_KEY not in json.dumps(body)


def test_build_request_sets_fixed_user_agent() -> None:
    """Groq returns 403 to the default urllib User-Agent; this must not regress."""
    request = build_request(_FAKE_MODEL, _FAKE_KEY, _make_call())
    assert request.get_header("User-agent") == "ztax-live-demo/1.0"


def test_build_request_sets_reasoning_effort_temperature_and_max_tokens() -> None:
    """A fast, non-empty, bounded reply: low reasoning effort, no sampling,
    and a max_tokens generous enough that a short demo answer is never cut
    down to nothing."""
    body = json.loads(build_request(_FAKE_MODEL, _FAKE_KEY, _make_call()).data)
    assert body["reasoning_effort"] == "low"
    assert body["temperature"] == 0
    assert isinstance(body["max_tokens"], int)
    assert body["max_tokens"] >= 16


def test_classification_prompt_states_the_grammar_and_the_approved_codes() -> None:
    """The system prompt states the grammar the Go backend enforces
    (OntologyID.Validate: an "ontology:" prefix with a non-empty path) and
    offers the codes of the approved list the core's check also reads. The
    codes are filled in from that list's file, never typed into the prompt
    (see test_prompt_approved_codes.py)."""
    system_prompt = _classification_prompt()
    call = _make_call()
    request = build_request(_FAKE_MODEL, _FAKE_KEY, call)
    body = json.loads(request.data)
    assert body["messages"][0]["content"] == system_prompt
    assert "ontology:" in system_prompt
    assert "ontology:<path>" in system_prompt or "ontology:telecom" in system_prompt


# --- the report-explanation prompt (explain-* use cases) ----------------------

_REPORT_USE_CASES = ("explain-report-figure", "explain-obligation-row", "explain-shadow-variance")


def _report_call(use_case: str) -> Call:
    return Call(
        kind=Kind.EXTRACTION,
        governance=Governance(
            tenant_id="00000000-0000-0000-0000-000000000001",
            use_case=use_case,
            authority_outcome=AuthorityOutcome.A1,
            risk_tier=RiskTier.T1,
            region="local",
            data_classes=("P0",),
        ),
        subject_ref="report-explain:test",
        input=b'[{"id": "FIG-001", "value": "1.00"}]',
    )


def _report_prompt() -> str:
    prompt: str = _explain_prompt()
    return " ".join(prompt.split())  # unwrap the source's line breaks


@pytest.mark.parametrize("use_case", _REPORT_USE_CASES)
def test_every_report_use_case_is_sent_the_report_explanation_prompt(use_case: str) -> None:
    body = json.loads(build_request(_FAKE_MODEL, _FAKE_KEY, _report_call(use_case)).data)
    assert body["messages"][0]["content"] == _explain_prompt()
    assert body["messages"][1]["content"] == '[{"id": "FIG-001", "value": "1.00"}]'
    assert body["max_tokens"] == 1024


def test_report_prompt_restates_only_the_given_values_and_labels() -> None:
    prompt = _report_prompt()
    assert "Restate only the values and labels given in the rows" in prompt
    assert "Do not calculate anything" in prompt


@pytest.mark.parametrize("word", ["total", "subtotal", "equivalent", "average", "difference"])
def test_report_prompt_forbids_introducing_a_derived_number(word: str) -> None:
    prompt = _report_prompt()
    assert "Never introduce a total, subtotal, equivalent, average, difference" in prompt
    assert word in prompt
    assert "any other number that is not a given row field" in prompt


def test_report_prompt_forbids_extra_commentary_and_causes() -> None:
    prompt = _report_prompt()
    assert "Do not describe what a figure also shows unless a given field says so" in prompt
    assert "Do not give causes or reasons for a figure" in prompt
    assert "Give no tax advice" in prompt


def test_report_prompt_asks_for_two_or_three_short_sentences() -> None:
    assert "Write two or three short sentences" in _report_prompt()


def test_report_prompt_keeps_the_abstain_path_and_the_exact_json_shape() -> None:
    prompt = _report_prompt()
    assert 'set "abstain" to true' in prompt
    assert '"explanation"' in prompt and '"cited_ids"' in prompt and '"abstain"' in prompt
    assert "Reply with JSON only" in prompt


def test_classification_prompt_is_unchanged_by_the_report_prompt() -> None:
    body = json.loads(build_request(_FAKE_MODEL, _FAKE_KEY, _make_call()).data)
    system = body["messages"][0]["content"]
    assert system == _classification_prompt()
    assert body["max_tokens"] == 256


def test_run_never_prints_or_logs_the_key(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(_chat_completion_body("ontology:demo-class"))

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    runtime.run(_ROUTE, _make_call())

    captured = capsys.readouterr()
    assert _FAKE_KEY not in captured.out
    assert _FAKE_KEY not in captured.err


# ---------------------------------------------------------------------------
# Successful response mapping
# ---------------------------------------------------------------------------


def test_successful_classification_maps_to_proposed_code(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(_chat_completion_body("  ontology:mobile-plan  "))

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    result = runtime.run(_ROUTE, _make_call())
    assert result.proposed_code == "ontology:mobile-plan"
    assert result.confidence == "0.5000"


# ---------------------------------------------------------------------------
# Timeout and HTTP-error handling
# ---------------------------------------------------------------------------


def test_timeout_raises_runtime_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise TimeoutError("synthetic timeout")

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError):
        runtime.run(_ROUTE, _make_call())


def test_http_error_raises_runtime_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.HTTPError(
            request.full_url, 503, "Service Unavailable", {}, None  # type: ignore[arg-type]
        )

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError):
        runtime.run(_ROUTE, _make_call())


def test_http_error_message_carries_the_status_code_only_never_provider_text_or_the_key(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """The exception carries the HTTP status code and nothing the provider
    said; the first 120 characters of its reply go to the DEBUG log only
    (never longer than 120), and the key appears nowhere."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    long_body = b"synthetic-error-detail-" + b"x" * 200

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.HTTPError(
            request.full_url,
            503,
            "Service Unavailable",
            {},  # type: ignore[arg-type]
            BytesIO(long_body),
        )

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.DEBUG, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError, match="503") as excinfo,
    ):
        runtime.run(_ROUTE, _make_call())
    message = str(excinfo.value)
    assert message == "groq demo runtime: provider returned HTTP 503"
    assert "synthetic-error-detail" not in message
    assert _FAKE_KEY not in message
    logged = caplog.text
    assert long_body.decode()[:120] in logged
    assert long_body.decode()[:121] not in logged
    assert _FAKE_KEY not in logged


def test_http_error_with_no_readable_body_still_raises_cleanly(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """An HTTPError built with fp=None (no body at all) must not itself raise
    while the runtime is building its diagnostic message."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.HTTPError(
            request.full_url, 403, "Forbidden", {}, None  # type: ignore[arg-type]
        )

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError, match="403"):
        runtime.run(_ROUTE, _make_call())


def test_url_error_raises_runtime_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.URLError("synthetic DNS failure")

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError):
        runtime.run(_ROUTE, _make_call())


def test_malformed_response_raises_runtime_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(b"not json at all")

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError):
        runtime.run(_ROUTE, _make_call())


def test_malformed_response_message_is_fixed_text_and_the_snippet_is_debug_only(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = b"not json at all, and this filler text pushes the body well past " + b"y" * 120

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.DEBUG, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError) as excinfo,
    ):
        runtime.run(_ROUTE, _make_call())
    message = str(excinfo.value)
    assert "not json at all" not in message
    assert _FAKE_KEY not in message
    assert raw.decode()[:120] in caplog.text
    assert raw.decode()[:121] not in caplog.text


def test_empty_choices_raises_runtime_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(json.dumps({"choices": []}).encode())

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError):
        runtime.run(_ROUTE, _make_call())


def test_empty_content_raises_runtime_unavailable_with_fixed_text(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """An empty/whitespace-only reply is refused here, with fixed text and the
    snippet at DEBUG only, rather than silently passed through as an empty
    proposed_code."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = _chat_completion_body("   ")

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.DEBUG, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError, match="empty") as excinfo,
    ):
        runtime.run(_ROUTE, _make_call())
    message = str(excinfo.value)
    assert message == "groq demo runtime: provider returned an empty reply"
    assert raw.decode()[:120] in caplog.text
    assert _FAKE_KEY not in message
    assert _FAKE_KEY not in caplog.text


def test_network_error_message_is_fixed_text_without_the_underlying_reason(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.URLError("synthetic-reason-text")

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with pytest.raises(RuntimeUnavailableError) as excinfo:
        runtime.run(_ROUTE, _make_call())
    assert str(excinfo.value) == "groq demo runtime: network error"


def test_unparseable_report_explanation_reply_message_never_carries_the_reply_text(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """A report-explanation reply that is not the required JSON is refused with
    fixed text; what the model said stays in the DEBUG log, not the exception."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    call = _make_call()
    call = Call(
        kind=Kind.EXTRACTION,
        governance=Governance(
            tenant_id=call.governance.tenant_id,
            use_case="explain-report-figure",
            authority_outcome=AuthorityOutcome.A1,
            risk_tier=RiskTier.T1,
            region="local",
            data_classes=("P0",),
        ),
        subject_ref="report-explain:report-figure",
        input=b"[]",
    )
    raw = _chat_completion_body("synthetic-model-prose, not JSON")

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.DEBUG, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError) as excinfo,
    ):
        runtime.run(_ROUTE, call)
    assert "synthetic-model-prose" not in str(excinfo.value)
    assert "synthetic-model-prose" in caplog.text


# ---------------------------------------------------------------------------
# No network: this suite never calls out.
# ---------------------------------------------------------------------------


def test_run_without_a_stub_would_use_urlopen(monkeypatch: pytest.MonkeyPatch) -> None:
    """Guard: if urlopen is ever reached unstubbed, fail loudly rather than
    silently making a real network call from the test suite."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _guard(*_args: object, **_kwargs: object) -> None:
        raise AssertionError("test attempted a real network call via urlopen")

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _guard)
    with pytest.raises(AssertionError, match="real network call"):
        runtime.run(_ROUTE, _make_call())


# ---------------------------------------------------------------------------
# Token usage (K2): counts only, never fatal, fake bodies only
# ---------------------------------------------------------------------------


def _body_with_usage(usage: object, content: str = "ontology:demo-class") -> bytes:
    doc: dict[str, Any] = {"choices": [{"message": {"content": content}}]}
    if usage is not _ABSENT:
        doc["usage"] = usage
    return json.dumps(doc).encode()


_ABSENT = object()


def _run_with_body(monkeypatch: pytest.MonkeyPatch, body: bytes) -> Any:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(body)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    return runtime.run(_ROUTE, _make_call())


def test_a_well_formed_reply_carries_the_providers_token_counts(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    body = _body_with_usage({"prompt_tokens": 812, "completion_tokens": 14, "total_tokens": 826})
    result = _run_with_body(monkeypatch, body)
    assert result.proposed_code == "ontology:demo-class"
    assert result.input_tokens == 812
    assert result.output_tokens == 14


def test_a_reply_with_no_usage_gives_no_counts_and_still_succeeds(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    result = _run_with_body(monkeypatch, _body_with_usage(_ABSENT))
    assert result.proposed_code == "ontology:demo-class"
    assert result.input_tokens is None
    assert result.output_tokens is None


_BAD_USAGE: list[object] = [
    {"prompt_tokens": -3, "completion_tokens": -1},
    {"prompt_tokens": True, "completion_tokens": False},
    {"prompt_tokens": 1.5, "completion_tokens": 2.0},
    {"prompt_tokens": "812", "completion_tokens": "14"},
    {"prompt_tokens": 10**30, "completion_tokens": 10**30},
    {"prompt_tokens": None, "completion_tokens": None},
    {},
    [],
    "usage",
    7,
    None,
]


@pytest.mark.parametrize("usage", _BAD_USAGE, ids=[repr(u) for u in _BAD_USAGE])
def test_a_reply_with_bad_usage_gives_no_counts_and_still_succeeds(
    monkeypatch: pytest.MonkeyPatch, usage: object
) -> None:
    result = _run_with_body(monkeypatch, _body_with_usage(usage))
    assert result.proposed_code == "ontology:demo-class"
    assert result.input_tokens is None
    assert result.output_tokens is None


def test_one_good_and_one_bad_usage_field_keeps_the_good_one(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    body = _body_with_usage({"prompt_tokens": 40, "completion_tokens": "many"})
    result = _run_with_body(monkeypatch, body)
    assert result.input_tokens == 40
    assert result.output_tokens is None


def test_usage_counts_helper_never_raises_on_odd_documents() -> None:
    usage_counts = groq_demo_runtime.usage_counts
    odd_docs: list[object] = [
        None,
        1,
        "x",
        [],
        {},
        {"usage": None},
        {"usage": {"prompt_tokens": {}}},
    ]
    for doc in odd_docs:
        assert usage_counts(doc) == (None, None)
    assert usage_counts({"usage": {"prompt_tokens": 5, "completion_tokens": 6}}) == (5, 6)


# ---------------------------------------------------------------------------
# Review fixes: nesting, huge integers, any ValueError from json.loads
# ---------------------------------------------------------------------------

_GROQ_SHAPE = "groq demo runtime: provider response was not shaped like a chat completion"
_GROQ_GOOD_PREFIX = b'{"choices":[{"message":{"content":"ontology:demo-class"}}],'
_GROQ_DIGITS = b"9" * 5000


def _expect_groq_unavailable(
    monkeypatch: pytest.MonkeyPatch, body: bytes
) -> RuntimeUnavailableError:
    with pytest.raises(RuntimeUnavailableError) as exc:
        _run_with_body(monkeypatch, body)
    return exc.value


_GROQ_NESTED = {
    "nested-whole-reply": b"[" * 100_000,
    "nested-usage": _GROQ_GOOD_PREFIX + b'"usage":' + b"[" * 100_000 + b"]" * 100_000 + b"}",
}


@pytest.mark.parametrize("body", _GROQ_NESTED.values(), ids=list(_GROQ_NESTED))
def test_groq_a_deeply_nested_reply_is_unavailable_not_a_raw_recursion_error(
    monkeypatch: pytest.MonkeyPatch, body: bytes
) -> None:
    assert str(_expect_groq_unavailable(monkeypatch, body)) == _GROQ_SHAPE


def test_groq_a_deeply_nested_explain_reply_is_not_in_the_required_shape(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    body = json.dumps({"choices": [{"message": {"content": "[" * 100_000}}]}).encode()

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(body)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    base = _make_call(Kind.EXTRACTION)
    call = replace(base, governance=replace(base.governance, use_case="explain-report-figure"))
    with pytest.raises(RuntimeUnavailableError) as exc:
        GroqDemoRuntime().run(_ROUTE, call)
    assert str(exc.value) == "groq demo runtime: provider reply was not in the required shape"


def test_groq_a_5000_digit_prompt_token_count_does_not_fail_a_good_call(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    body = (
        _GROQ_GOOD_PREFIX
        + b'"usage":{"prompt_tokens":'
        + _GROQ_DIGITS
        + b',"completion_tokens":1}}'
    )
    result = _run_with_body(monkeypatch, body)
    assert result.proposed_code == "ontology:demo-class"
    assert result.input_tokens is None
    assert result.output_tokens == 1


def test_groq_a_5000_digit_number_elsewhere_does_not_break_parsing(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    body = _GROQ_GOOD_PREFIX + b'"created":' + _GROQ_DIGITS + b',"usage":{"prompt_tokens":5}}'
    result = _run_with_body(monkeypatch, body)
    assert result.proposed_code == "ontology:demo-class"
    assert result.input_tokens == 5


def test_groq_a_value_error_that_is_not_a_json_decode_error_is_unavailable(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Invalid UTF-8 raises UnicodeDecodeError (a ValueError), not JSONDecodeError.
    body = b'{"choices":[{"message":{"content":"\x80"}}]}'
    assert str(_expect_groq_unavailable(monkeypatch, body)) == _GROQ_SHAPE


# ---------------------------------------------------------------------------
# S3 single-source proofs and bare-path failure tests
# ---------------------------------------------------------------------------


def test_single_source_proof_changed_word_in_tmp_profile_propagates(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Single-source proof 1: a copy of the profile file with ONE changed word
    in the classification prompt causes the runtime to send that changed text,
    and the request body SHA-256 equals the modified profile's content_hash.
    """
    import hashlib as _hashlib

    from ztax_gateway.prompt_profile_file import load_prompt_profiles

    # Read the real profile and alter one word.
    real_profiles = load_prompt_profiles(_PROFILES_PATH)
    real_cls = real_profiles.get("prompt:classification-review-v1")
    assert real_cls is not None
    original_text = real_cls.system_prompt
    modified_text = original_text.replace("DEMO ONLY", "DEMO-MODIFIED-ONLY", 1)
    assert modified_text != original_text

    explain_profile = real_profiles.get("prompt:explain-report-figure-v1")
    assert explain_profile is not None

    # Compute the SHA-256 of the modified text (what the profile would record).
    modified_hash = _hashlib.sha256(modified_text.encode("utf-8")).hexdigest()

    # Write a modified profile JSON to tmp_path.
    modified_profiles_json = json.dumps(
        {
            "profiles": [
                {
                    "profile_id": "prompt:classification-review-v1",
                    "owner": "test",
                    "version": "1.0.0-modified",
                    "system_prompt": modified_text,
                    "max_risk_tier": "T2",
                    "authority_ceiling": "A1",
                    "safety_rules": [],
                },
                {
                    "profile_id": "prompt:explain-report-figure-v1",
                    "owner": "test",
                    "version": "1.0.0",
                    "system_prompt": explain_profile.system_prompt,
                    "max_risk_tier": "T1",
                    "authority_ceiling": "A1",
                    "safety_rules": [],
                },
            ]
        }
    )
    modified_path = tmp_path / "prompt_profiles.modified.json"
    modified_path.write_text(modified_profiles_json, encoding="utf-8")

    # Patch the runtime's shipped-file path and clear the cache.
    monkeypatch.setattr(groq_demo_runtime, "_SHIPPED_PROFILE_PATH", modified_path)
    monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

    # Build a request (bare path, no registry) and check the sent prompt.
    call = _make_call()
    request = build_request(_FAKE_MODEL, _FAKE_KEY, call)
    body = json.loads(request.data)
    sent_system = body["messages"][0]["content"]

    assert sent_system == modified_text
    assert _hashlib.sha256(sent_system.encode("utf-8")).hexdigest() == modified_hash


def test_single_source_proof_no_prompt_string_in_runtime_module_source() -> None:
    """Single-source proof 2: the runtime module source contains neither
    'ontology:<path>' nor 'report-explanation assistant', confirming that the
    prompt text is gone from code.
    """
    source = _MODULE_PATH.read_text(encoding="utf-8")
    assert "ontology:<path>" not in source
    assert "report-explanation assistant" not in source


def test_profile_that_needs_the_approved_list_names_the_missing_setting(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """A profile asking for {{approved_codes}} while the setting is unset names the setting.

    The message is fixed text: it names only ZTAX_ONTOLOGY_APPROVED_LIST, never the path
    or anything read from the file.
    """
    profile = tmp_path / "profiles.json"
    profile.write_text('{"note": "{{approved_codes}}"}', encoding="utf-8")
    monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", str(profile))
    monkeypatch.delenv("ZTAX_ONTOLOGY_APPROVED_LIST", raising=False)
    monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

    with pytest.raises(groq_demo_runtime.GroqDemoConfigError) as exc_info:
        groq_demo_runtime._shipped_profiles()

    err = str(exc_info.value)
    assert "ZTAX_ONTOLOGY_APPROVED_LIST" in err
    assert "is not set" in err
    assert str(profile) not in err
    assert "profiles.json" not in err
    assert exc_info.value.__cause__ is None
    assert exc_info.value.__context__ is None


def test_bare_path_failure_missing_file_gives_fixed_message_no_path(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Bare-path failure: missing shipped file → GroqDemoConfigError with ONE
    fixed message; the path, file content, and exception text never appear.
    """
    missing = Path("/nonexistent/path/prompt_profiles.live-demo.json")
    monkeypatch.setattr(groq_demo_runtime, "_SHIPPED_PROFILE_PATH", missing)
    monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

    with pytest.raises(groq_demo_runtime.GroqDemoConfigError) as exc_info:
        # Trigger the bare-path load by calling system_prompt_for.
        groq_demo_runtime.system_prompt_for("classification-review", Kind.CLASSIFICATION_PROPOSAL)

    err = str(exc_info.value)
    assert err == "groq demo runtime: the shipped prompt-profile file could not be loaded"
    # Path and exception details must not appear.
    assert "nonexistent" not in err
    assert str(missing) not in err
    # __cause__ and __context__ must be None (raised outside the except block).
    assert exc_info.value.__cause__ is None
    assert exc_info.value.__context__ is None


# ---------------------------------------------------------------------------
# ZTAX_GATEWAY_PROMPT_PROFILES environment variable tests (3 tests)
# ---------------------------------------------------------------------------

_REAL_PROFILE_PATH = (
    Path(__file__).resolve().parent.parent / "config" / "prompt_profiles.live-demo.json"
)


class TestShippedProfilesEnvVar:
    """Verify that _shipped_profiles() honours ZTAX_GATEWAY_PROMPT_PROFILES."""

    def test_env_var_set_tools_only_dir(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Env var set, only tools/ copied into tmp_path — prompts load without config/."""
        import shutil

        # Copy the whole tools/ folder into tmp_path so there is no config/ sibling.
        tools_src = Path(__file__).resolve().parent.parent / "tools"
        shutil.copytree(tools_src, tmp_path / "tools")

        # Place the real profile file at an arbitrary location inside tmp_path.
        profile_dest = tmp_path / "prompt_profiles.json"
        shutil.copy2(_REAL_PROFILE_PATH, profile_dest)

        # Point the env var to that file and invalidate the module-level cache.
        monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", str(profile_dest))
        monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

        registry = groq_demo_runtime._shipped_profiles()
        assert registry is not None
        # Both shipped profiles must be present — loading succeeded without config/.
        assert registry.get("prompt:classification-review-v1") is not None
        assert registry.get("prompt:explain-report-figure-v1") is not None

    def test_env_var_set_to_missing_file_raises_fixed_error(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Env var set to a nonexistent file → fixed GroqDemoConfigError, no path leaked."""
        missing = tmp_path / "does_not_exist.json"
        monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", str(missing))
        monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

        with pytest.raises(groq_demo_runtime.GroqDemoConfigError) as exc_info:
            groq_demo_runtime._shipped_profiles()

        err = str(exc_info.value)
        assert err == "groq demo runtime: the shipped prompt-profile file could not be loaded"
        # Path must not appear in the error message.
        assert str(missing) not in err
        assert "does_not_exist" not in err
        # __cause__ and __context__ must be None (raised outside the except block).
        assert exc_info.value.__cause__ is None
        assert exc_info.value.__context__ is None

    def test_env_var_unset_uses_repo_fallback(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Env var absent → _shipped_profiles() falls back to the repo path and succeeds."""
        monkeypatch.delenv("ZTAX_GATEWAY_PROMPT_PROFILES", raising=False)
        monkeypatch.setattr(groq_demo_runtime, "_LOADED_PROFILES", None)

        registry = groq_demo_runtime._shipped_profiles()
        assert registry is not None
        # Both shipped profiles must be present (repo fallback works).
        assert registry.get("prompt:classification-review-v1") is not None
        assert registry.get("prompt:explain-report-figure-v1") is not None


# ---------------------------------------------------------------------------
# Part 2 & 3: INFO logging, finish_reason sanitisation, speed
# ---------------------------------------------------------------------------


def _body_with_finish_reason(content: str, finish_reason: str, completion_tokens: int = 5) -> bytes:
    """Return a minimal chat-completion JSON body with the given finish_reason."""
    return json.dumps(
        {
            "choices": [
                {
                    "message": {"content": content},
                    "finish_reason": finish_reason,
                }
            ],
            "usage": {"prompt_tokens": 20, "completion_tokens": completion_tokens},
        }
    ).encode()


def test_empty_reply_with_finish_reason_length_logs_info_and_raises(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """Empty content + finish_reason='length' → RuntimeUnavailableError with
    the expected fixed message AND an INFO log containing finish_reason=length
    and the max_tokens value."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = _body_with_finish_reason("", "length", completion_tokens=256)

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError, match="empty"),
    ):
        runtime.run(_ROUTE, _make_call())

    info_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.INFO)
    assert "finish_reason=length" in info_text
    assert "max_tokens=256" in info_text


def test_http_429_info_log_contains_status_code_not_body(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """HTTP 429 → INFO log has the status code but NOT the provider body text."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    secret_body = b"rate-limit-secret-detail-xyz"

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        raise urllib.error.HTTPError(
            request.full_url, 429, "Too Many Requests", {}, BytesIO(secret_body)  # type: ignore[arg-type]
        )

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with (
        caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"),
        pytest.raises(RuntimeUnavailableError),
    ):
        runtime.run(_ROUTE, _make_call())

    info_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.INFO)
    assert "429" in info_text
    assert "rate-limit-secret-detail-xyz" not in info_text


def test_unknown_finish_reason_logged_as_other(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """An unknown finish_reason (e.g. 'banana') is logged as 'other', never verbatim."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = _body_with_finish_reason("ontology:demo-class", "banana")

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"):
        runtime.run(_ROUTE, _make_call())

    info_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.INFO)
    assert "finish_reason=other" in info_text
    assert "banana" not in info_text


def test_no_info_or_warning_log_contains_prompt_key_or_reply_body(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """INFO and WARNING log lines must never contain the API key, prompt text,
    or raw reply body."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    secret_reply_body = "ontology:demo-class-SECRET-CONTENT"
    raw = _body_with_finish_reason(secret_reply_body, "stop")

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    with caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"):
        runtime.run(_ROUTE, _make_call())

    sensitive = [_FAKE_KEY, "SECRET-CONTENT", "DEMO ONLY"]
    for record in caplog.records:
        if record.levelno in (logging.INFO, logging.WARNING):
            msg = record.getMessage()
            for s in sensitive:
                assert s not in msg, f"Sensitive string {s!r} found in log: {msg!r}"


def test_speed_logging_normal_call(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """A call finishing in 500 ms logs elapsed_ms=500 at INFO and no WARNING."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = _body_with_finish_reason("ontology:demo-class", "stop")

    times = iter([0.0, 0.5])

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    monkeypatch.setattr(groq_demo_runtime.time, "monotonic", lambda: next(times))
    with caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"):
        runtime.run(_ROUTE, _make_call())

    info_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.INFO)
    assert "elapsed_ms=500" in info_text
    warn_records = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert warn_records == []


def test_speed_logging_slow_call_emits_warning(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    """A call finishing in 2500 ms logs elapsed_ms=2500 at INFO and a WARNING
    mentioning the Go side's 5 s deadline."""
    monkeypatch.setenv("GROQ_API_KEY", _FAKE_KEY)
    monkeypatch.setenv("GROQ_MODEL", _FAKE_MODEL)
    runtime = GroqDemoRuntime()
    raw = _body_with_finish_reason("ontology:demo-class", "stop")

    times = iter([0.0, 2.5])

    def _fake_urlopen(request: Any, timeout: float) -> _FakeHTTPResponse:
        return _FakeHTTPResponse(raw)

    monkeypatch.setattr(groq_demo_runtime.urllib.request, "urlopen", _fake_urlopen)
    monkeypatch.setattr(groq_demo_runtime.time, "monotonic", lambda: next(times))
    with caplog.at_level(logging.INFO, logger="ztax_gateway.groq_demo_runtime"):
        runtime.run(_ROUTE, _make_call())

    info_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.INFO)
    assert "elapsed_ms=2500" in info_text
    warn_text = " ".join(r.getMessage() for r in caplog.records if r.levelno == logging.WARNING)
    assert "slow call" in warn_text
    assert "5 s" in warn_text
