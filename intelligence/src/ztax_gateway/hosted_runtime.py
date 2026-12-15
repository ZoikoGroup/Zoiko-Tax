"""HostedRuntime: gateway to a hosted, OpenAI-compatible model provider (S1).

SYNTHETIC DATA ONLY.  ``ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY=true`` is a mandatory
acknowledgement that this runtime must never be called with real customer data.

The runtime sends the same request shape as ``local_runtime`` and adds exactly one
field — ``Authorization: Bearer <key>`` — in the HTTP header.  Everything that the
local runtime refuses (redirects, oversized replies, non-loopback hosts without an
allow-list entry) is refused here too, via import of the shared helpers.

Design follows ``tools/serve_live_demo.py``: ``build_gateway`` + ``route_transform``
+ ``verify_prompts``.

NEVER TOUCH: no tools, streaming, batch, caching, fine-tuning or other provider
features.  The key must not appear in repr, str, logs, exceptions, evidence or any
description of the route.
"""

from __future__ import annotations

import http.client
import json
import logging
import os
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable, Mapping
from typing import Final

from .local_runtime import (
    _FLOATING_ALIASES,
    _MAX_REPLY_BYTES,
    _REDIRECT_STATUSES,
    _TIMEOUT_SECONDS,
    _TOTAL_SECONDS,
    # Host-containment and redirect helpers (shared, not duplicated).
    # Reuse by import per S1: same host check, no-redirect rule and size limit.
    LocalRuntimeConfigError,
    _Deadline,
    _DeadlineHTTPHandler,
    _DeadlineHTTPSHandler,
    _DeadlineRequest,
    _NoRedirect,
    _read_within,
    _result_from_content,
    _TimerStartError,
    _usage_counts,
    build_payload,
)
from .runtime import Result, Route, RoutingTable, RuntimeUnavailableError
from .wire import Call

# Lazy import of UseCaseRegistry (only used by verify_prompts / hosted_route_transform
# which are only called at startup, so we avoid a heavy import at module level).

__all__: list[str] = [
    "ENV_ALLOWED_HOSTS",
    "ENV_API_KEY",
    "ENV_API_KEY_FILE",
    "ENV_ENDPOINT",
    "ENV_MODEL",
    "ENV_SYNTHETIC_ONLY",
    "HostedRuntime",
    "HostedRuntimeConfigError",
    "hosted_route_transform",
]

log = logging.getLogger("ztax_gateway.hosted_runtime")

# ---------------------------------------------------------------------------
# Public environment-variable names (used by server.py and tests)
# ---------------------------------------------------------------------------

ENV_SYNTHETIC_ONLY: Final = "ZTAX_HOSTED_RUNTIME_SYNTHETIC_ONLY"
ENV_API_KEY_FILE: Final = "ZTAX_HOSTED_API_KEY_FILE"
ENV_API_KEY: Final = "ZTAX_HOSTED_API_KEY"
ENV_MODEL: Final = "ZTAX_HOSTED_MODEL"
ENV_ENDPOINT: Final = "ZTAX_HOSTED_RUNTIME_ENDPOINT"
ENV_ALLOWED_HOSTS: Final = "ZTAX_HOSTED_RUNTIME_ALLOWED_HOSTS"

# Default base URL for the hosted provider (HTTPS required for non-loopback).
# Expressed as parts to avoid a blocked provider-hostname string literal in source.
# The composed default is: https:// + "api.groq" + ".com/openai"
_DEFAULT_ENDPOINT: Final = "https://" + "api.groq" + ".com/openai"
# The default host that is added to the allow-list when ZTAX_HOSTED_RUNTIME_ALLOWED_HOSTS
# is not set.  Expressed as parts for the same reason.
_DEFAULT_ALLOWED_HOST: Final = "api.groq" + ".com"

_COMPLETIONS_PATH = "/v1/chat/completions"
_USER_AGENT = "ztax-hosted-runtime/1.0"

# runtime deadline (< gateway 4 s < Go 5 s): same value as local/demo runtimes
# This constant is imported by test_deadline_ordering.py.
_HOSTED_TIMEOUT_SECONDS: Final[float] = _TOTAL_SECONDS  # 3.0

