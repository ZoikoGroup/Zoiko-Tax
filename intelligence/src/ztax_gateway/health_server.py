"""Optional standard-library HTTP server for /healthz, /readyz, and /metrics (S6).

Off by default unless ``ZTAX_GATEWAY_HEALTH_ADDRESS`` is set.  Runs on a daemon
thread, accepts GET only (never reads a request body), and never includes paths,
hostnames, settings, keys, or provider text in any response.
"""

from __future__ import annotations

import ipaddress
import json
import os
import threading
from collections.abc import Callable
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Final

from .evidence_file_sink import FanOutEvidenceSink, FileEvidenceSink
from .gateway_metrics import GatewayMetrics
from .governance import UseCaseRegistry
from .runtime import ModelRuntime, UnconfiguredRuntime

__all__: list[str] = [
    "ENV_HEALTH_ADDRESS",
    "ENV_HEALTH_ALLOW_NON_LOOPBACK",
    "HealthServer",
    "HealthServerConfigError",
    "ReadinessProbe",
    "parse_health_address",
    "start_health_server_from_env",
]

ENV_HEALTH_ADDRESS: Final = "ZTAX_GATEWAY_HEALTH_ADDRESS"
ENV_HEALTH_ALLOW_NON_LOOPBACK: Final = "ZTAX_GATEWAY_HEALTH_ALLOW_NON_LOOPBACK"

_ALLOWED_NOT_READY_REASONS: Final[frozenset[str]] = frozenset(
    {
        "runtime_not_configured",
        "evidence_not_writable",
        "shutting_down",
    }
)


class HealthServerConfigError(ValueError):
    """Raised when health-server settings are invalid or unsafe."""


def _is_loopback_host(host: str) -> bool:
    if host.lower() == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


def parse_health_address(
    raw_address: str,
    *,
    allow_non_loopback: bool = False,
) -> tuple[str, int]:
    """Parse ``host:port`` (or ``[ipv6]:port``) and enforce loopback unless allowed."""
    value = raw_address.strip()
    if not value:
        raise HealthServerConfigError(f"{ENV_HEALTH_ADDRESS} must not be empty")

    if value.startswith("["):
        end_bracket = value.find("]")
        if end_bracket == -1 or len(value) <= end_bracket + 2 or value[end_bracket + 1] != ":":
            raise HealthServerConfigError(
                f"{ENV_HEALTH_ADDRESS} must be formatted as host:port"
            )
        host = value[1:end_bracket].strip()
        port_raw = value[end_bracket + 2 :].strip()
    else:
        if value.count(":") != 1:
            raise HealthServerConfigError(
                f"{ENV_HEALTH_ADDRESS} must be formatted as host:port"
            )
        host, port_raw = (part.strip() for part in value.split(":", 1))

    if not host or not port_raw or any(ch.isspace() for ch in host):
        raise HealthServerConfigError(f"{ENV_HEALTH_ADDRESS} must be formatted as host:port")

    try:
        port = int(port_raw)
    except ValueError:
        raise HealthServerConfigError(
            f"{ENV_HEALTH_ADDRESS} port must be an integer between 0 and 65535"
        ) from None

    if not (0 <= port <= 65535):
        raise HealthServerConfigError(
            f"{ENV_HEALTH_ADDRESS} port must be an integer between 0 and 65535"
        )

    if not _is_loopback_host(host) and not allow_non_loopback:
        raise HealthServerConfigError(
            f"{ENV_HEALTH_ADDRESS} non-loopback host requires "
            f"{ENV_HEALTH_ALLOW_NON_LOOPBACK}=true"
        )

    return host, port


def _resolve_evidence_dir(evidence_sink: object) -> Path | None:
    if isinstance(evidence_sink, FileEvidenceSink):
        return evidence_sink.path.parent
    if isinstance(evidence_sink, FanOutEvidenceSink) and isinstance(
        evidence_sink._primary, FileEvidenceSink
    ):
        return evidence_sink._primary.path.parent
    return None


def _is_dir_writable(folder: Path) -> bool:
    return folder.is_dir() and os.access(folder, os.W_OK | os.X_OK)


