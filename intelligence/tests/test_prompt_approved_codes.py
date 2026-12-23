"""The classification prompt takes its approved codes from the approved list file.

One list, two readers: the core's approved-code check and this prompt both read the file named
by ``ZTAX_ONTOLOGY_APPROVED_LIST``. These tests pin that the prompt is built from the file, never
from a second list typed into the profile, that a code out of force is left out, that a missing
or bad list stops the load with a fixed message, and that the classification prompt version moved.
"""

from __future__ import annotations

import json
from datetime import date
from pathlib import Path

import pytest

from ztax_gateway.ontology_guard import GuardVerdict, check_code, load_approved_list
from ztax_gateway.prompt_profile_file import (
    APPROVED_CODES_PLACEHOLDER,
    ENV_APPROVED_LIST,
    PromptProfileFileError,
    approved_codes_text,
    load_prompt_profiles,
)

_ROOT = Path(__file__).resolve().parent.parent
_PROFILES = _ROOT / "config" / "prompt_profiles.live-demo.json"
_LIST = _ROOT / "config" / "approved_ontology.live-demo.json"
_CLASSIFICATION = "prompt:classification-review-v1"
_TODAY = date(2026, 12, 4)


def _approved() -> object:
    return load_approved_list(_LIST.read_text(encoding="utf-8"))


def _prompt(profiles_path: Path = _PROFILES, as_of: date | None = _TODAY) -> str:
    profile = load_prompt_profiles(profiles_path, as_of=as_of).get(_CLASSIFICATION)
    assert profile is not None
    return profile.system_prompt


def _write_list(tmp_path: Path, codes: list[str]) -> Path:
    path = tmp_path / "list.json"
    path.write_text(
        json.dumps(
            {
                "list_version": "test-v1",
                "approved": [{"code": c, "effective_from": "2024-01-01"} for c in codes],
            }
        ),
        encoding="utf-8",
    )
    return path


def test_the_profile_file_holds_the_placeholder_and_no_typed_list() -> None:
    raw = _PROFILES.read_text(encoding="utf-8")
    assert APPROVED_CODES_PLACEHOLDER in raw
    # A code that only the approved list names is not typed into the profile file.
    assert "fixed-broadband" not in raw
    assert "messaging/sms" not in raw


def test_the_prompt_offers_every_code_in_force_today() -> None:
    approved = _approved()
    in_force = [
        e.code
        for e in approved.entries  # type: ignore[attr-defined]
        if check_code(e.code, _TODAY, approved) is GuardVerdict.ALLOWED  # type: ignore[arg-type]
    ]
    assert len(in_force) == 6
    prompt = _prompt()
    for code in in_force:
        assert f'"{code}"' in prompt


def test_the_prompt_leaves_out_a_code_that_is_expired_or_not_yet_in_force() -> None:
    prompt = _prompt()
    assert "ontology:telecom/data/roaming" not in prompt  # expired 2023-12-31
    assert "ontology:telecom/esim/digital" not in prompt  # effective 2030-01-01


def test_the_placeholder_is_filled_in_and_gone_from_the_loaded_prompt() -> None:
    assert APPROVED_CODES_PLACEHOLDER not in _prompt()


def test_a_code_in_force_only_in_the_future_joins_the_prompt_on_that_date() -> None:
    assert "ontology:telecom/esim/digital" not in _prompt(as_of=date(2026, 1, 1))
    assert '"ontology:telecom/esim/digital"' in _prompt(as_of=date(2030, 1, 1))


