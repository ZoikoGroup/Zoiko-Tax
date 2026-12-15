"""The Gateway sets ``status`` on an obligation explanation, after the guard has run.

The core accepts explanation text only when the reply says ``status: ANSWERED``. These tests
pin what sets each status, that the model cannot set it, that the model's own fields are left
alone, that nothing here ever raises, and that the real Gateway path carries the result.
"""

from __future__ import annotations

import base64
import json
import re
from typing import Any

import pytest

from ztax_gateway.evidence_sink import InMemoryEvidenceSink
from ztax_gateway.explanation_reply import (
    STATUS_ABSTAINED,
    STATUS_ANSWERED,
    STATUS_REFUSED,
    VALIDATOR_VERSION,
    applies_to,
    shape_explanation_fields,
)
from ztax_gateway.fake_runtime import BASE_STACK_CANNED, FakeRuntime
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.provenance import AuthorityOutcome, RiskTier
from ztax_gateway.runtime import ModelRuntime, Result, Route, RoutingTable
from ztax_gateway.server import Gateway
from ztax_gateway.wire import Call, Governance, Kind

_OBLIGATION_ID = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e0f"
_TENANT = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e01"
_USE_CASE = "explain-obligation-row"
_REGION = "euc1-dev-01"

# What the core sends for one row: every value a string, the id first.
_ROW = {
    "id": _OBLIGATION_ID,
    "type": "VAT_RETURN",
    "duty": "FILE",
    "jurisdiction": "XT",
    "authority": "XT-Tax-Authority",
    "periodStart": "2026-11-01",
    "periodEnd": "2026-11-30",
    "dueDate": "2026-12-20",
    "timezone": "UTC",
    "status": "OPEN",
    "effectiveStatus": "OPEN",
}
_GOOD_TEXT = (
    f"Obligation {_OBLIGATION_ID} is a VAT_RETURN for XT, covering 2026-11-01 to 2026-11-30, "
    "due 2026-12-20. Its status is OPEN."
)


def _envelope(rows: list[dict[str, str]] | None = None) -> bytes:
    return json.dumps({"kind": "obligation-row", "rows": rows or [_ROW]}).encode()


def _fields(**over: str) -> dict[str, str]:
    base = {
        "explanation": _GOOD_TEXT,
        "cited_ids": json.dumps([_OBLIGATION_ID]),
        "abstain": "false",
        "reason": "",
    }
    base.update(over)
    return base


# --- the status ---------------------------------------------------------------------------


def test_an_explanation_that_passes_the_guard_is_answered() -> None:
    out = shape_explanation_fields(_fields(), _envelope())
    assert out["status"] == STATUS_ANSWERED
    assert out["reason_code"] == ""
    assert out["validator_version"] == VALIDATOR_VERSION
    assert out["explanation"] == _GOOD_TEXT


def test_the_validator_version_has_the_shape_the_core_accepts() -> None:
    # The core's validatorVersionRE: ^[A-Za-z0-9._@-]{1,64}$
    assert re.fullmatch(r"[A-Za-z0-9._@-]{1,64}", VALIDATOR_VERSION)


