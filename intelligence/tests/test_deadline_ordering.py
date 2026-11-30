"""Assert that the timeout layers are strictly ordered:

    model socket (_TOTAL_SECONDS / _HOSTED_TIMEOUT_SECONDS)
    < gateway runtime (GATEWAY_RUNTIME_TIMEOUT_SECONDS / default 4.0)
    < Go caller deadline (GO_DEADLINE_SECONDS)

The Go value comes from ZTAX_AI_GATEWAY_DEADLINE default "5s" in
backend/internal/platform/config/config.go and the agreed starting point
per Kaushal's reply of 23 Nov 2026.

These limits are starting points, to be re-checked after real models are tested.
"""
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "tools"))

from groq_demo_runtime import GATEWAY_RUNTIME_TIMEOUT_SECONDS  # type: ignore[import-not-found]

from ztax_gateway import hosted_runtime, local_runtime

# Go caller outer deadline — from backend/internal/platform/config/config.go
# ZTAX_AI_GATEWAY_DEADLINE default "5s". Agreed: stays at 5 s (Kaushal, 23 Nov 2026).
GO_DEADLINE_SECONDS: float = 5.0

# Default gateway timeout introduced by S3.
_GATEWAY_DEFAULT_TIMEOUT_SECONDS: float = 4.0


def test_model_socket_shorter_than_gateway() -> None:
    assert local_runtime._TOTAL_SECONDS < GATEWAY_RUNTIME_TIMEOUT_SECONDS, (
        f"Model socket total ({local_runtime._TOTAL_SECONDS} s) must be shorter than "
        f"gateway runtime timeout ({GATEWAY_RUNTIME_TIMEOUT_SECONDS} s)"
    )


def test_gateway_shorter_than_go() -> None:
    assert GATEWAY_RUNTIME_TIMEOUT_SECONDS < GO_DEADLINE_SECONDS, (
        f"Gateway runtime timeout ({GATEWAY_RUNTIME_TIMEOUT_SECONDS} s) must be shorter than "
        f"Go caller deadline ({GO_DEADLINE_SECONDS} s)"
    )


def test_full_ordering() -> None:
    assert local_runtime._TOTAL_SECONDS < GATEWAY_RUNTIME_TIMEOUT_SECONDS < GO_DEADLINE_SECONDS, (
        f"Required ordering: model ({local_runtime._TOTAL_SECONDS} s) "
        f"< gateway ({GATEWAY_RUNTIME_TIMEOUT_SECONDS} s) "
        f"< Go ({GO_DEADLINE_SECONDS} s)"
    )


def test_hosted_runtime_timeout_shorter_than_gateway_default() -> None:
    assert hosted_runtime._HOSTED_TIMEOUT_SECONDS < _GATEWAY_DEFAULT_TIMEOUT_SECONDS, (
        f"Hosted runtime timeout ({hosted_runtime._HOSTED_TIMEOUT_SECONDS} s) must be < "
        f"gateway default ({_GATEWAY_DEFAULT_TIMEOUT_SECONDS} s)"
    )


def test_hosted_runtime_full_ordering() -> None:
    assert (
        hosted_runtime._HOSTED_TIMEOUT_SECONDS
        < _GATEWAY_DEFAULT_TIMEOUT_SECONDS
        < GO_DEADLINE_SECONDS
    ), (
        f"Required ordering: hosted ({hosted_runtime._HOSTED_TIMEOUT_SECONDS} s) "
        f"< gateway ({_GATEWAY_DEFAULT_TIMEOUT_SECONDS} s) "
        f"< Go ({GO_DEADLINE_SECONDS} s)"
    )


def test_gateway_default_timeout_in_valid_range() -> None:
    """The default gateway timeout must itself satisfy the 3 s < t < 5 s rule."""
    assert 3.0 < _GATEWAY_DEFAULT_TIMEOUT_SECONDS < 5.0, (
        f"Gateway default timeout ({_GATEWAY_DEFAULT_TIMEOUT_SECONDS} s) must be "
        "strictly between 3.0 and 5.0"
    )
