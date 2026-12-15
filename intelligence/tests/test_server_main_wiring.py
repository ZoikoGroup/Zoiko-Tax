"""How ``server.main()`` builds its Gateway on each start-up path.

``main()`` has three ways to build the Gateway, and the base stack depends on the plain one:

* ``hosted``: always through ``build_gateway`` (prompt profiles, evidence file, a runtime
  deadline strictly between 3 s and 5 s).
* fake or unconfigured **with** ``ZTAX_GATEWAY_PROMPT_PROFILES``: through ``build_gateway``.
* fake or unconfigured **without** prompt profiles: the direct ``Gateway(...)`` construction,
  kept so a plain ``docker compose up`` starts with no new settings. One warning says what is
  off.

These tests pin that behaviour. They replace ``serve`` with a stub, so no port is opened, no
health server starts and no provider is called. Synthetic data only.
"""

from __future__ import annotations

import logging
from pathlib import Path
from typing import Any

import pytest

from ztax_gateway import server
from ztax_gateway.evidence_file_sink import FanOutEvidenceSink, FileEvidenceSink
from ztax_gateway.evidence_sink import LoggingEvidenceSink
from ztax_gateway.fake_runtime import FakeRuntime
from ztax_gateway.runtime import UnconfiguredRuntime
from ztax_gateway.server import Gateway

_CONFIG_DIR = Path(__file__).resolve().parent.parent / "config"
_DEV_REGISTRY = _CONFIG_DIR / "registry.dev.json"
_DEMO_REGISTRY = _CONFIG_DIR / "registry.live-demo.json"
_DEMO_PROFILES = _CONFIG_DIR / "prompt_profiles.live-demo.json"
_DEMO_APPROVED_LIST = _CONFIG_DIR / "approved_ontology.live-demo.json"
_NO_PROFILES_WARNING = "ZTAX_GATEWAY_PROMPT_PROFILES is not set"


class _StubServer:
    def wait_for_termination(self) -> None:
        return None


class _Capture:
    """Records the Gateway that ``main()`` hands to ``serve``."""

    def __init__(self) -> None:
        self.gateway: Gateway | None = None

    def serve(self, gateway: Gateway, *_args: Any, **_kwargs: Any) -> tuple[_StubServer, None]:
        self.gateway = gateway
        return _StubServer(), None

    def built(self) -> Gateway:
        assert self.gateway is not None, "main() never reached serve()"
        return self.gateway


@pytest.fixture
def capture(monkeypatch: pytest.MonkeyPatch) -> _Capture:
    """A clean ZTAX_* environment, ``serve`` stubbed, and the dev registry configured."""
    import os

    for name in [n for n in os.environ if n.startswith("ZTAX_")]:
        monkeypatch.delenv(name, raising=False)
    cap = _Capture()
    monkeypatch.setattr(server, "serve", cap.serve)
    monkeypatch.setenv("ZTAX_GATEWAY_CONFIG", str(_DEV_REGISTRY))
    monkeypatch.setenv("ZTAX_GATEWAY_REGION", "local")
    monkeypatch.setenv("ZTAX_GATEWAY_AI_TRAIN", "0.0.0-dev")
    return cap


