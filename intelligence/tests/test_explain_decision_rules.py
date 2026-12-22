"""The ``explain-decision-rules`` use case (PROVISIONAL, written from its description).

The model sees labels only (rule id, version, tax type, treatment), never an amount, and writes
digit-free text with placeholders such as ``{customer_tax}``. The Go core fills the engine's
exact figures in after the reply passes the Gateway's checks. These tests pin:

* the registry entries, the prompt profile and the prompt the runtime sends;
* what makes each status (no rows exist, so the row guard does not apply);
* that a model cannot set its own status, and the other explainers are unchanged;
* the real Gateway path, with the base-stack fake.

To be reconciled with the backend owner's patch when it arrives: the label fields, whether
``cited_ids`` is needed, and the set of placeholder names the core accepts.
"""

from __future__ import annotations

import base64
import json
import re
from pathlib import Path
from typing import Any

import pytest

from ztax_gateway import local_runtime
from ztax_gateway.evidence_sink import InMemoryEvidenceSink
from ztax_gateway.explanation_reply import (
    DECISION_RULES_USE_CASE,
    DECISION_RULES_VALIDATOR_VERSION,
    EXPLAIN_STATUS_USE_CASES,
    STATUS_ABSTAINED,
    STATUS_ANSWERED,
    STATUS_REFUSED,
    VALIDATOR_VERSION,
    shape_explanation_fields,
)
from ztax_gateway.fake_runtime import BASE_STACK_CANNED, FakeRuntime
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.provenance import AuthorityOutcome, RiskTier
from ztax_gateway.runtime import ModelRuntime, Result, Route, RoutingTable
from ztax_gateway.server import Gateway
from ztax_gateway.wire import Call, Kind

_ROOT = Path(__file__).resolve().parent.parent
_USE_CASE = "explain-decision-rules"
_PROFILE_ID = "prompt:explain-decision-rules-v1"
_TENANT = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e01"
_REGION = "euc1-dev-01"

# What the core sends for one decision: labels only, no amount and no jurisdiction code.
_LABELS = json.dumps(
    {
        "kind": "decision-rules",
        "rows": [
            {
                "id": "RULE-STD-VAT",
                "ruleVersion": "v3",
                "taxType": "VAT",
                "treatment": "STANDARD",
            }
        ],
    }
).encode()
_ROW_ID = "RULE-STD-VAT"
_GOOD = "The standard VAT treatment applied to this decision, so the tax is {customer_tax}."


def _fields(**over: str) -> dict[str, str]:
    base = {"explanation": _GOOD, "cited_ids": '["RULE-STD-VAT"]', "abstain": "false", "reason": ""}
    base.update(over)
    return base


def _shape(**over: str) -> dict[str, str]:
    return shape_explanation_fields(_fields(**over), _LABELS, _USE_CASE)


# --- registries and profile ---------------------------------------------------------------


@pytest.mark.parametrize(
    ("file", "model", "provider"),
    [
        ("registry.dev.json", "model:fake-v1", "provider:fake"),
        ("registry.live-demo.json", "model:groq-live-demo", "provider:groq-demo"),
    ],
)
def test_the_registry_entry_is_p0_t1_a1_and_routes_to_its_own_profile(
    file: str, model: str, provider: str
) -> None:
    doc = json.loads((_ROOT / "config" / file).read_text(encoding="utf-8"))
    entries = [u for u in doc["use_cases"] if u["use_case_id"] == _USE_CASE]
    assert len(entries) == 1
    entry = entries[0]
    assert (entry["max_risk_tier"], entry["max_authority"]) == ("T1", "A1")
    assert entry["permitted_data_classes"] == ["P0"]
    assert entry["suspended"] is False
    assert entry["route"] == {
        "model_profile": model,
        "provider_profile": provider,
        "prompt_profile": _PROFILE_ID,
    }
    assert _USE_CASE not in doc["killed"]


