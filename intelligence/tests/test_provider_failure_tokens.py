"""Provider failures are named, logged at warning and counted (review items 5, 6 and 8).

A provider failure (a 429, a timeout, a reply the token cap cut off) used to log at debug
level and count only as ``unavailable``. These tests pin that each one now carries a fixed
token, is logged once at warning with that token and nothing the provider wrote, and is
counted under its own kind. They also cover the explanation outcome metric (review item 9)
and the error type in the unhandled-error line, and the fake runtime for a decision with no
components.
"""

from __future__ import annotations

import base64
import json
import logging
import re
from typing import Any

import pytest

from ztax_gateway import hosted_runtime
from ztax_gateway.evidence_sink import InMemoryEvidenceSink
from ztax_gateway.explanation_reply import shape_explanation_fields
from ztax_gateway.fake_runtime import BASE_STACK_CANNED, FakeRuntime
from ztax_gateway.gateway_metrics import GatewayMetrics
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.provenance import AuthorityOutcome, RiskTier
from ztax_gateway.runtime import ModelRuntime, Result, Route, RoutingTable, RuntimeUnavailableError
from ztax_gateway.server import Gateway
from ztax_gateway.wire import Call, Kind

_TENANT = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e01"
_REGION = "euc1-dev-01"
_DECISION_UC = "explain-decision-rules"
_OBLIGATION_UC = "explain-obligation-row"


# --- the tokens -----------------------------------------------------------------------------


def test_a_runtime_error_has_no_token_unless_one_is_given() -> None:
    assert RuntimeUnavailableError("x").token is None
    assert RuntimeUnavailableError("x", token="provider_429").token == "provider_429"


@pytest.mark.parametrize(
    ("failure", "token"),
    [
        (hosted_runtime._fail_hosted_http(429), "provider_429"),
        (hosted_runtime._fail_hosted_http(500), "provider_http_error"),
        (hosted_runtime._FAIL_TIMEOUT, "provider_timeout"),
        (hosted_runtime._FAIL_NETWORK, "provider_network"),
        (hosted_runtime._FAIL_REDIRECT, "provider_redirect"),
        (hosted_runtime._FAIL_TOO_LARGE, "provider_too_large"),
        (hosted_runtime._FAIL_EMPTY, "provider_empty"),
        (hosted_runtime._FAIL_SHAPE, "provider_bad_shape"),
        (hosted_runtime._FAIL_REQUIRED_SHAPE, "provider_bad_shape"),
    ],
)
def test_each_hosted_failure_has_a_fixed_token_and_is_logged_at_warning(
    failure: str, token: str, caplog: pytest.LogCaptureFixture
) -> None:
    with caplog.at_level(logging.WARNING, logger="ztax_gateway.hosted_runtime"):
        err = hosted_runtime._provider_failure(failure)
    assert err.token == token
    assert str(err) == failure
    records = [r for r in caplog.records if r.name == "ztax_gateway.hosted_runtime"]
    assert [r.levelno for r in records] == [logging.WARNING]
    assert records[0].getMessage() == f"provider_failure token={token}"


def test_a_cut_off_reply_is_truncated_whatever_its_shape() -> None:
    err = hosted_runtime._provider_failure(hosted_runtime._FAIL_REQUIRED_SHAPE, cut_off=True)
    assert err.token == "truncated"


@pytest.mark.parametrize(
    ("doc", "expected"),
    [
        ({"choices": [{"finish_reason": "length"}]}, True),
        ({"choices": [{"finish_reason": "stop"}]}, False),
        ({"choices": []}, False),
        ({"choices": "x"}, False),
        ({}, False),
        (None, False),
        ([], False),
    ],
)
def test_cut_off_reads_only_the_finish_reason_length(doc: object, expected: bool) -> None:
    assert hosted_runtime._cut_off(doc) is expected


# --- the gateway counts them ----------------------------------------------------------------


class _Raises(ModelRuntime):
    def __init__(self, exc: Exception) -> None:
        self._exc = exc

    def run(self, route: Route, call: Call) -> Result:
        raise self._exc