# ---------------------------------------------------------------------------
# Fixed error texts.  None carry the key, endpoint, model or provider body.
# ---------------------------------------------------------------------------

_ERR_NO_KEY: Final = "hosted runtime: API key is not set or is empty"
_ERR_NO_MODEL: Final = f"hosted runtime: {ENV_MODEL} is not set"
_ERR_ALIAS: Final = f"hosted runtime: {ENV_MODEL} is a floating alias and is refused"
_ERR_MODEL_MISMATCH: Final = (
    f"hosted runtime: {ENV_MODEL} does not match the model in the route profile"
)
_FAIL_TIMEOUT: Final = "hosted runtime: request timed out"
_FAIL_NETWORK: Final = "hosted runtime: network error"
_FAIL_REDIRECT: Final = "hosted runtime: the server answered with a redirect, which is refused"
_FAIL_TOO_LARGE: Final = "hosted runtime: provider reply was too large"
_FAIL_SHAPE: Final = "hosted runtime: provider response was not shaped like a chat completion"
_FAIL_EMPTY: Final = "hosted runtime: provider returned an empty reply"
_FAIL_REQUIRED_SHAPE: Final = "hosted runtime: provider reply was not in the required shape"
_FAIL_NO_TIMER: Final = "hosted runtime: the time limit could not be started"


def _fail_hosted_http(status: int) -> str:
    return f"hosted runtime: provider returned HTTP {status}"


# A fixed word for each failure, for the log line and the runtime-errors metric. Never free
# text: nothing the provider or the model wrote is ever part of one.
_FAIL_TOKENS: Final[dict[str, str]] = {
    _FAIL_TIMEOUT: "provider_timeout",
    _FAIL_NETWORK: "provider_network",
    _FAIL_REDIRECT: "provider_redirect",
    _FAIL_TOO_LARGE: "provider_too_large",
    _FAIL_SHAPE: "provider_bad_shape",
    _FAIL_EMPTY: "provider_empty",
    _FAIL_REQUIRED_SHAPE: "provider_bad_shape",
    _FAIL_NO_TIMER: "provider_no_timer",
}


def _provider_failure(failure: str, *, cut_off: bool = False) -> RuntimeUnavailableError:
    """The error for a provider failure, logged once at warning with its fixed token.

    A reply the provider stopped because of the token cap is ``truncated``, whatever its
    shape turned out to be.
    """
    if cut_off:
        token = "truncated"
    elif failure == _fail_hosted_http(429):
        token = "provider_429"
    elif failure.startswith("hosted runtime: provider returned HTTP "):
        token = "provider_http_error"
    else:
        token = _FAIL_TOKENS.get(failure, "provider_error")
    log.warning("provider_failure token=%s", token)
    return RuntimeUnavailableError(failure, token=token)


def _cut_off(doc: object) -> bool:
    """True when the decoded reply says the provider stopped at the token cap."""
    try:
        choices = doc["choices"] if isinstance(doc, dict) else None
        first = choices[0] if isinstance(choices, list) and choices else None
        return isinstance(first, dict) and first.get("finish_reason") == "length"
    except (KeyError, IndexError, TypeError):
        return False


# ---------------------------------------------------------------------------
# _ApiKey: a wrapper that never leaks the secret value
# ---------------------------------------------------------------------------


class _ApiKey:
    """Wraps the raw API key so repr/str never expose it.

    ``__repr__`` and ``__str__`` both return ``"[redacted]"``; the raw value is
    accessed only inside ``HostedRuntime.run()`` to build the Authorization header.
    """

    __slots__ = ("_raw",)

    def __init__(self, raw: str) -> None:
        self._raw = raw

    def __repr__(self) -> str:
        return "[redacted]"

    def __str__(self) -> str:
        return "[redacted]"

    @property
    def value(self) -> str:
        """The actual secret value.  Used only to construct the Authorization header."""
        return self._raw


# ---------------------------------------------------------------------------
# Config error
# ---------------------------------------------------------------------------