def _profile() -> dict[str, Any]:
    doc = json.loads((_ROOT / "config" / "prompt_profiles.live-demo.json").read_text("utf-8"))
    found = [p for p in doc["profiles"] if p["profile_id"] == _PROFILE_ID]
    assert len(found) == 1
    profile: dict[str, Any] = found[0]
    return profile


def test_the_profile_tier_and_authority_match_the_registry_entry() -> None:
    profile = _profile()
    assert (profile["max_risk_tier"], profile["authority_ceiling"]) == ("T1", "A1")


def test_the_runtime_sends_exactly_the_profile_text() -> None:
    # local_runtime holds a copy of the prompt; it must never drift from the profile file.
    assert _profile()["system_prompt"] == local_runtime._DECISION_RULES_SYSTEM_PROMPT


def test_the_prompt_asks_for_no_digits_and_for_placeholders_and_gives_no_amounts() -> None:
    prompt = _profile()["system_prompt"]
    assert "Never write a digit" in prompt
    assert "You are never given a figure" in prompt
    assert "{c1_amount}" in prompt
    for suffix in ("_name", "_id", "_version", "_rate", "_base", "_amount", "_charged"):
        assert suffix in prompt
    # A rule's name can hold a digit (the New York excise is "(§186-e)"), so the model
    # writes it as a placeholder and never as text.
    assert "{c1_name} ({c1_id})" in prompt
    assert "by the name it was given" not in prompt
    assert "Cite the row's \"id\" in \"cited_ids\"" in prompt


def test_the_prompt_does_not_fix_the_list_of_service_families_or_leave_out_treatments() -> None:
    prompt = _profile()["system_prompt"]
    # The service family is read from the row, so fixed broadband is not left to abstain.
    assert "MOBILE_VOICE means" not in prompt
    assert "whatever it is" in prompt
    assert "fixed broadband" in prompt
    # Reverse charge and exempt each have plain wording, and capital-letter codes are barred.
    assert "REVERSE_CHARGE means self assessed" in prompt
    assert "EXEMPT means exempted" in prompt
    assert "never write a code in capital letters" in prompt


# --- the status ---------------------------------------------------------------------------


def test_text_with_a_placeholder_and_no_digit_is_answered() -> None:
    out = _shape()
    assert out["status"] == STATUS_ANSWERED
    assert out["reason_code"] == ""
    assert out["validator_version"] == DECISION_RULES_VALIDATOR_VERSION
    assert out["explanation"] == _GOOD
    assert json.loads(out["cited_ids"]) == ["RULE-STD-VAT"]


def test_text_with_no_placeholder_at_all_is_answered() -> None:
    assert _shape(explanation="The standard VAT treatment applied.")["status"] == STATUS_ANSWERED


