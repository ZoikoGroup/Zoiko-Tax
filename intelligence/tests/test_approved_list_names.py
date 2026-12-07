"""The synthetic approved list uses the engine catalogue's code names.

Six entries are open-ended and match the engine's launch catalogue
(``backend/testdata/golden/classification/launch-corpus.json``) by name. Two entries are
deliberate window-test entries and are not in that catalogue:

* ``ontology:telecom/data/roaming``  ended on 2023-12-31, so it must read EXPIRED.
* ``ontology:telecom/esim/digital``  starts on 2030-01-01, so it must read NOT_YET_EFFECTIVE.

They exist to test the guard's effective-window results (``test_guard_red_team.py`` and
``test_report_ai_http_classify.py`` use them) and must not be renamed or removed. The JSON
format has no field for a label (the loader rejects unknown keys, and the Go side reads the
same file), so the label lives here and in the docs.

Test data only. Reads this package's own ``config`` file; it does not read the backend.
"""

from __future__ import annotations

from datetime import date
from pathlib import Path

import pytest

from ztax_gateway.ontology_guard import (
    ApprovedOntologyList,
    GuardVerdict,
    check_code,
    load_approved_list,
)

_LIST_PATH = Path(__file__).resolve().parent.parent / "config" / "approved_ontology.live-demo.json"
_AS_OF = date(2026, 12, 2)

# Names the engine catalogue uses (four unchanged, two renamed from the first demo list).
_CATALOGUE_NAMES = (
    "ontology:telecom/voice/mobile",
    "ontology:telecom/voice/fixed",
    "ontology:telecom/data/mobile",
    "ontology:telecom/messaging/sms",
    "ontology:telecom/data/fixed-broadband",
    "ontology:telecom/roaming/retail",
)
_EXPIRED_WINDOW_TEST = "ontology:telecom/data/roaming"
_FUTURE_WINDOW_TEST = "ontology:telecom/esim/digital"
_OLD_NAMES = (
    "ontology:telecom/data/broadband",
    "ontology:telecom/voice/roaming",
)


@pytest.fixture(scope="module")
def approved() -> ApprovedOntologyList:
    return load_approved_list(_LIST_PATH.read_text(encoding="utf-8"))


@pytest.mark.parametrize("code", _CATALOGUE_NAMES)
def test_catalogue_names_are_allowed(approved: ApprovedOntologyList, code: str) -> None:
    assert check_code(code, _AS_OF, approved) is GuardVerdict.ALLOWED


@pytest.mark.parametrize("code", _OLD_NAMES)
def test_old_names_are_no_longer_on_the_list(approved: ApprovedOntologyList, code: str) -> None:
    assert check_code(code, _AS_OF, approved) is GuardVerdict.UNKNOWN


def test_expired_window_test_entry_is_kept(approved: ApprovedOntologyList) -> None:
    assert check_code(_EXPIRED_WINDOW_TEST, _AS_OF, approved) is GuardVerdict.EXPIRED


def test_future_window_test_entry_is_kept(approved: ApprovedOntologyList) -> None:
    verdict = check_code(_FUTURE_WINDOW_TEST, _AS_OF, approved)
    assert verdict is GuardVerdict.NOT_YET_EFFECTIVE


def test_the_list_has_exactly_the_expected_entries(approved: ApprovedOntologyList) -> None:
    codes = {entry.code for entry in approved.entries}
    assert codes == {*_CATALOGUE_NAMES, _EXPIRED_WINDOW_TEST, _FUTURE_WINDOW_TEST}
