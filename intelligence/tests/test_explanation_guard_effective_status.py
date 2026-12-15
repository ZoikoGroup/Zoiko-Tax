"""The guard accepts a row's two status words and the dash variants a model writes in dates.

Found by a live run against the real model (the explain route): a true explanation of an overdue
obligation was refused because the guard read only ``status`` (OPEN), not ``effectiveStatus``
(OVERDUE), and dates written with a non-breaking hyphen were read as unknown numbers. Both are
the guard being too strict on true statements. These tests pin the fix, and pin what stays
refused: a status word the row does not carry, a different date, an invented number.
"""

from __future__ import annotations

import json

import pytest

from ztax_gateway.explanation_guard import apply_guard, check_guard
from ztax_gateway.explanation_reply import STATUS_ANSWERED, shape_explanation_fields

_ID = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e0f"
_OTHER_ID = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e10"


def _row(status: str, effective: str, row_id: str = _ID) -> dict[str, str]:
    return {
        "id": row_id,
        "type": "VAT_MONTHLY",
        "duty": "FILE",
        "jurisdiction": "XT",
        "authority": "XT-Tax-Authority",
        "periodStart": "2026-11-01",
        "periodEnd": "2026-11-30",
        "dueDate": "2026-12-20",
        "timezone": "UTC",
        "status": status,
        "effectiveStatus": effective,
    }


def _ok(rows: list[dict[str, str]], text: str, cited: list[str] | None = None) -> bool:
    return check_guard(rows, cited or [_ID], text).ok


# --- effectiveStatus --------------------------------------------------------------------------


def test_an_overdue_rows_effective_status_may_be_stated() -> None:
    text = f"Obligation {_ID}: the status is OPEN and the effective status is OVERDUE."
    assert _ok([_row("OPEN", "OVERDUE")], text)


def test_the_recorded_status_may_still_be_stated() -> None:
    assert _ok([_row("FILED", "FILED")], f"Obligation {_ID} has been FILED.")


def test_a_status_word_the_row_does_not_carry_is_still_refused() -> None:
    result = check_guard([_row("OPEN", "OPEN")], [_ID], f"Obligation {_ID} is overdue.")
    assert (result.ok, result.code) == (False, "GUARD_STATUS_MISMATCH")


def test_a_row_that_is_only_overdue_today_is_not_filed() -> None:
    result = check_guard([_row("OPEN", "OVERDUE")], [_ID], f"Obligation {_ID} has been FILED.")
    assert (result.ok, result.code) == (False, "GUARD_STATUS_MISMATCH")


def test_only_the_cited_rows_status_words_count() -> None:
    rows = [_row("OPEN", "OPEN"), _row("OPEN", "OVERDUE", _OTHER_ID)]
    result = check_guard(rows, [_ID], f"Obligation {_ID} is overdue.")
    assert (result.ok, result.code) == (False, "GUARD_STATUS_MISMATCH")


def test_a_row_with_no_effective_status_behaves_as_before() -> None:
    row = {"id": _ID, "status": "OPEN"}
    assert _ok([row], f"Obligation {_ID} is open.")
    assert not _ok([row], f"Obligation {_ID} is overdue.")


# --- dash variants ----------------------------------------------------------------------------


@pytest.mark.parametrize(
    "dash",
    ["\u2010", "\u2011", "\u2012", "\u2013", "\u2014", "\u2015", "\u2212"],
    ids=lambda c: f"U+{ord(c):04X}",
)
def test_a_dash_variant_in_a_date_is_read_as_the_rows_date(dash: str) -> None:
    text = (
        f"Obligation {_ID} covers 2026{dash}11{dash}01 to 2026{dash}11{dash}30, "
        f"due 2026{dash}12{dash}20. Its status is OPEN."
    )
    assert _ok([_row("OPEN", "OPEN")], text)


@pytest.mark.parametrize("dash", ["-", "\u2011", "\u2013"], ids=lambda c: f"U+{ord(c):04X}")
def test_a_date_the_row_does_not_hold_is_still_refused(dash: str) -> None:
    text = f"Obligation {_ID} is due 2026{dash}12{dash}25. Its status is OPEN."
    result = check_guard([_row("OPEN", "OPEN")], [_ID], text)
    assert (result.ok, result.code) == (False, "GUARD_NUMBER_NOT_IN_ROWS")


@pytest.mark.parametrize("dash", ["-", "\u2011", "\u2013"], ids=lambda c: f"U+{ord(c):04X}")
def test_an_invented_number_is_still_refused_beside_a_dash(dash: str) -> None:
    text = f"Obligation {_ID} covers 2026{dash}11{dash}01 to 2026{dash}11{dash}30 and owes 12,345."
    result = check_guard([_row("OPEN", "OPEN")], [_ID], text)
    assert (result.ok, result.code) == (False, "GUARD_NUMBER_NOT_IN_ROWS")


def test_a_day_count_is_still_refused() -> None:
    text = f"Obligation {_ID} is open and covers 30 days."
    assert not _ok([_row("OPEN", "OPEN")], text)


def test_the_two_value_apply_guard_form_agrees() -> None:
    rows = [_row("OPEN", "OVERDUE")]
    ok, message = apply_guard(rows, [_ID], f"Obligation {_ID} is OVERDUE.")
    assert ok and message == ""


# --- the texts a real model wrote in the live run ---------------------------------------------

_NB = "\u2011"
_LIVE_OPEN_NON_BREAKING = (
    "The row indicates a VAT monthly filing obligation for the period from "
    f"2026{_NB}11{_NB}01 to 2026{_NB}11{_NB}30, due on 2026{_NB}12{_NB}20 in the XT "
    "jurisdiction, with status OPEN."
)
_LIVE_OVERDUE = (
    "The row indicates a VAT monthly filing obligation for the period 2026-11-01 to 2026-11-30, "
    "due on 2026-12-20 in UTC. The status is OPEN and the effective status is OVERDUE."
)


def test_the_live_open_row_text_with_non_breaking_hyphens_is_accepted() -> None:
    assert _ok([_row("OPEN", "OPEN")], _LIVE_OPEN_NON_BREAKING)


def test_the_live_overdue_row_text_is_accepted() -> None:
    assert _ok([_row("OPEN", "OVERDUE")], _LIVE_OVERDUE)


def test_the_gateways_status_for_those_texts_is_answered() -> None:
    for text, row in (
        (_LIVE_OPEN_NON_BREAKING, _row("OPEN", "OPEN")),
        (_LIVE_OVERDUE, _row("OPEN", "OVERDUE")),
    ):
        fields = {"explanation": text, "cited_ids": json.dumps([_ID]), "abstain": "false"}
        envelope = json.dumps({"kind": "obligation-row", "rows": [row]}).encode()
        out = shape_explanation_fields(fields, envelope)
        assert (out["status"], out["reason_code"]) == (STATUS_ANSWERED, "")
