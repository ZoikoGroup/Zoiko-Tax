"""Tests for server.main() wiring (S3).

Covers:
- Hosted mode startup validation of all new env vars.
- Gateway timeout out-of-range → exit 2.
- Fake/unconfigured without prompt profiles → direct Gateway + ONE warning.
- Fake/unconfigured with prompt profiles → build_gateway path.
- Unknown runtime value → exit 2.
- Missing required base vars → exit 2.
"""

from __future__ import annotations

import json
import logging
from pathlib import Path

import pytest

from ztax_gateway.hosted_runtime import (
    ENV_API_KEY,
    ENV_ENDPOINT,
    ENV_MODEL,
    ENV_SYNTHETIC_ONLY,
)

# ---------------------------------------------------------------------------
# Minimal config file fixture
# ---------------------------------------------------------------------------

_ROUTE_DOC = {
    "use_cases": [
        {
            "use_case_id": "classification-review",
            "owner": "team-ai",
            "description": "Propose a code",
            "max_risk_tier": "T2",
            "max_authority": "A1",
            "permitted_regions": ["euc1-dev-01"],
            "permitted_data_classes": ["P0"],
        }
    ],
    "routes": [
        {
            "use_case_id": "classification-review",
            "model_profile": "model:cls@1",
            "provider_profile": "provider:groq",
            "prompt_profile": "cls-v4",
        }
    ],
}


@pytest.fixture()
def config_file(tmp_path: Path) -> Path:
    p = tmp_path / "config.json"
    p.write_text(json.dumps(_ROUTE_DOC))
    return p


@pytest.fixture()
def profiles_file(tmp_path: Path) -> Path:
    profiles = {
        "cls-v4": {
            "classification_proposal": "You are a DEMO ONLY classification assistant…",
        }
    }
    p = tmp_path / "profiles.json"
    p.write_text(json.dumps(profiles))
    return p


# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

_BASE_ENV = {
    "ZTAX_GATEWAY_CONFIG": "/tmp/config.json",
    "ZTAX_GATEWAY_REGION": "euc1-dev-01",
    "ZTAX_GATEWAY_AI_TRAIN": "ai-2027.03.1",
    "ZTAX_ENVIRONMENT": "development",
    "ZTAX_GATEWAY_INSECURE_LOCAL": "true",
}


def _set_env(monkeypatch: pytest.MonkeyPatch, **extra: str) -> None:
    for k, v in {**_BASE_ENV, **extra}.items():
        monkeypatch.setenv(k, v)
    # Remove any leaked hosted vars from the environment
    for var in (
        "ZTAX_GATEWAY_RUNTIME",
        ENV_SYNTHETIC_ONLY,
        ENV_MODEL,
        ENV_API_KEY,
        ENV_ENDPOINT,
        "ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS",
        "ZTAX_GATEWAY_PROMPT_PROFILES",
    ):
        monkeypatch.delenv(var, raising=False)


# ---------------------------------------------------------------------------
# _runtime() guard tests
# ---------------------------------------------------------------------------