def test_a_different_list_gives_a_different_prompt_and_hash(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    before = load_prompt_profiles(_PROFILES, as_of=_TODAY).get(_CLASSIFICATION)
    monkeypatch.setenv(ENV_APPROVED_LIST, str(_write_list(tmp_path, ["ontology:test/only-one"])))
    after = load_prompt_profiles(_PROFILES, as_of=_TODAY).get(_CLASSIFICATION)
    assert before is not None and after is not None
    assert '"ontology:test/only-one"' in after.system_prompt
    assert "ontology:telecom/voice/fixed" not in after.system_prompt
    assert after.content_hash != before.content_hash


def test_the_codes_are_sorted_so_the_hash_does_not_depend_on_file_order(tmp_path: Path) -> None:
    one = load_approved_list(_write_list(tmp_path, ["ontology:b/x", "ontology:a/x"]).read_text())
    two = load_approved_list(_write_list(tmp_path, ["ontology:a/x", "ontology:b/x"]).read_text())
    assert approved_codes_text(one, _TODAY) == approved_codes_text(two, _TODAY)
    assert approved_codes_text(one, _TODAY) == '"ontology:a/x", "ontology:b/x"'


def test_a_list_with_no_code_in_force_stops_the_load(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv(ENV_APPROVED_LIST, str(_write_list(tmp_path, ["ontology:test/x"])))
    with pytest.raises(PromptProfileFileError) as info:
        load_prompt_profiles(_PROFILES, as_of=date(2020, 1, 1))
    assert str(info.value) == (
        "prompt profile file: the approved list has no code that is in force today"
    )


def test_without_the_setting_the_load_stops_with_a_fixed_message(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.delenv(ENV_APPROVED_LIST, raising=False)
    with pytest.raises(PromptProfileFileError) as info:
        load_prompt_profiles(_PROFILES)
    assert str(info.value) == (
        "prompt profile file: a profile needs the approved list and "
        f"{ENV_APPROVED_LIST} is not set"
    )


def test_a_missing_list_file_stops_the_load_and_the_message_holds_no_path(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    missing = tmp_path / "secret-folder-name" / "gone.json"
    monkeypatch.setenv(ENV_APPROVED_LIST, str(missing))
    with pytest.raises(PromptProfileFileError) as info:
        load_prompt_profiles(_PROFILES)
    message = str(info.value)
    assert message == "prompt profile file: the approved list is missing or cannot be read"
    assert "secret-folder-name" not in message
    assert info.value.__cause__ is None and info.value.__context__ is None


def test_an_invalid_list_file_stops_the_load_and_the_message_holds_no_file_text(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    bad = tmp_path / "bad.json"
    bad.write_text('{"list_version": "LEAK-MARKER-77"', encoding="utf-8")
    monkeypatch.setenv(ENV_APPROVED_LIST, str(bad))
    with pytest.raises(PromptProfileFileError) as info:
        load_prompt_profiles(_PROFILES)
    assert str(info.value) == "prompt profile file: the approved list is not valid"
    assert "LEAK-MARKER-77" not in str(info.value)
    assert info.value.__cause__ is None and info.value.__context__ is None


def test_a_profile_file_without_the_placeholder_needs_no_list(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv(ENV_APPROVED_LIST, raising=False)
    doc = json.loads(_PROFILES.read_text(encoding="utf-8"))
    doc["profiles"] = [p for p in doc["profiles"] if p["profile_id"] != _CLASSIFICATION]
    path = tmp_path / "explain_only.json"
    path.write_text(json.dumps(doc), encoding="utf-8")
    assert load_prompt_profiles(path).get("prompt:explain-obligation-row-v1") is not None


def test_the_classification_prompt_version_moved_and_the_others_did_not() -> None:
    doc = json.loads(_PROFILES.read_text(encoding="utf-8"))
    versions = {p["profile_id"]: p["version"] for p in doc["profiles"]}
    # 1.2.0: the prompt now allows the reply "ontology:none" for an item that fits no approved
    # code (trial, not approved), so the model need not force a telecom code.
    assert versions[_CLASSIFICATION] == "1.2.0"
    # The decision-rules prompt moved to 1.1.0 with its plainer-wording rewrite, then to 1.2.0
    # (service families read from the row, plain words for reverse charge and exempt, no
    # capitalised codes), then to 1.3.0 (a rule is named by its _name placeholder, because a
    # name such as "excise tax (§186-e)" holds a digit), then to 1.3.1 (a rule the engine recorded
    # as out of scope, zero rated or exempt is worded from its legal reason, not as a charge);
    # the rest stayed.
    moved = (_CLASSIFICATION, "prompt:explain-decision-rules-v1")
    assert versions["prompt:explain-decision-rules-v1"] == "1.3.1"
    others = {k: v for k, v in versions.items() if k not in moved}
    assert others and set(others.values()) == {"1.0.0"}