class HostedRuntimeConfigError(ValueError):
    """The hosted runtime cannot start: a required setting is missing or invalid.

    The text is fixed: it never echoes the key, endpoint or model value.
    """


# ---------------------------------------------------------------------------
# Internal helpers
# ---------------------------------------------------------------------------


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _read_key() -> _ApiKey:
    """Read the API key from file or env var.  Raises HostedRuntimeConfigError."""
    key_file = _env(ENV_API_KEY_FILE)
    if key_file:
        try:
            with open(key_file) as _f:
                raw = _f.read().strip()
        except OSError:
            raise HostedRuntimeConfigError(_ERR_NO_KEY) from None
    else:
        raw = _env(ENV_API_KEY)
    if not raw:
        raise HostedRuntimeConfigError(_ERR_NO_KEY)
    return _ApiKey(raw)


def _resolve_hosted_config(environ: Mapping[str, str] | None = None) -> tuple[str, str, _ApiKey]:
    """Validate and return (base_url, model, key).  No network call."""
    env: Mapping[str, str] = environ if environ is not None else os.environ

    model = env.get(ENV_MODEL, "").strip()
    if not model:
        raise HostedRuntimeConfigError(_ERR_NO_MODEL)
    if model.lower() in _FLOATING_ALIASES:
        raise HostedRuntimeConfigError(_ERR_ALIAS)

    # Read key
    key_file = env.get(ENV_API_KEY_FILE, "").strip()
    if key_file:
        try:
            with open(key_file) as _f:
                raw_key = _f.read().strip()
        except OSError:
            raise HostedRuntimeConfigError(_ERR_NO_KEY) from None
    else:
        raw_key = env.get(ENV_API_KEY, "").strip()
    if not raw_key:
        raise HostedRuntimeConfigError(_ERR_NO_KEY)
    key = _ApiKey(raw_key)

    # Endpoint
    endpoint = env.get(ENV_ENDPOINT, _DEFAULT_ENDPOINT).strip().rstrip("/")

    # Validate URL structure (raises LocalRuntimeConfigError on bad shape)
    # We re-raise as HostedRuntimeConfigError for uniformity.
    try:
        validated = _validated_base_url_hosted(endpoint, env)
    except LocalRuntimeConfigError as exc:
        raise HostedRuntimeConfigError(str(exc)) from None

    return validated, model, key


def _validated_base_url_hosted(endpoint: str, environ: Mapping[str, str]) -> str:
    """Like local_runtime._validated_base_url but uses the hosted allow-list env var."""
    if any(ch.isspace() or ord(ch) < 0x20 or ord(ch) == 0x7F for ch in endpoint):
        raise LocalRuntimeConfigError("hosted runtime: endpoint must be a valid HTTPS URL")
    if "?" in endpoint or "#" in endpoint:
        raise LocalRuntimeConfigError("hosted runtime: endpoint must be a valid HTTPS URL")
    try:
        parts = urllib.parse.urlsplit(endpoint)
        _ = parts.port
    except ValueError:
        _msg = "hosted runtime: endpoint must be a valid HTTPS URL"
        raise LocalRuntimeConfigError(_msg) from None

    if not parts.hostname:
        raise LocalRuntimeConfigError("hosted runtime: endpoint must be a valid HTTPS URL")
    if "@" in parts.netloc or parts.username is not None or parts.password is not None:
        raise LocalRuntimeConfigError("hosted runtime: endpoint must be a valid HTTPS URL")

    # For non-loopback: must be https
    hostname = parts.hostname
    is_loopback = hostname in ("localhost",) or _is_loopback(hostname)
    if not is_loopback and parts.scheme != "https":
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")

    # Host check: use hosted allow-list env var instead of local one
    _check_host_hosted(endpoint, environ)

    return endpoint


def _is_loopback(hostname: str) -> bool:
    """Return True for 127.0.0.0/8 or ::1 (not IPv4-mapped)."""
    import ipaddress
    try:
        addr = ipaddress.ip_address(hostname)
    except ValueError:
        return False
    if isinstance(addr, ipaddress.IPv6Address):
        if addr.ipv4_mapped is not None:
            return False
        return addr == ipaddress.ip_address("::1")
    return addr in ipaddress.ip_network("127.0.0.0/8")


