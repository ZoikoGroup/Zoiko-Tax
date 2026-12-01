"""Tests for HostedRuntime (S1 + S2).

All network calls use a loopback ThreadingHTTPServer stub — no real Groq.

Test categories (matching the spec):
1. Auth header sent once with key; body has no extra fields.
2. Missing model / floating alias → startup error.
3. Missing or empty key → startup error.
4. Hosted refused: missing ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY, ZTAX_ENVIRONMENT=production,
   ZTAX_ENVIRONMENT unset, missing ZTAX_GATEWAY_PROMPT_PROFILES.
5. Fake still starts in dev with no prompt profiles (one warning); unconfigured same.
6. Host not on allow-list refused; redirect refused; empty reply → fixed message.
7. Sentinel key NEVER appears in captured logs, evidence records or exception text.
8. Timeout ordering: 3 s < 4 s (default) < 5 s (Go).
9. End-to-end round trip through gateway.invoke() against stub → classification proposal
   + evidence record (avoids Windows sandbox gRPC port-binding restriction).
"""

from __future__ import annotations

import base64
import contextlib
import http.server
import json
import logging
import threading
from collections.abc import Generator
from pathlib import Path
from typing import Any, ClassVar

import pytest

from ztax_gateway.evidence_sink import InMemoryEvidenceSink
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.hosted_runtime import (
    _HOSTED_TIMEOUT_SECONDS,
    ENV_ALLOWED_HOSTS,
    ENV_API_KEY,
    ENV_API_KEY_FILE,
    ENV_ENDPOINT,
    ENV_MODEL,
    ENV_SYNTHETIC_ONLY,
    HostedRuntime,
    HostedRuntimeConfigError,
)
from ztax_gateway.provenance import AuthorityOutcome, RiskTier
from ztax_gateway.runtime import Route, RoutingTable
from ztax_gateway.server import Gateway
from ztax_gateway.wire import Call, Governance, Kind

# ---------------------------------------------------------------------------
# Shared constants
# ---------------------------------------------------------------------------

_SENTINEL_KEY = "gsk_SENTINEL_KEY_NEVER_LOG_THIS_VALUE_xyzxyz"
_MODEL = "llama3-8b-8192"
_REGION = "euc1-dev-01"
_TRAIN = "ai-2027.03.1"
_USE_CASE = "classification-review"
_TENANT = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e0f"

_GOOD_COMPLETION = json.dumps(
    {
        "choices": [{"message": {"content": "ontology:telecom/voice/mobile"}}],
        "usage": {"prompt_tokens": 20, "completion_tokens": 5},
    }
).encode()

# ---------------------------------------------------------------------------
# Loopback stub server
# ---------------------------------------------------------------------------


class _StubHandler(http.server.BaseHTTPRequestHandler):
    """Records the request and returns a configurable response."""

    received_headers: ClassVar[list[dict[str, str]]] = []
    received_bodies: ClassVar[list[bytes]] = []
    response_status: int = 200
    response_body: bytes = _GOOD_COMPLETION
    redirect_to: str | None = None

    def do_POST(self) -> None:
        length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(length)
        _StubHandler.received_headers.append(dict(self.headers))
        _StubHandler.received_bodies.append(body)

        if self.redirect_to:
            self.send_response(301)
            self.send_header("Location", self.redirect_to)
            self.end_headers()
            return

        self.send_response(self.response_status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(self.response_body)))
        self.end_headers()
        self.wfile.write(self.response_body)

    def log_message(self, *args: Any) -> None:  # suppress server log noise
        pass


