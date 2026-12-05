"""Shared test settings.

The optional evidence file (``ZTAX_EVIDENCE_FILE_PATH``) must never be written by a test
that did not ask for it. ``build_gateway`` reads that setting, so a developer or CI shell
that happens to export it would otherwise make every test that builds a Gateway through the
factory append to the file (and fail when a second Gateway finds it locked). Each test
starts without the setting; the evidence-file tests set it themselves where they need it.

The shipped classification prompt takes its codes from the approved list that
``ZTAX_ONTOLOGY_APPROVED_LIST`` names (the list the core's check also reads). Each test starts
with that setting pointing at the shipped list; a test about a missing or different list
changes it itself.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from ztax_gateway.evidence_file_sink import ENV_BASE_DIR, ENV_PATH
from ztax_gateway.gateway_factory import ENV_TOKEN_PRICE_INPUT, ENV_TOKEN_PRICE_OUTPUT
from ztax_gateway.prompt_profile_file import ENV_APPROVED_LIST

_SHIPPED_APPROVED_LIST = (
    Path(__file__).resolve().parent.parent / "config" / "approved_ontology.live-demo.json"
)


@pytest.fixture(autouse=True)
def _evidence_file_setting_is_off(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv(ENV_PATH, raising=False)
    monkeypatch.delenv(ENV_BASE_DIR, raising=False)


@pytest.fixture(autouse=True)
def _token_price_settings_are_off(monkeypatch: pytest.MonkeyPatch) -> None:
    # A price in the shell would put a cost in every record a factory-built Gateway writes.
    monkeypatch.delenv(ENV_TOKEN_PRICE_INPUT, raising=False)
    monkeypatch.delenv(ENV_TOKEN_PRICE_OUTPUT, raising=False)


@pytest.fixture(autouse=True)
def _approved_list_is_the_shipped_one(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv(ENV_APPROVED_LIST, str(_SHIPPED_APPROVED_LIST))