def _with_prompt_profiles(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_CONFIG", str(_DEMO_REGISTRY))
    monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", str(_DEMO_PROFILES))
    # The classification prompt takes its codes from the approved list the core also reads.
    monkeypatch.setenv("ZTAX_ONTOLOGY_APPROVED_LIST", str(_DEMO_APPROVED_LIST))


def _no_warning(caplog: pytest.LogCaptureFixture) -> bool:
    return not any(_NO_PROFILES_WARNING in r.getMessage() for r in caplog.records)


# ---------------------------------------------------------------------------
# The plain path: no prompt profiles, nothing new required
# ---------------------------------------------------------------------------


def test_default_start_is_unconfigured_and_needs_no_evidence_path(
    capture: _Capture, caplog: pytest.LogCaptureFixture
) -> None:
    with caplog.at_level(logging.WARNING):
        assert server.main() == 0
    gateway = capture.built()
    assert isinstance(gateway._runtime, UnconfiguredRuntime)
    assert isinstance(gateway._evidence_sink, LoggingEvidenceSink)
    assert gateway._prompt_registry is None
    assert gateway._runtime_timeout is None
    assert not _no_warning(caplog)


def test_fake_runtime_starts_in_development_without_prompt_profiles(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    with caplog.at_level(logging.WARNING):
        assert server.main() == 0
    gateway = capture.built()
    assert isinstance(gateway._runtime, FakeRuntime)
    assert isinstance(gateway._evidence_sink, LoggingEvidenceSink)
    assert gateway._prompt_registry is None
    assert not _no_warning(caplog)


def test_fake_runtime_is_refused_outside_development(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "production")
    with pytest.raises(SystemExit) as exc:
        server.main()
    assert exc.value.code == 2
    assert capture.gateway is None


def test_unknown_runtime_value_is_refused(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "gpt")
    with pytest.raises(SystemExit) as exc:
        server.main()
    assert exc.value.code == 2
    assert capture.gateway is None


def test_missing_required_settings_return_2(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("ZTAX_GATEWAY_REGION")
    assert server.main() == 2
    assert capture.gateway is None


# ---------------------------------------------------------------------------
# The build_gateway path: prompt profiles set
# ---------------------------------------------------------------------------


def test_fake_runtime_with_prompt_profiles_goes_through_build_gateway(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    _with_prompt_profiles(monkeypatch)
    with caplog.at_level(logging.WARNING):
        assert server.main() == 0
    gateway = capture.built()
    assert isinstance(gateway._runtime, FakeRuntime)
    assert gateway._prompt_registry is not None
    assert _no_warning(caplog)
    # No evidence path was set, so the file sink is still off: not required.
    assert isinstance(gateway._evidence_sink, LoggingEvidenceSink)


def test_an_evidence_path_turns_the_file_sink_on(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    _with_prompt_profiles(monkeypatch)
    monkeypatch.setenv("ZTAX_EVIDENCE_FILE_PATH", str(tmp_path / "evidence.jsonl"))
    assert server.main() == 0
    sink = capture.built()._evidence_sink
    assert isinstance(sink, FanOutEvidenceSink)
    assert isinstance(sink._primary, FileEvidenceSink)


def test_an_unusable_evidence_path_stops_start_up(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    _with_prompt_profiles(monkeypatch)
    monkeypatch.setenv("ZTAX_EVIDENCE_FILE_PATH", str(tmp_path / "missing" / "evidence.jsonl"))
    assert server.main() == 2
    assert capture.gateway is None


def test_an_evidence_path_without_prompt_profiles_is_ignored_on_the_plain_path(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    """Documents a known limit: the plain path never reads the evidence settings."""
    monkeypatch.setenv("ZTAX_EVIDENCE_FILE_PATH", str(tmp_path / "evidence.jsonl"))
    assert server.main() == 0
    assert isinstance(capture.built()._evidence_sink, LoggingEvidenceSink)


def test_missing_prompt_profile_file_stops_start_up(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", str(tmp_path / "nope.json"))
    assert server.main() == 2
    assert capture.gateway is None


# ---------------------------------------------------------------------------
# The hosted path
# ---------------------------------------------------------------------------


def test_hosted_starts_through_build_gateway_with_the_default_deadline(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    """No provider is called: the runtime is only constructed, with a fake key and model."""
    from ztax_gateway.hosted_runtime import HostedRuntime

    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    monkeypatch.setenv("ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY", "true")
    monkeypatch.setenv("ZTAX_HOSTED_API_KEY", "test-key-not-real")
    monkeypatch.setenv("ZTAX_HOSTED_MODEL", "test-model-pinned-1")
    _with_prompt_profiles(monkeypatch)
    assert server.main() == 0
    gateway = capture.built()
    assert isinstance(gateway._runtime, HostedRuntime)
    assert gateway._prompt_registry is not None
    assert gateway._runtime_timeout == 4.0  # between the runtime's 3 s and Go's 5 s


def test_hosted_without_the_synthetic_acknowledgement_is_refused(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    _with_prompt_profiles(monkeypatch)
    with pytest.raises(SystemExit) as exc:
        server.main()
    assert exc.value.code == 2
    assert capture.gateway is None


@pytest.mark.parametrize("value", ["3.0", "5.0", "2.5", "9", "abc"])
def test_hosted_gateway_timeout_must_be_strictly_between_3_and_5(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch, value: str
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS", value)
    assert server.main() == 2
    assert capture.gateway is None


def test_hosted_without_prompt_profiles_is_refused(
    capture: _Capture, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
    monkeypatch.setenv("ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY", "true")
    monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
    with pytest.raises(SystemExit) as exc:
        server.main()
    assert exc.value.code == 2
    assert capture.gateway is None