def test_a_citation_of_another_row_is_refused() -> None:
    out = shape_explanation_fields(_fields(cited_ids='["OBL-999"]'), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_FOREIGN_CITATION")


def test_a_number_that_is_not_in_the_row_is_refused() -> None:
    text = f"Obligation {_OBLIGATION_ID} owes 12,345 for 2026-11-01 to 2026-11-30."
    out = shape_explanation_fields(_fields(explanation=text), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_NUMBER_NOT_IN_ROWS")


def test_a_status_word_that_is_not_the_rows_is_refused() -> None:
    text = f"Obligation {_OBLIGATION_ID} has been FILED."
    out = shape_explanation_fields(_fields(explanation=text), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_STATUS_MISMATCH")


@pytest.mark.parametrize("cited", ["[]", "not json", '{"a": 1}', "[1, 2]", '[""]'])
def test_a_missing_or_malformed_citation_is_refused(cited: str) -> None:
    out = shape_explanation_fields(_fields(cited_ids=cited), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_NO_CITATION")


def test_a_reply_with_no_cited_ids_field_is_refused() -> None:
    fields = _fields()
    del fields["cited_ids"]
    out = shape_explanation_fields(fields, _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_NO_CITATION")


@pytest.mark.parametrize("text", ["", "   ", "\n"])
def test_an_empty_explanation_is_refused(text: str) -> None:
    out = shape_explanation_fields(_fields(explanation=text), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "EXPLANATION_EMPTY")


def test_a_model_that_abstains_is_abstained_whatever_else_it_says() -> None:
    out = shape_explanation_fields(_fields(abstain="true", reason="not enough"), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_ABSTAINED, "MODEL_ABSTAINED")
    # An abstain needs no readable rows.
    out = shape_explanation_fields(_fields(abstain="true"), b"not json")
    assert out["status"] == STATUS_ABSTAINED


@pytest.mark.parametrize(
    "raw",
    [
        b"not json",
        b"",
        b"null",
        b"{}",
        b'{"rows": []}',
        b'{"rows": "x"}',
        b'{"rows": [1]}',
        b'{"rows": [{"type": "x"}]}',
        b'{"rows": [{"id": ""}]}',
        b'{"rows": [{"id": 7}]}',
        b"[]",
    ],
)
def test_rows_that_cannot_be_read_refuse_the_answer(raw: bytes) -> None:
    out = shape_explanation_fields(_fields(), raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "GUARD_ROWS_UNREADABLE")


def test_the_demo_services_bare_array_of_rows_is_read_too() -> None:
    out = shape_explanation_fields(_fields(), json.dumps([_ROW]).encode())
    assert out["status"] == STATUS_ANSWERED


# --- the model cannot set it ---------------------------------------------------------------


def test_a_status_the_model_wrote_is_overwritten() -> None:
    wrong = _fields(
        cited_ids='["OBL-999"]', status="ANSWERED", reason_code="OK", validator_version="evil@9"
    )
    out = shape_explanation_fields(wrong, _envelope())
    assert out["status"] == STATUS_REFUSED
    assert out["reason_code"] == "GUARD_FOREIGN_CITATION"
    assert out["validator_version"] == VALIDATOR_VERSION


# --- the model's own fields are left alone -------------------------------------------------


def test_the_models_own_fields_are_kept_when_refused() -> None:
    fields = _fields(cited_ids='["OBL-999"]', reason="because")
    out = shape_explanation_fields(fields, _envelope())
    for key, value in fields.items():
        assert out[key] == value
    assert set(out) - set(fields) == {"status", "reason_code", "validator_version"}


def test_an_answered_reply_carries_a_well_formed_cited_ids_array() -> None:
    out = shape_explanation_fields(_fields(cited_ids=f'[ "{_OBLIGATION_ID}" ]'), _envelope())
    assert out["status"] == STATUS_ANSWERED
    assert json.loads(out["cited_ids"]) == [_OBLIGATION_ID]


def test_the_input_fields_are_not_modified() -> None:
    fields = _fields()
    before = dict(fields)
    shape_explanation_fields(fields, _envelope())
    assert fields == before


# --- it never raises -----------------------------------------------------------------------


@pytest.mark.parametrize(
    "fields",
    [
        None,
        {},
        {"explanation": None, "cited_ids": None},
        {"explanation": 5, "cited_ids": 7},
        {"explanation": "x" * 100_000, "cited_ids": '["a"]'},
    ],
)
def test_odd_fields_never_raise_and_never_answer(fields: Any) -> None:
    out = shape_explanation_fields(fields, _envelope())
    assert out["status"] in (STATUS_REFUSED, STATUS_ABSTAINED)
    assert out["validator_version"] == VALIDATOR_VERSION


def test_a_failure_inside_the_check_is_refused_with_a_fixed_reason(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    import ztax_gateway.explanation_reply as module

    def boom(*args: Any, **kwargs: Any) -> Any:
        raise RuntimeError("provider text that must not travel")

    monkeypatch.setattr(module, "check_guard", boom)
    out = shape_explanation_fields(_fields(), _envelope())
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "EXPLANATION_CHECK_FAILED")
    assert "provider text" not in json.dumps(out)


# --- where it applies ----------------------------------------------------------------------


def _call(use_case: str, kind: Kind) -> Call:
    return Call(
        kind=kind,
        governance=Governance(
            tenant_id=_TENANT,
            use_case=use_case,
            authority_outcome=AuthorityOutcome.A1,
            risk_tier=RiskTier.T1,
            region=_REGION,
            data_classes=("P0",),
        ),
        subject_ref=_OBLIGATION_ID,
        input=_envelope(),
    )


def test_it_applies_only_to_the_obligation_explainer_as_an_extraction() -> None:
    assert applies_to(_call("explain-obligation-row", Kind.EXTRACTION))
    assert not applies_to(_call("explain-obligation-row", Kind.SUGGESTION))
    assert not applies_to(_call("explain-report-figure", Kind.EXTRACTION))
    assert not applies_to(_call("explain-shadow-variance", Kind.EXTRACTION))
    assert not applies_to(_call("classification-review", Kind.CLASSIFICATION_PROPOSAL))


# --- through the real Gateway --------------------------------------------------------------


class _Answers(ModelRuntime):
    def __init__(self, fields: dict[str, str]) -> None:
        self._fields = fields

    def run(self, route: Route, call: Call) -> Result:
        return Result(fields=dict(self._fields))


def _gateway(runtime: ModelRuntime, use_case: str = _USE_CASE) -> Gateway:
    registry = UseCaseRegistry()
    registry.register(
        UseCase(
            use_case_id=use_case,
            owner="team-ai",
            description="explanation reply test",
            max_risk_tier=RiskTier.T1,
            max_authority=AuthorityOutcome.A1,
            permitted_regions=frozenset({_REGION}),
            permitted_data_classes=frozenset({"P0"}),
        )
    )
    routes = RoutingTable(
        {use_case: Route("model:fake@1", "provider:fake", "prompt:explain-obligation-row-v1")}
    )
    return Gateway(
        registry, routes, runtime, _REGION, "0.0.0-test", evidence_sink=InMemoryEvidenceSink()
    )


def _raw(use_case: str, kind: str, payload: bytes) -> bytes:
    return json.dumps(
        {
            "kind": kind,
            "governance": {
                "tenant_id": _TENANT,
                "use_case": use_case,
                "authority_outcome": "A1",
                "risk_tier": "T1",
                "region": _REGION,
                "data_classes": ["P0"],
            },
            "subject_ref": _OBLIGATION_ID,
            "input_b64": base64.b64encode(payload).decode(),
        }
    ).encode()


def _reply_fields(gateway: Gateway, raw: bytes) -> dict[str, str]:
    fields: dict[str, str] = json.loads(gateway.invoke(raw))["fields"]
    return fields


def test_the_gateway_reply_carries_answered_for_a_good_explanation() -> None:
    gateway = _gateway(_Answers(_fields()))
    fields = _reply_fields(gateway, _raw(_USE_CASE, "EXTRACTION", _envelope()))
    assert fields["status"] == STATUS_ANSWERED
    assert fields["explanation"] == _GOOD_TEXT
    assert fields["validator_version"] == VALIDATOR_VERSION


def test_the_gateway_reply_carries_refused_when_the_model_cites_a_foreign_row() -> None:
    gateway = _gateway(_Answers(_fields(cited_ids='["OBL-999"]')))
    fields = _reply_fields(gateway, _raw(_USE_CASE, "EXTRACTION", _envelope()))
    assert (fields["status"], fields["reason_code"]) == (STATUS_REFUSED, "GUARD_FOREIGN_CITATION")


def test_the_base_stack_fake_cites_the_row_the_core_sent_so_it_is_answered() -> None:
    # The fake cites the first row it was given (see fake_runtime._citing_the_row_sent), so on
    # the base stack the core's real obligation id is the cited id and the answer passes.
    gateway = _gateway(FakeRuntime(canned=BASE_STACK_CANNED))
    fields = _reply_fields(gateway, _raw(_USE_CASE, "EXTRACTION", _envelope()))
    assert fields["status"] == STATUS_ANSWERED
    assert json.loads(fields["cited_ids"]) == [_OBLIGATION_ID]
    assert "No model was called" in fields["explanation"]
    assert fields["validator_version"] == VALIDATOR_VERSION


def test_the_base_stack_fake_with_rows_that_cannot_be_read_is_refused() -> None:
    # No readable rows: the fake keeps its fixed id, and the gateway cannot check anything.
    gateway = _gateway(FakeRuntime(canned=BASE_STACK_CANNED))
    fields = _reply_fields(gateway, _raw(_USE_CASE, "EXTRACTION", b"not json"))
    assert fields["status"] == STATUS_REFUSED


def test_the_fake_models_answer_passes_against_the_demo_row_it_names() -> None:
    gateway = _gateway(FakeRuntime(canned=BASE_STACK_CANNED))
    rows = json.dumps([{"id": "OBL-001", "status": "OPEN"}]).encode()
    fields = _reply_fields(gateway, _raw(_USE_CASE, "EXTRACTION", rows))
    assert fields["status"] == STATUS_ANSWERED


def test_other_explainers_get_no_status() -> None:
    other = "explain-report-figure"
    gateway = _gateway(_Answers(_fields()), use_case=other)
    fields = _reply_fields(gateway, _raw(other, "EXTRACTION", _envelope()))
    assert "status" not in fields and "reason_code" not in fields


def test_a_classification_reply_gets_no_status() -> None:
    use_case = "classification-review"
    runtime = FakeRuntime(canned=BASE_STACK_CANNED)
    registry = UseCaseRegistry()
    registry.register(
        UseCase(
            use_case_id=use_case,
            owner="team-ai",
            description="classification",
            max_risk_tier=RiskTier.T2,
            max_authority=AuthorityOutcome.A1,
            permitted_regions=frozenset({_REGION}),
            permitted_data_classes=frozenset({"P0"}),
        )
    )
    routes = RoutingTable(
        {use_case: Route("model:fake@1", "provider:fake", "prompt:classification-review-v1")}
    )
    gateway = Gateway(
        registry, routes, runtime, _REGION, "0.0.0-test", evidence_sink=InMemoryEvidenceSink()
    )
    raw = _raw(use_case, "CLASSIFICATION_PROPOSAL", b'{"description": "Mobile voice plan"}')
    reply = json.loads(gateway.invoke(raw))
    assert "status" not in reply.get("fields", {})
    assert reply["proposed_code"] == "ontology:telecom/voice/mobile"