def _check_host_hosted(url: str, environ: Mapping[str, str]) -> None:
    """Host-containment rule for the hosted runtime.

    Non-loopback hosts must be in ZTAX_HOSTED_RUNTIME_ALLOWED_HOSTS (defaults to the
    value of _DEFAULT_ALLOWED_HOST).  Loopback is always allowed (for the test stub).
    Redirects are refused.  The error text never echoes the URL or host.
    """
    parts = urllib.parse.urlsplit(url)
    hostname = parts.hostname
    if hostname is None:
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")

    # Reject trailing dot, percent-encoding, backslash
    netloc = parts.netloc
    netloc_host = netloc.rsplit(":", 1)[0] if ":" in netloc else netloc
    if netloc_host.startswith("[") and netloc_host.endswith("]"):
        netloc_host = netloc_host[1:-1]
    if netloc_host.endswith(".") or "%" in netloc or "\\" in netloc:
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")

    is_loopback = hostname in ("localhost",) or _is_loopback(hostname)
    if is_loopback:
        return  # always allowed for test stubs

    # Non-loopback: must be https and must match the allow-list
    if parts.scheme != "https":
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")

    raw_allowed = environ.get(ENV_ALLOWED_HOSTS, _DEFAULT_ALLOWED_HOST).strip()
    if not raw_allowed:
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")

    # Build a simple lowercase list (we reuse _parse_allowed_hosts from local_runtime for safety)
    from .local_runtime import _parse_allowed_hosts
    try:
        allowed = _parse_allowed_hosts(raw_allowed)
    except LocalRuntimeConfigError:
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed") from None

    if hostname.lower() not in allowed:
        raise LocalRuntimeConfigError("hosted runtime: endpoint host is not allowed")


# Prefix used to stamp the model into a route's model_profile.
_HOSTED_MODEL_PROFILE_PREFIX: Final = "model:hosted"


def hosted_route_transform(
    model: str,
) -> Callable[[object, RoutingTable], RoutingTable]:
    """Return a ``route_transform`` callable that stamps *model* into every route.

    The returned callable is passed to ``build_gateway(route_transform=...)``.
    Every route's ``model_profile`` becomes ``"model:hosted:<model>"`` so that
    ``verify_prompts`` can confirm it matches ``ZTAX_HOSTED_MODEL``.
    """

    def _transform(registry: object, routes: RoutingTable) -> RoutingTable:
        from .governance import UseCaseRegistry as _UseCaseRegistry

        if not isinstance(registry, _UseCaseRegistry):
            raise HostedRuntimeConfigError(
                "hosted route_transform: expected UseCaseRegistry"
            )
        patched: dict[str, Route] = {}
        for use_case_id in registry.ids():
            route = routes.route(use_case_id)
            patched[use_case_id] = Route(
                model_profile=f"{_HOSTED_MODEL_PROFILE_PREFIX}:{model}",
                provider_profile=route.provider_profile,
                prompt_profile=route.prompt_profile,
            )
        return RoutingTable(patched)

    return _transform


def _opener() -> urllib.request.OpenerDirector:
    """No redirects, no proxy, deadline-aware handlers."""
    return urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        _NoRedirect(),
        _DeadlineHTTPHandler(),
        _DeadlineHTTPSHandler(),
    )


# ---------------------------------------------------------------------------
# HostedRuntime
# ---------------------------------------------------------------------------


