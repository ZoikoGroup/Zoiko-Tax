"""What runs a permitted call: the routing table and the model runtime seam.

The Gateway decides *whether* a call may proceed (``governance.authorise``)
before it decides *how*. This module is the how, and it is deliberately thin:

* ``RoutingTable`` maps a registered use case to the model, provider and
  prompt profile that serve it. The routing is the Gateway's, never the
  caller's — the Go client sends governance, and the reply tells it which
  profiles produced the result (ADR-0006 §2.7).
* ``ModelRuntime`` is the seam a provider adapter implements. The production
  default is ``UnconfiguredRuntime``, which refuses every call with
  ``AI_GATEWAY_NOT_CONFIGURED``: a cell with no approved provider says so,
  rather than answering from a stand-in. Wiring a real provider is a reviewed
  change on the AI train with credentials from the Gateway's own vault
  namespace (ADR-0017 §2.5), and nothing in the transport changes when it
  lands.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol

from .wire import Call, Kind


class RuntimeNotConfiguredError(Exception):
    """No model runtime is configured for this cell."""


class RuntimeUnavailableError(Exception):
    """The configured runtime failed transiently. Safe to retry: an advisory
    call has no side effect.

    ``token`` is an optional fixed, low-cardinality word for logs and the
    ``ztax_gateway_runtime_errors_total`` metric (for example ``provider_429``,
    ``provider_timeout`` or ``truncated``). It is never free text and never carries
    anything a provider or a model wrote. Without one the metric kind is ``unavailable``.
    """

    def __init__(self, *args: object, token: str | None = None) -> None:
        super().__init__(*args)
        self.token = token


class UnroutedUseCaseError(Exception):
    """A permitted use case with no route. A registry/routing mismatch, which
    is a deployment defect rather than a caller error."""


@dataclass(frozen=True)
class Route:
    """The profiles that serve one use case."""

    model_profile: str
    provider_profile: str
    prompt_profile: str

    def validate(self) -> None:
        if not (self.model_profile and self.provider_profile and self.prompt_profile):
            raise ValueError("route: a route names a model, a provider and a prompt profile")


class RoutingTable:
    """Use case to route. Built once at start-up and read-only after."""

    def __init__(self, routes: dict[str, Route]) -> None:
        for use_case, route in routes.items():
            if not use_case:
                raise ValueError("routing: empty use case")
            route.validate()
        self._routes = dict(routes)

    def route(self, use_case: str) -> Route:
        r = self._routes.get(use_case)
        if r is None:
            raise UnroutedUseCaseError(f"use case {use_case!r} is registered and has no route")
        return r


@dataclass(frozen=True)
class Result:
    """The advisory content of one completed call."""

    text: str = ""
    payload: str = ""
    fields: dict[str, str] | None = None
    proposed_code: str = ""
    confidence: str = ""
    # Token counts the provider reported, or None when it reported nothing. A runtime
    # that has no counts leaves both None. The Gateway re-checks them (token_count).
    input_tokens: int | None = None
    output_tokens: int | None = None


# Largest token count taken as real. A provider cannot have consumed more than this in
# one call; anything above is malformed and treated as "provider gave nothing".
MAX_TOKEN_COUNT = 10_000_000


def token_count(value: object) -> int | None:
    """Return *value* if it is a non-negative whole number, else None.

    Booleans, floats, strings, negative numbers and numbers above
    ``MAX_TOKEN_COUNT`` are not counts. Never raises, whatever *value* is.
    """
    if type(value) is not int:  # excludes bool and every int subclass
        return None
    if value < 0 or value > MAX_TOKEN_COUNT:
        return None
    return value


# A JSON integer with more digits than this is not a token count. Python refuses to
# convert a number past 4300 digits (a ValueError), which would fail a whole good reply;
# the hook below turns any long integer into -1 instead (token_count rejects it).
_MAX_JSON_INT_CHARS = 18


def json_int(text: str) -> int:
    """``parse_int`` hook for ``json.loads`` on a provider reply.

    Returns the ordinary int for a number of up to 18 characters and -1 for a longer one,
    so a huge integer anywhere in a reply cannot make parsing fail. ``token_count`` rejects
    -1, so a huge count is read as "the provider gave nothing".
    """
    return int(text) if len(text) <= _MAX_JSON_INT_CHARS else -1


class ModelRuntime(Protocol):
    """Runs one permitted call against the routed model."""

    def run(self, route: Route, call: Call) -> Result: ...


class UnconfiguredRuntime:
    """The runtime for a cell with no approved provider. Refuses everything."""

    def run(self, route: Route, call: Call) -> Result:
        raise RuntimeNotConfiguredError(
            f"no model runtime is configured for {route.provider_profile!r} in this cell"
        )


def check_result(kind: Kind, result: Result) -> None:
    """Refuse a result that does not carry its kind's content."""
    match kind:
        case Kind.SUGGESTION:
            if not result.text:
                raise RuntimeUnavailableError("runtime: a suggestion with no text")
        case Kind.EXTRACTION:
            if not result.fields:
                raise RuntimeUnavailableError("runtime: an extraction with no fields")
        case Kind.CLASSIFICATION_PROPOSAL:
            if not result.proposed_code:
                raise RuntimeUnavailableError("runtime: a proposal with no code")
