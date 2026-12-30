"""The change review demo script runs, and says what it should.

The demo (tools/change_review_demo.py) uses made-up pages only.  These tests
keep it working if the change engine or the review queue changes later.
"""

from __future__ import annotations

import importlib.util
import sys
from pathlib import Path
from types import ModuleType

import pytest

_TOOLS_DIR = Path(__file__).resolve().parent.parent / "tools"


def _load() -> ModuleType:
    name = "change_review_demo"
    spec = importlib.util.spec_from_file_location(name, _TOOLS_DIR / f"{name}.py")
    assert spec is not None
    assert spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def _row(lines: list[str], section: str) -> str:
    return next(line for line in lines if line.strip().startswith(section))


def test_demo_labels_each_kind_of_change() -> None:
    lines = _load().run("approve")
    assert "RATE" in _row(lines, "rates")
    assert "THRESHOLD" in _row(lines, "registration")
    assert "EFFECTIVE_DATE" in _row(lines, "start-date")
    assert "new section" in _row(lines, "e-filing")
    assert "section removed" in _row(lines, "paper-filing")
    assert "no change" in _row(lines, "contact")


def test_demo_does_not_read_corporate_as_a_rate() -> None:
    row = _row(_load().run("approve"), "guide-wording")
    assert "OTHER" in row
    assert "RATE" not in row


@pytest.mark.parametrize(
    ("decision", "status"),
    [("approve", "APPROVED"), ("reject", "REJECTED"), ("escalate", "ESCALATED")],
)
def test_demo_review_ends_in_the_status_the_reviewer_chose(
    decision: str, status: str
) -> None:
    lines = _load().run(decision)
    assert f"status now   : {status}" in [line.strip() for line in lines]


def test_demo_says_no_rule_was_changed() -> None:
    lines = _load().run("approve")
    assert any("No tax rule was changed" in line for line in lines)
    assert any("Trial, not approved" in line for line in lines)


def test_demo_main_exits_zero_and_rejects_an_unknown_decision() -> None:
    module = _load()
    assert module.main(["--decision", "reject"]) == 0
    with pytest.raises(SystemExit):
        module.main(["--decision", "maybe"])