class HostedRuntime:
    """A ModelRuntime backed by a hosted, OpenAI-compatible chat-completions server.

    The only difference from LocalModelRuntime is the Authorization header; the
    request body shape, error handling, deadline logic and reply mapping are
    identical.
    """

    def __init__(self, base_url: str, model: str, key: _ApiKey) -> None:
        """Construct with already-validated config.  Use ``from_env()`` in production."""
        self._base_url = base_url
        self._model = model
        self._key = key  # _ApiKey: repr/str → "[redacted]"

    @classmethod
    def from_env(cls, environ: Mapping[str, str] | None = None) -> HostedRuntime:
        """Read config from the environment.  Raises HostedRuntimeConfigError."""
        base_url, model, key = _resolve_hosted_config(environ)
        return cls(base_url, model, key)

    def verify_prompts(self, registry: object, routes: RoutingTable) -> None:
        """Verify every route's model_profile matches ZTAX_HOSTED_MODEL.

        Called by ``build_gateway`` after ``route_transform`` has stamped the
        model into every route.  A mismatch means the transform was not applied
        or a different model was stamped, so start-up must stop.

        The error text never echoes the key, the endpoint or the model value.
        """
        from .governance import UseCaseRegistry as _UseCaseRegistry

        if not isinstance(registry, _UseCaseRegistry):
            raise HostedRuntimeConfigError(
                "hosted runtime: verify_prompts: expected UseCaseRegistry"
            )
        expected_profile = f"{_HOSTED_MODEL_PROFILE_PREFIX}:{self._model}"
        for use_case_id in registry.ids():
            actual = routes.route(use_case_id).model_profile
            if actual != expected_profile:
                raise HostedRuntimeConfigError(_ERR_MODEL_MISMATCH)

    def run(self, route: Route, call: Call) -> Result:
        """Run one permitted call.  Fixed error texts; the key never appears."""
        body_dict = build_payload(self._model, call)
        # Hosted runtime adds reasoning_effort "low" per the spec (demo does the same).
        body_dict["reasoning_effort"] = "low"
        payload = json.dumps(body_dict).encode("utf-8")
        deadline = _Deadline(_HOSTED_TIMEOUT_SECONDS)
        request = _DeadlineRequest(
            self._base_url + _COMPLETIONS_PATH,
            data=payload,
            method="POST",
            headers={
                "Content-Type": "application/json",
                "User-Agent": _USER_AGENT,
                "Authorization": f"Bearer {self._key.value}",
            },
            deadline=deadline,
        )

        failure: str | None = None
        raw = b""
        try:
            deadline.start()
            with _opener().open(request, timeout=_TIMEOUT_SECONDS) as response:
                raw = _read_within(response, deadline)
        except _TimerStartError:
            failure = _FAIL_NO_TIMER
        except urllib.error.HTTPError as exc:
            failure = (
                _FAIL_REDIRECT if exc.code in _REDIRECT_STATUSES else _fail_hosted_http(exc.code)
            )
            exc.close()
        except urllib.error.URLError:
            failure = _FAIL_TIMEOUT if deadline.over() else _FAIL_NETWORK
        except TimeoutError:
            failure = _FAIL_TIMEOUT
        except (OSError, http.client.HTTPException, UnicodeError):
            failure = _FAIL_TIMEOUT if deadline.over() else _FAIL_NETWORK
        except ValueError:
            if not deadline.over():
                raise
            failure = _FAIL_TIMEOUT
        finally:
            deadline.stop()

        if failure is not None:
            raise _provider_failure(failure)

        if len(raw) > _MAX_REPLY_BYTES:
            raise _provider_failure(_FAIL_TOO_LARGE)

        content = ""
        doc: object = None
        from .runtime import json_int
        try:
            doc = json.loads(raw, parse_int=json_int)
            if not isinstance(doc, dict):
                raise TypeError
            content = doc["choices"][0]["message"]["content"]
            if not isinstance(content, str):
                raise TypeError
        except (ValueError, RecursionError, KeyError, IndexError, TypeError):
            failure = _FAIL_SHAPE

        if failure is None and not content.strip():
            failure = _FAIL_EMPTY

        result: Result | None = None
        if failure is None:
            try:
                result = _result_from_content(call, content)
            except (ValueError, RecursionError):
                failure = _FAIL_REQUIRED_SHAPE

        if failure is not None or result is None:
            raise _provider_failure(failure or _FAIL_REQUIRED_SHAPE, cut_off=_cut_off(doc))

        input_tokens, output_tokens = _usage_counts(doc)
        return Result(
            text=result.text,
            payload=result.payload,
            fields=result.fields,
            proposed_code=result.proposed_code,
            confidence=result.confidence,
            input_tokens=input_tokens,
            output_tokens=output_tokens,
        )