@pytest.mark.parametrize(
    "text",
    [
        "The tax is 20 percent.",
        "The tax is twenty-one dollars, see rule v3.",
        "Due on 20 Dec.",
        "The tax is {customer_tax} on 100.",
        "The tax is ٣٤.",  # Arabic-Indic digits are digits too
    ],
)
def test_a_digit_outside_a_placeholder_is_refused(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_DIGIT")


@pytest.mark.parametrize(
    "text",
    [
        "The tax is {Customer_Tax}.",
        "The tax is {customer-tax}.",
        "The tax is {customer_tax.",
        "The tax is customer_tax}.",
        "The tax is {}.",
        "The tax is {{customer_tax}}.",
        "The tax is { customer_tax }.",
    ],
)
def test_a_malformed_placeholder_is_refused(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_BAD_PLACEHOLDER")


@pytest.mark.parametrize("text", ["", "   ", "\n"])
def test_an_empty_explanation_is_refused(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "EXPLANATION_EMPTY")


def test_a_model_that_abstains_is_abstained_whatever_else_it_says() -> None:
    out = _shape(abstain="true", explanation="The tax is 20.")
    assert (out["status"], out["reason_code"]) == (STATUS_ABSTAINED, "MODEL_ABSTAINED")


def test_there_are_no_rows_to_check_so_labels_alone_are_enough() -> None:
    # The obligation explainer would refuse this input (no readable rows); this one must not.
    out = shape_explanation_fields(_fields(), b'{"rows": [{"id": "RULE-STD-VAT"}]}', _USE_CASE)
    assert out["status"] == STATUS_ANSWERED


@pytest.mark.parametrize(
    "text",
    [
        "The tax is \u00bd.",  # a fraction sign (category No)
        "The tax is x\u00b2.",  # a superscript
        "The tax is \u2460.",  # a circled digit
        "The tax is \u216b.",  # a Roman numeral sign (category Nl)
        "The tax is \uff12\uff10.",  # fullwidth digits
        "The tax is \u0967\u0968.",  # Devanagari digits
    ],
)
def test_a_character_in_a_unicode_number_category_is_refused_as_a_digit(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_DIGIT")


@pytest.mark.parametrize(
    "text",
    [
        "The tax is twenty dollars.",
        "The tax is a dozen of them.",
        "Half of it applies.",
        "The rate is five percent.",
        "The rate is five per cent.",
        "The tax is fifty cents.",
        "The tax is zero.",
        "The tax is 三.",  # a CJK numeral
        "The rate is %.",  # a bare percent sign
        "The tax is tw\u200benty.",  # a zero-width space inside the word
        "The tax is tw\u0435nty.",  # a Cyrillic letter in place of a Latin one
        "The tax is \u043ene.",  # a Cyrillic letter at the start
        "The tax is TWENTY.",
    ],
)
def test_a_number_written_in_words_is_refused(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_NUMBER_WORD")


@pytest.mark.parametrize(
    "text",
    [
        "The reduced treatment applied, so the tax is {c1_amount}.",
        "A third party is not involved; this applies for the quarter.",
        "Someone reviewed the standard treatment for {c1_id}.",
        "The rule {c1_id} version {c1_version} gave the rate {c1_rate}.",
    ],
)
def test_ordinary_wording_and_placeholders_are_not_mistaken_for_numbers(text: str) -> None:
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")


_ZERO_LABELS = json.dumps(
    {
        "kind": "decision-rules",
        "rows": [
            {
                "id": "RULE-GST-ZERO",
                "ruleVersion": "v3",
                "taxType": "GST",
                "treatment": "ZERO_RATED",
            }
        ],
    }
).encode()


def _shape_zero(text: str) -> dict[str, str]:
    fields = _fields(explanation=text, cited_ids='["RULE-GST-ZERO"]')
    return shape_explanation_fields(fields, _ZERO_LABELS, _USE_CASE)


@pytest.mark.parametrize(
    "text",
    [
        "The rule RULE-GST-ZERO applies the treatment ZERO_RATED to GST.",
        "The decision is zero-rated under the rule RULE-GST-ZERO.",
        "A zero rated supply under GST.",
    ],
)
def test_a_label_the_core_sent_and_zero_rated_are_not_mistaken_for_a_number(text: str) -> None:
    out = _shape_zero(text)
    assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")


@pytest.mark.parametrize(
    ("text", "reason"),
    [
        ("The tax is zero.", "DECISION_TEXT_HAS_NUMBER_WORD"),
        ("RULE-GST-ZERO gave twenty.", "DECISION_TEXT_HAS_NUMBER_WORD"),
        ("The rule RULE-GST-ZERO version v3 applies.", "DECISION_TEXT_HAS_DIGIT"),
    ],
)
def test_quoting_a_label_does_not_hide_a_number_or_a_digit(text: str, reason: str) -> None:
    out = _shape_zero(text)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, reason)


def test_decision_rules_use_their_own_validator_version() -> None:
    # A set, so the two constants are compared as plain strings (they are Final literals).
    assert len({DECISION_RULES_VALIDATOR_VERSION, VALIDATOR_VERSION}) == 2
    assert re.fullmatch(r"[A-Za-z0-9._@-]{1,64}", DECISION_RULES_VALIDATOR_VERSION)
    assert _shape()["validator_version"] == DECISION_RULES_VALIDATOR_VERSION
    other = shape_explanation_fields(_fields(), _LABELS, "explain-obligation-row")
    assert other["validator_version"] == VALIDATOR_VERSION


def test_a_status_the_model_wrote_is_overwritten() -> None:
    out = _shape(
        explanation="The tax is 20.", status="ANSWERED", reason_code="", validator_version="x@9"
    )
    assert out["status"] == STATUS_REFUSED
    assert out["validator_version"] == DECISION_RULES_VALIDATOR_VERSION


def test_a_reply_with_no_fields_at_all_is_refused_and_does_not_raise() -> None:
    out = shape_explanation_fields(None, _LABELS, _USE_CASE)
    assert out["status"] == STATUS_REFUSED


def test_the_use_case_is_in_the_status_set_and_the_other_explainers_are_unchanged() -> None:
    assert DECISION_RULES_USE_CASE == _USE_CASE
    assert _USE_CASE in EXPLAIN_STATUS_USE_CASES
    assert "explain-report-figure" not in EXPLAIN_STATUS_USE_CASES
    assert "explain-shadow-variance" not in EXPLAIN_STATUS_USE_CASES


def test_the_obligation_explainer_still_uses_the_row_guard() -> None:
    # Same fields, but for the obligation use case and with labels instead of rows: refused.
    labels = b'{"kind": "decision-rules", "labels": {"treatment": "STANDARD"}}'
    out = shape_explanation_fields(_fields(), labels, "explain-obligation-row")
    assert out["status"] == STATUS_REFUSED
    assert out["reason_code"] == "GUARD_ROWS_UNREADABLE"


# --- through the real Gateway -------------------------------------------------------------


class _Answers(ModelRuntime):
    def __init__(self, fields: dict[str, str]) -> None:
        self._fields = fields

    def run(self, route: Route, call: Call) -> Result:
        return Result(fields=dict(self._fields))


def _gateway(runtime: ModelRuntime) -> Gateway:
    registry = UseCaseRegistry()
    registry.register(
        UseCase(
            use_case_id=_USE_CASE,
            owner="team-ai",
            description="decision rules test",
            max_risk_tier=RiskTier.T1,
            max_authority=AuthorityOutcome.A1,
            permitted_regions=frozenset({_REGION}),
            permitted_data_classes=frozenset({"P0"}),
        )
    )
    routes = RoutingTable({_USE_CASE: Route("model:fake@1", "provider:fake", _PROFILE_ID)})
    return Gateway(
        registry, routes, runtime, _REGION, "0.0.0-test", evidence_sink=InMemoryEvidenceSink()
    )


def _raw(payload: bytes) -> bytes:
    return json.dumps(
        {
            "kind": Kind.EXTRACTION.value,
            "governance": {
                "tenant_id": _TENANT,
                "use_case": _USE_CASE,
                "authority_outcome": "A1",
                "risk_tier": "T1",
                "region": _REGION,
                "data_classes": ["P0"],
            },
            "subject_ref": "decision-1",
            "input_b64": base64.b64encode(payload).decode(),
        }
    ).encode()


def _reply(gateway: Gateway) -> dict[str, str]:
    fields: dict[str, str] = json.loads(gateway.invoke(_raw(_LABELS)))["fields"]
    return fields


def test_the_gateway_reply_carries_answered_for_a_good_explanation() -> None:
    fields = _reply(_gateway(_Answers(_fields())))
    assert fields["status"] == STATUS_ANSWERED
    assert fields["explanation"] == _GOOD


def test_the_gateway_reply_carries_refused_when_the_model_writes_a_number() -> None:
    fields = _reply(_gateway(_Answers(_fields(explanation="The tax is 20."))))
    assert (fields["status"], fields["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_DIGIT")


def test_the_base_stack_fake_answers_with_a_placeholder_and_says_no_model_was_called() -> None:
    assert (_USE_CASE, Kind.EXTRACTION) in BASE_STACK_CANNED
    fields = _reply(_gateway(FakeRuntime(canned=BASE_STACK_CANNED)))
    assert fields["status"] == STATUS_ANSWERED
    assert "{c1_id}" in fields["explanation"]
    assert "{c1_amount}" in fields["explanation"]
    assert "No model was called" in fields["explanation"]
    assert json.loads(fields["cited_ids"]) == [_ROW_ID]


def test_placeholders_with_digits_in_the_name_are_answered() -> None:
    # The Go core's names carry a digit: {c1_amount}, {c1_id}, {c1_rate}, {c1_version}.
    text = "The amount for {c1_id} is {c1_amount} at {c1_rate} under {c1_version}."
    out = _shape(explanation=text)
    assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")


# --- rule names nested under items and components -------------------------------------------
# The core sends one row with ``items``, each with ``components``. A number word may appear in a
# name string the core sent in one of five fields; anywhere else it is still refused, and a digit
# is refused everywhere.


def _nested_input(component: dict[str, str], item: dict[str, str] | None = None) -> bytes:
    row = {
        "id": "decision-1",
        "items": [{**(item or {}), "components": [{"ref": "c1", **component}]}],
    }
    return json.dumps({"kind": "decision-rules", "rows": [row]}).encode()


def _shape_nested(text: str, raw: bytes) -> dict[str, str]:
    return shape_explanation_fields(_fields(explanation=text), raw, _USE_CASE)


@pytest.mark.parametrize("field", ["name", "id", "regime", "authority"])
def test_a_number_word_in_a_component_name_field_is_allowed_when_quoted_exactly(
    field: str,
) -> None:
    raw = _nested_input({field: "Hundred Acre Levy"})
    out = _shape_nested("The Hundred Acre Levy applied, so the tax is {c1_amount}.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")


def test_a_number_word_in_an_item_name_field_is_allowed_when_quoted_exactly() -> None:
    raw = _nested_input({"name": "Plain"}, item={"situsRule": "Fifty Mile Rule"})
    out = _shape_nested("The Fifty Mile Rule decided where the supply is taxed.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")


def test_the_same_words_outside_a_quoted_name_are_still_refused() -> None:
    raw = _nested_input({"name": "Hundred Acre Levy"})
    out = _shape_nested("The Hundred Acre Levy applied, and the tax is a hundred.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_NUMBER_WORD")


def test_a_field_that_is_not_a_name_field_is_not_exempt() -> None:
    raw = _nested_input({"name": "Plain", "treatment": "Hundred Acre Levy"})
    out = _shape_nested("The Hundred Acre Levy applied.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_NUMBER_WORD")


def test_a_digit_is_refused_even_inside_a_nested_name() -> None:
    raw = _nested_input({"name": "Gross receipts tax, additional 0.15%"})
    out = _shape_nested("The Gross receipts tax, additional 0.15% applied.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_DIGIT")


def test_a_name_that_was_not_sent_is_not_exempt() -> None:
    raw = _nested_input({"name": "Hundred Acre Levy"})
    out = _shape_nested("The Thousand Acre Levy applied.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_NUMBER_WORD")


def test_nesting_deeper_than_items_and_components_is_ignored_without_failing() -> None:
    deep: dict[str, Any] = {"name": "Hundred Acre Levy"}
    for _ in range(50):
        deep = {"items": [deep]}
    raw = json.dumps({"kind": "decision-rules", "rows": [deep]}).encode()
    out = _shape_nested("The Hundred Acre Levy applied.", raw)
    assert (out["status"], out["reason_code"]) == (STATUS_REFUSED, "DECISION_TEXT_HAS_NUMBER_WORD")