class _Answers(ModelRuntime):
    def __init__(self, fields: dict[str, str]) -> None:
        self._fields = fields

    def run(self, route: Route, call: Call) -> Result:
        return Result(fields=dict(self._fields))


def _gateway(runtime: ModelRuntime, use_case: str = _DECISION_UC) -> Gateway:
    registry = UseCaseRegistry()
    registry.register(
        UseCase(
            use_case_id=use_case,
            owner="team-ai",
            description="provider failure test",
            max_risk_tier=RiskTier.T1,
            max_authority=AuthorityOutcome.A1,
            permitted_regions=frozenset({_REGION}),
            permitted_data_classes=frozenset({"P0"}),
        )
    )
    prompt = f"prompt:{use_case}-v1"
    routes = RoutingTable({use_case: Route("model:fake@1", "provider:fake", prompt)})
    return Gateway(
        registry,
        routes,
        runtime,
        _REGION,
        "0.0.0-test",
        evidence_sink=InMemoryEvidenceSink(),
        metrics=GatewayMetrics(registered_use_cases=[use_case]),
    )


def _raw(payload: dict[str, Any], use_case: str = _DECISION_UC) -> bytes:
    return json.dumps(
        {
            "kind": Kind.EXTRACTION.value,
            "governance": {
                "tenant_id": _TENANT,
                "use_case": use_case,
                "authority_outcome": "A1",
                "risk_tier": "T1",
                "region": _REGION,
                "data_classes": ["P0"],
            },
            "subject_ref": "decision-1",
            "input_b64": base64.b64encode(json.dumps(payload).encode()).decode(),
        }
    ).encode()


_ROWS = {
    "kind": "decision-rules",
    "rows": [{"id": "DEC-A", "outcome": "RESOLVED", "placeholders": ["customer_tax"]}],
}


def _invoke_failing(exc: Exception) -> str:
    gateway = _gateway(_Raises(exc))
    with pytest.raises(Exception, match=r"unavailable|UNAVAILABLE"):
        gateway.invoke(_raw(_ROWS))
    return gateway.metrics.render_prometheus()


def test_a_tokened_failure_is_counted_under_its_token() -> None:
    text = _invoke_failing(RuntimeUnavailableError("429", token="provider_429"))
    assert 'ztax_gateway_runtime_errors_total{kind="provider_429"} 1' in text


def test_a_failure_with_no_token_is_still_counted_as_unavailable() -> None:
    text = _invoke_failing(RuntimeUnavailableError("down"))
    assert 'ztax_gateway_runtime_errors_total{kind="unavailable"} 1' in text


def test_the_unhandled_error_names_its_type_and_never_its_text(
    caplog: pytest.LogCaptureFixture,
) -> None:
    secret = "provider-said-this-secret-text"
    gateway = _gateway(_Raises(ValueError(secret)))
    with caplog.at_level(logging.ERROR, logger="ztax_gateway"), pytest.raises(ValueError):
        gateway.invoke(_raw(_ROWS))
    messages = [r.getMessage() for r in caplog.records if r.levelno == logging.ERROR]
    assert any("error_type=ValueError" in m for m in messages)
    assert all(secret not in m for m in messages)


# --- the explanation outcome metric ---------------------------------------------------------


def test_an_answer_and_a_refusal_are_counted_with_their_reason_codes() -> None:
    answered = _gateway(
        _Answers(
            {
                "explanation": "Rules applied.",
                "cited_ids": '["DEC-A"]',
                "abstain": "false",
                "reason": "",
            }
        )
    )
    answered.invoke(_raw(_ROWS))
    refused = _gateway(
        _Answers(
            {
                "explanation": "The tax is 20.",
                "cited_ids": '["DEC-A"]',
                "abstain": "false",
                "reason": "",
            }
        )
    )
    refused.invoke(_raw(_ROWS))
    abstained = _gateway(
        _Answers({"explanation": "", "cited_ids": "[]", "abstain": "true", "reason": "no basis"})
    )
    abstained.invoke(_raw(_ROWS))

    a = answered.metrics.render_prometheus()
    r = refused.metrics.render_prometheus()
    b = abstained.metrics.render_prometheus()
    assert 'ztax_gateway_explanation_outcomes_total{status="ANSWERED",reason="none"} 1' in a
    metric = "ztax_gateway_explanation_outcomes_total"
    assert f'{metric}{{status="REFUSED",reason="DECISION_TEXT_HAS_DIGIT"}} 1' in r
    assert f'{metric}{{status="ABSTAINED",reason="MODEL_ABSTAINED"}} 1' in b