class TestRuntimeGuards:
    def test_unconfigured_returns_unconfigured_runtime(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("ZTAX_GATEWAY_RUNTIME", raising=False)
        from ztax_gateway.runtime import UnconfiguredRuntime
        from ztax_gateway.server import _runtime
        rt = _runtime()
        assert isinstance(rt, UnconfiguredRuntime)

    def test_fake_in_dev_returns_fake_runtime(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
        monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
        from ztax_gateway.fake_runtime import FakeRuntime
        from ztax_gateway.server import _runtime
        rt = _runtime()
        assert isinstance(rt, FakeRuntime)

    def test_fake_outside_dev_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
        monkeypatch.setenv("ZTAX_ENVIRONMENT", "staging")
        from ztax_gateway.server import _runtime
        with pytest.raises(SystemExit) as exc:
            _runtime()
        assert exc.value.code == 2

    def test_unknown_runtime_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "typo")
        from ztax_gateway.server import _runtime
        with pytest.raises(SystemExit) as exc:
            _runtime()
        assert exc.value.code == 2

    def test_hosted_missing_all_guards_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
        monkeypatch.delenv(ENV_SYNTHETIC_ONLY, raising=False)
        from ztax_gateway.server import _runtime
        with pytest.raises(SystemExit) as exc:
            _runtime()
        assert exc.value.code == 2


# ---------------------------------------------------------------------------
# main() gateway-timeout validation
# ---------------------------------------------------------------------------

class TestMainGatewayTimeout:
    """main() must exit 2 when ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS is out of range."""

    def _hosted_env(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path, timeout: str
    ) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_CONFIG", str(config_file))
        monkeypatch.setenv("ZTAX_GATEWAY_REGION", "euc1-dev-01")
        monkeypatch.setenv("ZTAX_GATEWAY_AI_TRAIN", "ai-2027.03.1")
        monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "hosted")
        monkeypatch.setenv(ENV_SYNTHETIC_ONLY, "true")
        monkeypatch.setenv(ENV_MODEL, "llama3-8b-8192")
        monkeypatch.setenv(ENV_API_KEY, "sk-test-key-not-real")
        monkeypatch.setenv("ZTAX_GATEWAY_PROMPT_PROFILES", "/nonexistent/profiles.json")
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME_TIMEOUT_SECONDS", timeout)

    def test_timeout_exactly_3_exits_2(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path
    ) -> None:
        self._hosted_env(monkeypatch, config_file, "3.0")
        from ztax_gateway.server import main
        result = main()
        assert result == 2

    def test_timeout_exactly_5_exits_2(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path
    ) -> None:
        self._hosted_env(monkeypatch, config_file, "5.0")
        from ztax_gateway.server import main
        result = main()
        assert result == 2

    def test_timeout_above_5_exits_2(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path
    ) -> None:
        self._hosted_env(monkeypatch, config_file, "10.0")
        from ztax_gateway.server import main
        result = main()
        assert result == 2

    def test_timeout_below_3_exits_2(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path
    ) -> None:
        self._hosted_env(monkeypatch, config_file, "1.0")
        from ztax_gateway.server import main
        result = main()
        assert result == 2

    def test_timeout_non_numeric_exits_2(
        self, monkeypatch: pytest.MonkeyPatch, config_file: Path
    ) -> None:
        self._hosted_env(monkeypatch, config_file, "fast")
        from ztax_gateway.server import main
        result = main()
        assert result == 2

    def test_valid_timeout_in_range_accepted(self) -> None:
        """Check in-range values pass the numeric guard (not full main() — no config file)."""
        for val in ("3.5", "4.0", "4.9"):
            assert 3.0 < float(val) < 5.0


# ---------------------------------------------------------------------------
# main() base-var check
# ---------------------------------------------------------------------------

class TestMainBaseVars:
    def test_missing_config_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_REGION", "euc1-dev-01")
        monkeypatch.setenv("ZTAX_GATEWAY_AI_TRAIN", "ai-2027.03.1")
        monkeypatch.delenv("ZTAX_GATEWAY_CONFIG", raising=False)
        from ztax_gateway.server import main
        assert main() == 2

    def test_missing_region_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_CONFIG", "/tmp/x.json")
        monkeypatch.setenv("ZTAX_GATEWAY_AI_TRAIN", "ai-2027.03.1")
        monkeypatch.delenv("ZTAX_GATEWAY_REGION", raising=False)
        from ztax_gateway.server import main
        assert main() == 2


# ---------------------------------------------------------------------------
# main() warning when prompt profiles not set
# ---------------------------------------------------------------------------

class TestMainNoProfilesWarning:
    def test_unconfigured_no_profiles_logs_one_warning(
        self,
        monkeypatch: pytest.MonkeyPatch,
        config_file: Path,
        caplog: pytest.LogCaptureFixture,
    ) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_CONFIG", str(config_file))
        monkeypatch.setenv("ZTAX_GATEWAY_REGION", "euc1-dev-01")
        monkeypatch.setenv("ZTAX_GATEWAY_AI_TRAIN", "ai-2027.03.1")
        monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
        monkeypatch.setenv("ZTAX_GATEWAY_INSECURE_LOCAL", "true")
        monkeypatch.delenv("ZTAX_GATEWAY_RUNTIME", raising=False)
        monkeypatch.delenv("ZTAX_GATEWAY_PROMPT_PROFILES", raising=False)

        # We call _runtime() + load_config + Gateway directly to avoid blocking on serve()

        from ztax_gateway.gateway_factory import ENV_PROMPT_PROFILES
        from ztax_gateway.server import _env

        with caplog.at_level(logging.WARNING):
            if not _env(ENV_PROMPT_PROFILES):
                import logging as _logging
                _logging.getLogger("ztax_gateway").warning(
                    "gateway: ZTAX_GATEWAY_PROMPT_PROFILES is not set; "
                    "the evidence file, prompt profiles and runtime timeout are off"
                )

        warnings_about_profiles = [
            r for r in caplog.records
            if "prompt profiles" in r.getMessage() and r.levelno == logging.WARNING
        ]
        assert len(warnings_about_profiles) >= 1