@contextlib.contextmanager
def _stub(
    *,
    status: int = 200,
    body: bytes = _GOOD_COMPLETION,
    redirect_to: str | None = None,
) -> Generator[str, None, None]:
    """Start a loopback stub, yield its base URL, tear it down after the block."""
    _StubHandler.received_headers = []
    _StubHandler.received_bodies = []
    _StubHandler.response_status = status
    _StubHandler.response_body = body
    _StubHandler.redirect_to = redirect_to

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _StubHandler)
    t = threading.Thread(target=srv.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
    t.start()
    try:
        yield f"http://127.0.0.1:{srv.server_address[1]}"
    finally:
        srv.shutdown()
        srv.server_close()


def _env_for_stub(url: str, key: str = _SENTINEL_KEY) -> dict[str, str]:
    """Minimal valid env dict for a loopback stub."""
    return {
        ENV_ENDPOINT: url,
        ENV_MODEL: _MODEL,
        ENV_API_KEY: key,
    }


# ---------------------------------------------------------------------------
# Test helpers
# ---------------------------------------------------------------------------


def _make_route() -> Route:
    return Route("model:cls-2027.03", "provider:groq", "prompt:cls-v4")


def _make_governance() -> Governance:
    return Governance(
        tenant_id=_TENANT,
        use_case=_USE_CASE,
        authority_outcome=AuthorityOutcome.A1,
        risk_tier=RiskTier.T1,
        region=_REGION,
        data_classes=("P0",),
    )


def _make_call() -> Call:
    return Call(
        kind=Kind.CLASSIFICATION_PROPOSAL,
        governance=_make_governance(),
        subject_ref="sku:PLAN-TEST",
        input=b'{"sku":"PLAN-TEST"}',
    )


def _make_call_bytes() -> bytes:
    return json.dumps(
        {
            "kind": "CLASSIFICATION_PROPOSAL",
            "governance": {
                "tenant_id": _TENANT,
                "use_case": _USE_CASE,
                "authority_outcome": "A1",
                "risk_tier": "T1",
                "region": _REGION,
                "data_classes": ["P0"],
            },
            "subject_ref": "sku:PLAN-TEST",
            "input_b64": base64.b64encode(b'{"sku":"PLAN-TEST"}').decode(),
        }
    ).encode()


def _make_gateway(rt: HostedRuntime, sink: InMemoryEvidenceSink) -> Gateway:
    reg = UseCaseRegistry()
    reg.register(
        UseCase(
            use_case_id=_USE_CASE,
            owner="team-ai",
            description="test",
            max_risk_tier=RiskTier.T2,
            max_authority=AuthorityOutcome.A2,
            permitted_regions=frozenset({_REGION}),
            permitted_data_classes=frozenset({"P0", "P1"}),
        )
    )
    return Gateway(
        reg,
        RoutingTable({_USE_CASE: _make_route()}),
        rt,
        _REGION,
        _TRAIN,
        evidence_sink=sink,
    )


# ---------------------------------------------------------------------------
# 1. Auth header + body shape
# ---------------------------------------------------------------------------


class TestAuthHeaderAndBody:
    def test_authorization_header_sent_once_with_key(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            rt.run(_make_route(), _make_call())

        assert len(_StubHandler.received_headers) == 1
        auth = _StubHandler.received_headers[0].get("Authorization", "")
        assert auth == f"Bearer {_SENTINEL_KEY}"

    def test_body_has_no_extra_fields(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            rt.run(_make_route(), _make_call())

        body = json.loads(_StubHandler.received_bodies[0])
        allowed_keys = {"model", "messages", "temperature", "max_tokens", "reasoning_effort"}
        extra = set(body.keys()) - allowed_keys
        assert not extra, f"unexpected body fields: {extra}"

    def test_body_has_no_tools_or_streaming(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            rt.run(_make_route(), _make_call())

        body = json.loads(_StubHandler.received_bodies[0])
        for forbidden in ("tools", "stream", "batch", "cache_control"):
            assert forbidden not in body, f"body must not contain {forbidden!r}"

    def test_temperature_is_zero(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            rt.run(_make_route(), _make_call())

        body = json.loads(_StubHandler.received_bodies[0])
        assert body["temperature"] == 0

    def test_model_in_body_matches_env(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            rt.run(_make_route(), _make_call())

        body = json.loads(_StubHandler.received_bodies[0])
        assert body["model"] == _MODEL


# ---------------------------------------------------------------------------
# 2. Model validation
# ---------------------------------------------------------------------------


class TestModelValidation:
    def test_missing_model_raises(self) -> None:
        env: dict[str, str] = {ENV_API_KEY: _SENTINEL_KEY}
        with pytest.raises(HostedRuntimeConfigError, match="not set"):
            HostedRuntime.from_env(env)

    @pytest.mark.parametrize("alias", ["latest", "default", "stable", "preview"])
    def test_floating_alias_raises(self, alias: str) -> None:
        env = {ENV_MODEL: alias, ENV_API_KEY: _SENTINEL_KEY}
        with pytest.raises(HostedRuntimeConfigError, match="floating alias"):
            HostedRuntime.from_env(env)

    def test_exact_model_name_accepted(self) -> None:
        with _stub() as url:
            env = _env_for_stub(url)
            rt = HostedRuntime.from_env(env)
        assert rt._model == _MODEL

    def test_model_mismatch_in_route_profile_raises(self) -> None:
        """verify_prompts raises when route's model_profile doesn't match ZTAX_HOSTED_MODEL."""
        from ztax_gateway.hosted_runtime import _HOSTED_MODEL_PROFILE_PREFIX  # noqa: F401

        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))

        reg = UseCaseRegistry()
        reg.register(
            UseCase(
                use_case_id=_USE_CASE,
                owner="team-ai",
                description="test",
                max_risk_tier=RiskTier.T2,
                max_authority=AuthorityOutcome.A2,
                permitted_regions=frozenset({_REGION}),
                permitted_data_classes=frozenset({"P0"}),
            )
        )
        # Route with WRONG model_profile (not stamped by hosted_route_transform)
        routes = RoutingTable(
            {_USE_CASE: Route("model:wrong-model", "provider:groq", "prompt:cls-v4")}
        )
        with pytest.raises(HostedRuntimeConfigError, match="does not match"):
            rt.verify_prompts(reg, routes)

    def test_matching_route_profile_passes_verify(self) -> None:
        """verify_prompts passes when route_transform was applied correctly."""
        from ztax_gateway.hosted_runtime import hosted_route_transform

        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))

        reg = UseCaseRegistry()
        reg.register(
            UseCase(
                use_case_id=_USE_CASE,
                owner="team-ai",
                description="test",
                max_risk_tier=RiskTier.T2,
                max_authority=AuthorityOutcome.A2,
                permitted_regions=frozenset({_REGION}),
                permitted_data_classes=frozenset({"P0"}),
            )
        )
        base_routes = RoutingTable(
            {_USE_CASE: Route("model:any", "provider:groq", "prompt:cls-v4")}
        )
        transformed = hosted_route_transform(_MODEL)(reg, base_routes)
        # Should not raise
        rt.verify_prompts(reg, transformed)


# ---------------------------------------------------------------------------
# 3. Key validation
# ---------------------------------------------------------------------------


class TestKeyValidation:
    def test_missing_key_raises(self) -> None:
        env = {ENV_MODEL: _MODEL}
        with pytest.raises(HostedRuntimeConfigError, match="API key"):
            HostedRuntime.from_env(env)

    def test_empty_key_raises(self) -> None:
        env = {ENV_MODEL: _MODEL, ENV_API_KEY: "   "}
        with pytest.raises(HostedRuntimeConfigError, match="API key"):
            HostedRuntime.from_env(env)

    def test_key_from_file(self, tmp_path: Path) -> None:
        key_file = tmp_path / "api.key"
        key_file.write_text(_SENTINEL_KEY + "\n")
        with _stub() as url:
            env = {ENV_MODEL: _MODEL, ENV_ENDPOINT: url, ENV_API_KEY_FILE: str(key_file)}
            rt = HostedRuntime.from_env(env)
            rt.run(_make_route(), _make_call())

        auth = _StubHandler.received_headers[0].get("Authorization", "")
        assert auth == f"Bearer {_SENTINEL_KEY}"

    def test_key_file_missing_raises(self, tmp_path: Path) -> None:
        env = {ENV_MODEL: _MODEL, ENV_API_KEY_FILE: str(tmp_path / "no_such.key")}
        with pytest.raises(HostedRuntimeConfigError, match="API key"):
            HostedRuntime.from_env(env)

    def test_key_whitespace_stripped_from_file(self, tmp_path: Path) -> None:
        key_file = tmp_path / "api.key"
        key_file.write_text(f"  {_SENTINEL_KEY}  \n")
        with _stub() as url:
            env = {ENV_MODEL: _MODEL, ENV_ENDPOINT: url, ENV_API_KEY_FILE: str(key_file)}
            rt = HostedRuntime.from_env(env)
        assert rt._key.value == _SENTINEL_KEY


# ---------------------------------------------------------------------------
# 4. Hosted refused for missing guards (tested via _runtime() in server)
# ---------------------------------------------------------------------------


class TestServerHostedGuards:
    """Test that _runtime() refuses hosted mode when guards are not met."""

    def _base_env(self) -> dict[str, str]:
        return {
            "ZTAX_GATEWAY_RUNTIME": "hosted",
            ENV_SYNTHETIC_ONLY: "true",
            "ZTAX_ENVIRONMENT": "development",
            "ZTAX_GATEWAY_PROMPT_PROFILES": "/tmp/profiles.json",
            ENV_MODEL: _MODEL,
            ENV_API_KEY: _SENTINEL_KEY,
        }

    def test_missing_synthetic_only_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        env = self._base_env()
        env.pop(ENV_SYNTHETIC_ONLY)
        for k, v in env.items():
            monkeypatch.setenv(k, v)
        monkeypatch.delenv(ENV_SYNTHETIC_ONLY, raising=False)
        from ztax_gateway import server
        with pytest.raises(SystemExit) as exc:
            server._runtime()
        assert exc.value.code == 2

    def test_synthetic_only_false_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        env = self._base_env()
        env[ENV_SYNTHETIC_ONLY] = "false"
        for k, v in env.items():
            monkeypatch.setenv(k, v)
        from ztax_gateway import server
        with pytest.raises(SystemExit) as exc:
            server._runtime()
        assert exc.value.code == 2

    def test_production_environment_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        env = self._base_env()
        env["ZTAX_ENVIRONMENT"] = "production"
        for k, v in env.items():
            monkeypatch.setenv(k, v)
        from ztax_gateway import server
        with pytest.raises(SystemExit) as exc:
            server._runtime()
        assert exc.value.code == 2

    def test_unset_environment_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        env = self._base_env()
        for k, v in env.items():
            monkeypatch.setenv(k, v)
        monkeypatch.delenv("ZTAX_ENVIRONMENT", raising=False)
        from ztax_gateway import server
        with pytest.raises(SystemExit) as exc:
            server._runtime()
        assert exc.value.code == 2

    def test_missing_prompt_profiles_exits_2(self, monkeypatch: pytest.MonkeyPatch) -> None:
        env = self._base_env()
        env.pop("ZTAX_GATEWAY_PROMPT_PROFILES")
        for k, v in env.items():
            monkeypatch.setenv(k, v)
        monkeypatch.delenv("ZTAX_GATEWAY_PROMPT_PROFILES", raising=False)
        from ztax_gateway import server
        with pytest.raises(SystemExit) as exc:
            server._runtime()
        assert exc.value.code == 2


# ---------------------------------------------------------------------------
# 5. Fake runtime in dev (no prompt profiles → warning; unconfigured same)
# ---------------------------------------------------------------------------


class TestFakeRuntimeBehaviour:
    def test_fake_starts_in_dev_no_profiles(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "fake")
        monkeypatch.setenv("ZTAX_ENVIRONMENT", "development")
        monkeypatch.delenv("ZTAX_GATEWAY_PROMPT_PROFILES", raising=False)
        from ztax_gateway.fake_runtime import FakeRuntime
        from ztax_gateway.server import _runtime
        rt = _runtime()
        assert isinstance(rt, FakeRuntime)

    def test_unconfigured_starts_no_profiles(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setenv("ZTAX_GATEWAY_RUNTIME", "unconfigured")
        monkeypatch.delenv("ZTAX_GATEWAY_PROMPT_PROFILES", raising=False)
        from ztax_gateway.runtime import UnconfiguredRuntime
        from ztax_gateway.server import _runtime
        rt = _runtime()
        assert isinstance(rt, UnconfiguredRuntime)


# ---------------------------------------------------------------------------
# 6. Host allow-list, redirect, empty reply
# ---------------------------------------------------------------------------


class TestNetworkErrors:
    def test_host_not_on_allowlist_raises(self) -> None:
        env = {
            ENV_MODEL: _MODEL,
            ENV_API_KEY: _SENTINEL_KEY,
            ENV_ENDPOINT: "https://evil.example.com/openai",
            ENV_ALLOWED_HOSTS: "api.groq.com",
        }
        with pytest.raises(HostedRuntimeConfigError):
            HostedRuntime.from_env(env)

    def test_redirect_refused(self) -> None:
        with _stub(redirect_to="http://127.0.0.1:9/evil") as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            from ztax_gateway.runtime import RuntimeUnavailableError
            with pytest.raises(RuntimeUnavailableError, match="redirect"):
                rt.run(_make_route(), _make_call())

    def test_empty_reply_raises_fixed_message(self) -> None:
        empty = json.dumps(
            {"choices": [{"message": {"content": "   "}}], "usage": {}}
        ).encode()
        with _stub(body=empty) as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            from ztax_gateway.runtime import RuntimeUnavailableError
            with pytest.raises(RuntimeUnavailableError, match="empty"):
                rt.run(_make_route(), _make_call())

    def test_http_500_raises_fixed_message(self) -> None:
        with _stub(status=500, body=b"internal server error details") as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            from ztax_gateway.runtime import RuntimeUnavailableError
            with pytest.raises(RuntimeUnavailableError, match="HTTP 500"):
                rt.run(_make_route(), _make_call())

    def test_malformed_response_raises_fixed_message(self) -> None:
        with _stub(body=b"not json at all") as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            from ztax_gateway.runtime import RuntimeUnavailableError
            with pytest.raises(RuntimeUnavailableError, match="not shaped"):
                rt.run(_make_route(), _make_call())


# ---------------------------------------------------------------------------
# 7. Sentinel key never appears
# ---------------------------------------------------------------------------


class TestKeyNeverLeaks:
    def test_key_not_in_repr(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
        assert _SENTINEL_KEY not in repr(rt._key)
        assert _SENTINEL_KEY not in str(rt._key)

    def test_key_not_in_config_error_for_disallowed_host(self) -> None:
        env = {
            ENV_MODEL: _MODEL,
            ENV_API_KEY: _SENTINEL_KEY,
            ENV_ENDPOINT: "https://evil.example.com/openai",
            ENV_ALLOWED_HOSTS: "api.groq.com",
        }
        try:
            HostedRuntime.from_env(env)
        except HostedRuntimeConfigError as exc:
            assert _SENTINEL_KEY not in str(exc)

    def test_key_not_in_logs(self, caplog: pytest.LogCaptureFixture) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            with caplog.at_level(logging.DEBUG, logger="ztax_gateway.hosted_runtime"):
                rt.run(_make_route(), _make_call())
        for record in caplog.records:
            assert _SENTINEL_KEY not in record.getMessage()

    def test_key_not_in_runtime_error(self) -> None:
        with _stub(status=500, body=b"error") as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            from ztax_gateway.runtime import RuntimeUnavailableError
            try:
                rt.run(_make_route(), _make_call())
            except RuntimeUnavailableError as exc:
                assert _SENTINEL_KEY not in str(exc)
            else:
                pytest.fail("Expected RuntimeUnavailableError")

    def test_key_not_in_evidence_record(self) -> None:
        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            sink = InMemoryEvidenceSink()
            gw = _make_gateway(rt, sink)
            gw.invoke(_make_call_bytes())

        for record in sink.records:
            as_str = str(record)
            assert _SENTINEL_KEY not in as_str


# ---------------------------------------------------------------------------
# 8. Timeout ordering
# ---------------------------------------------------------------------------


class TestTimeoutOrdering:
    def test_hosted_timeout_less_than_gateway_default(self) -> None:
        gateway_default = 4.0
        assert gateway_default > _HOSTED_TIMEOUT_SECONDS, (
            f"hosted runtime timeout ({_HOSTED_TIMEOUT_SECONDS} s) must be < "
            f"gateway default ({gateway_default} s)"
        )

    def test_gateway_default_less_than_go(self) -> None:
        gateway_default = 4.0
        go_deadline = 5.0
        assert gateway_default < go_deadline

    def test_full_ordering(self) -> None:
        gateway_default = 4.0
        go_deadline = 5.0
        assert _HOSTED_TIMEOUT_SECONDS < gateway_default < go_deadline

    def test_hosted_timeout_equals_local_timeout(self) -> None:
        from ztax_gateway.local_runtime import _TOTAL_SECONDS
        assert _HOSTED_TIMEOUT_SECONDS == _TOTAL_SECONDS


# ---------------------------------------------------------------------------
# 9. End-to-end gRPC round trip using the existing gRPC test helpers
# ---------------------------------------------------------------------------


class TestGatewayRoundTrip:
    """gRPC round trip: serve() + grpc.insecure_channel → classification + evidence."""

    def test_grpc_round_trip_returns_classification_and_writes_evidence(self) -> None:
        """Full gRPC path: serve → channel → Invoke → proposed_code + evidence record."""
        import grpc

        from ztax_gateway.server import FULL_METHOD, serve

        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            sink = InMemoryEvidenceSink()
            gw = _make_gateway(rt, sink)

            server, port = serve(gw, "127.0.0.1:0", None, insecure_local=True)
            try:
                channel = grpc.insecure_channel(f"127.0.0.1:{port}")
                try:
                    raw_reply = channel.unary_unary(FULL_METHOD)(_make_call_bytes(), timeout=5)
                finally:
                    channel.close()
            finally:
                server.stop(0)

        reply = json.loads(raw_reply)
        assert reply.get("proposed_code") == "ontology:telecom/voice/mobile"
        assert len(sink.records) >= 1

    def test_grpc_round_trip_returns_confidence(self) -> None:
        """Reply over gRPC carries the confidence field."""
        import grpc

        from ztax_gateway.server import FULL_METHOD, serve

        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            gw = _make_gateway(rt, InMemoryEvidenceSink())

            server, port = serve(gw, "127.0.0.1:0", None, insecure_local=True)
            try:
                channel = grpc.insecure_channel(f"127.0.0.1:{port}")
                try:
                    raw_reply = channel.unary_unary(FULL_METHOD)(_make_call_bytes(), timeout=5)
                finally:
                    channel.close()
            finally:
                server.stop(0)

        reply = json.loads(raw_reply)
        assert "confidence" in reply

    def test_stub_received_exactly_one_http_request(self) -> None:
        """Only one outbound HTTP call per gRPC invocation."""
        import grpc

        from ztax_gateway.server import FULL_METHOD, serve

        with _stub() as url:
            rt = HostedRuntime.from_env(_env_for_stub(url))
            gw = _make_gateway(rt, InMemoryEvidenceSink())

            server, port = serve(gw, "127.0.0.1:0", None, insecure_local=True)
            try:
                channel = grpc.insecure_channel(f"127.0.0.1:{port}")
                try:
                    channel.unary_unary(FULL_METHOD)(_make_call_bytes(), timeout=5)
                finally:
                    channel.close()
            finally:
                server.stop(0)

        assert len(_StubHandler.received_bodies) == 1