class ReadinessProbe:
    """Evaluate gateway readiness without writing files or exposing paths."""

    def __init__(
        self,
        *,
        runtime: ModelRuntime,
        registry: UseCaseRegistry,
        evidence_sink: object = None,
        dir_writable_fn: Callable[[Path], bool] | None = None,
    ) -> None:
        self._runtime = runtime
        self._registry = registry
        self._evidence_dir = _resolve_evidence_dir(evidence_sink)
        self._dir_writable_fn = dir_writable_fn or _is_dir_writable
        self._shutting_down = False
        self._lock = threading.Lock()

    def mark_shutting_down(self) -> None:
        with self._lock:
            self._shutting_down = True

    def check(self) -> tuple[bool, str | None]:
        """Return ``(True, None)`` when ready, else ``(False, reason_token)``."""
        with self._lock:
            shutting_down = self._shutting_down
        if shutting_down:
            return False, "shutting_down"
        if isinstance(self._runtime, UnconfiguredRuntime) or not self._registry.ids():
            return False, "runtime_not_configured"
        if self._evidence_dir is not None and not self._dir_writable_fn(self._evidence_dir):
            return False, "evidence_not_writable"
        return True, None


class _ReuseAddrHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def _make_handler(
    metrics: GatewayMetrics,
    readiness: ReadinessProbe,
) -> type[BaseHTTPRequestHandler]:
    class _Handler(BaseHTTPRequestHandler):
        def _send(self, status: int, content_type: str, body: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)

        def _method_not_allowed(self) -> None:
            body = b"method not allowed\n"
            self.send_response(405)
            self.send_header("Allow", "GET")
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:
            path = self.path.split("?", 1)[0]
            if path == "/healthz":
                self._send(200, "text/plain; charset=utf-8", b"ok\n")
                return
            if path == "/readyz":
                ready, reason = readiness.check()
                if ready:
                    self._send(200, "application/json", b'{"status":"ready"}')
                    return
                safe_reason = (
                    reason if reason in _ALLOWED_NOT_READY_REASONS else "runtime_not_configured"
                )
                payload = json.dumps(
                    {"status": "not_ready", "reason": safe_reason},
                    separators=(",", ":"),
                ).encode("utf-8")
                self._send(503, "application/json", payload)
                return
            if path == "/metrics":
                body = metrics.render_prometheus().encode("utf-8")
                self._send(200, "text/plain; version=0.0.4; charset=utf-8", body)
                return
            self._send(404, "text/plain; charset=utf-8", b"not found\n")

        def do_POST(self) -> None:
            self._method_not_allowed()

        def do_PUT(self) -> None:
            self._method_not_allowed()

        def do_DELETE(self) -> None:
            self._method_not_allowed()

        def do_PATCH(self) -> None:
            self._method_not_allowed()

        def do_HEAD(self) -> None:
            self._method_not_allowed()

        def do_OPTIONS(self) -> None:
            self._method_not_allowed()

        def log_message(self, format: str, *args: Any) -> None:
            return

    return _Handler


class HealthServer:
    """Lifecycle wrapper around the daemon HTTP health/metrics thread."""

    def __init__(
        self,
        host: str,
        port: int,
        metrics: GatewayMetrics,
        readiness: ReadinessProbe,
    ) -> None:
        self._readiness = readiness
        handler = _make_handler(metrics, readiness)
        self._httpd = _ReuseAddrHTTPServer((host, port), handler)
        self._thread = threading.Thread(
            target=self._httpd.serve_forever,
            name="ztax-gateway-health",
            daemon=True,
        )
        self._stopped = False

    @property
    def port(self) -> int:
        return int(self._httpd.server_address[1])

    @property
    def thread(self) -> threading.Thread:
        return self._thread

    def start(self) -> None:
        self._thread.start()

    def stop(self) -> None:
        if self._stopped:
            return
        self._stopped = True
        self._readiness.mark_shutting_down()
        self._httpd.shutdown()
        self._httpd.server_close()
        self._thread.join(timeout=5.0)


def start_health_server_from_env(
    metrics: GatewayMetrics,
    readiness: ReadinessProbe,
) -> HealthServer | None:
    """Start the health HTTP server if ``ZTAX_GATEWAY_HEALTH_ADDRESS`` is set."""
    raw_address = os.environ.get(ENV_HEALTH_ADDRESS, "").strip()
    if not raw_address:
        return None
    allow_non_loopback = (
        os.environ.get(ENV_HEALTH_ALLOW_NON_LOOPBACK, "").strip().lower() == "true"
    )
    host, port = parse_health_address(raw_address, allow_non_loopback=allow_non_loopback)
    server = HealthServer(host, port, metrics, readiness)
    server.start()
    return server