def test_a_value_that_is_not_a_fixed_token_is_counted_as_other() -> None:
    metrics = GatewayMetrics()
    metrics.observe_explanation("REFUSED", "the model said: 20 dollars")
    metrics.observe_explanation("made-up", "")
    text = metrics.render_prometheus()
    assert 'ztax_gateway_explanation_outcomes_total{status="REFUSED",reason="other"} 1' in text
    assert 'ztax_gateway_explanation_outcomes_total{status="other",reason="none"} 1' in text
    assert "dollars" not in text


def test_other_use_cases_do_not_count_explanation_outcomes() -> None:
    gateway = _gateway(FakeRuntime(), use_case="classification-review")
    assert "explanation_outcomes_total{" not in gateway.metrics.render_prometheus()


# --- the fake runtime for a decision with no components --------------------------------------


def _fake_reply(rows: dict[str, Any], use_case: str = _DECISION_UC) -> dict[str, str]:
    gateway = _gateway(FakeRuntime(canned=BASE_STACK_CANNED), use_case=use_case)
    fields: dict[str, str] = json.loads(gateway.invoke(_raw(rows, use_case)))["fields"]
    return fields


def test_a_decision_with_no_components_gets_an_answer_the_core_accepts() -> None:
    rows = {
        "kind": "decision-rules",
        "rows": [
            {
                "id": "DEC-A",
                "outcome": "RESOLVED",
                "items": [{"service": "MOBILE_VOICE", "components": []}],
                "placeholders": ["bundle_id", "currency", "customer_tax", "net"],
            }
        ],
    }
    fields = _fake_reply(rows)
    assert fields["status"] == "ANSWERED"
    names = set(re.findall(r"\{([a-z][a-z0-9_]*)\}", fields["explanation"]))
    assert names and names <= {"bundle_id", "currency", "customer_tax", "net"}
    assert json.loads(fields["cited_ids"]) == ["DEC-A"]


def test_a_decision_that_offers_no_placeholder_gets_text_with_none() -> None:
    rows = {"kind": "decision-rules", "rows": [{"id": "DEC-A", "placeholders": []}]}
    fields = _fake_reply(rows)
    assert fields["status"] == "ANSWERED"
    assert "{" not in fields["explanation"]


def test_a_decision_with_a_component_still_names_it() -> None:
    rows = {
        "kind": "decision-rules",
        "rows": [{"id": "DEC-A", "placeholders": ["c1_id", "c1_amount", "net"]}],
    }
    fields = _fake_reply(rows)
    assert "{c1_id}" in fields["explanation"] and "{c1_amount}" in fields["explanation"]


def test_the_fake_cites_the_obligation_id_it_was_given() -> None:
    rows = {"kind": "obligation-row", "rows": [{"id": "OBL-REAL-42", "status": "OPEN"}]}
    fields = _fake_reply(rows, use_case=_OBLIGATION_UC)
    assert json.loads(fields["cited_ids"]) == ["OBL-REAL-42"]
    assert fields["status"] in {"ANSWERED", "REFUSED"}


def test_the_gateway_checks_only_the_shape_of_a_placeholder_name() -> None:
    # The gateway never sees the names the core offers, so it cannot refuse an unlisted
    # one. That is why the fake uses only listed names: the core refuses any other.
    out = shape_explanation_fields(
        {"explanation": "The figure is {c9_amount}.", "cited_ids": '["DEC-A"]', "abstain": "false"},
        b"{}",
        _DECISION_UC,
    )
    assert out["status"] == "ANSWERED"  # the gateway only checks the shape; the core decides
