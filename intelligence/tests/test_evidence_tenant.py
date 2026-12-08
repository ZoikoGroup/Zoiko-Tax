"""The evidence record names the tenant the call came from.

The tenant is read from the governance context the Gateway decoded (a canonical UUID the Go
core sends on every call), so there is no new field on the wire. These tests pin that:

* a completed call and a refused call both leave a record that carries the call's tenant;
* a record with no known tenant is written with an explicit null, never a made-up tenant,
  and the missing tenant never refuses a call;
* many calls in flight at once, from different tenants, never show another call's tenant;
* the tenant id is in that one field of the tenant's own record and nowhere else: not in a
  reply, not in a log line, not in any other field, and never another tenant's id.

The rule was agreed on 8 Dec 2026 (EVIDENCE.md, "Tenant id in the evidence record").

Pure in-process: no network, no key, no container.
"""

from __future__ import annotations

import base64
import hashlib
import json
import logging
import threading
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

import pytest

from ztax_gateway.evidence_file_sink import FileEvidenceSink
from ztax_gateway.evidence_sink import InMemoryEvidenceSink, LoggingEvidenceSink
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.invocation_evidence import InvocationEvidenceBuilder, InvocationOutcome
from ztax_gateway.provenance import AuthorityOutcome, Provenance, RiskTier
from ztax_gateway.runtime import Result, Route, RoutingTable
from ztax_gateway.server import Gateway, GatewayError
from ztax_gateway.wire import Call

_REGION = "eu-west-1"
_UC = "classification-review"
_TENANT = "0190f3a2-1b2c-7d3e-8f40-5a6b7c8d9e0f"
_ROUTE = Route("model:fake@1", "provider:fake", "prompt:classification-review-v1")


def _tenant(n: int) -> str:
    return f"0190f3a2-1b2c-7d3e-8f40-{n:012d}"


class _Runtime:
    def __init__(self, barrier: threading.Barrier | None = None) -> None:
        self._barrier = barrier

    def run(self, route: Route, call: Call) -> Result:
        if self._barrier is not None:
            self._barrier.wait(timeout=10)  # holds every caller until all are in flight
        note = json.loads(call.input).get("note", "")
        return Result(text=f"answer for {note}", confidence="0.9")


def _rig(
    runtime: Any, *, kill: bool = False, sink: Any = None
) -> tuple[Gateway, InMemoryEvidenceSink]:
    registry = UseCaseRegistry()
    registry.register(
        UseCase(
            use_case_id=_UC,
            owner="team-ai",
            description="test use case",
            max_risk_tier=RiskTier.T2,
            max_authority=AuthorityOutcome.A2,
            permitted_regions=frozenset([_REGION]),
            permitted_data_classes=frozenset({"P0", "P1"}),
        )
    )
    memory = InMemoryEvidenceSink()
    gateway = Gateway(
        registry,
        RoutingTable({_UC: _ROUTE}),
        runtime,
        _REGION,
        "0.7.0",
        evidence_sink=sink if sink is not None else memory,
    )
    if kill:
        registry.kill(_UC)
    return gateway, memory


def _input(marker: str) -> bytes:
    return json.dumps({"note": marker}).encode("utf-8")


def _call(tenant: str = _TENANT, marker: str = "x", region: str = _REGION) -> bytes:
    return json.dumps(
        {
            "kind": "SUGGESTION",
            "governance": {
                "tenant_id": tenant,
                "use_case": _UC,
                "authority_outcome": "A1",
                "risk_tier": "T1",
                "region": region,
                "data_classes": ["P1"],
            },
            "subject_ref": "sku:TENANT-001",
            "input_b64": base64.b64encode(_input(marker)).decode("ascii"),
        }
    ).encode("utf-8")


def _provenance(tenant: str | None) -> Provenance:
    return Provenance(
        use_case=_UC,
        model_profile="model:fake@1",
        provider_profile="provider:fake",
        prompt_profile="prompt:classification-review-v1",
        region=_REGION,
        data_class="P1",
        risk_tier=RiskTier.T1,
        authority_outcome=AuthorityOutcome.A1,
        ai_train_version="0.7.0",
        data_classes=("P1",),
        **({} if tenant is None else {"tenant_id": tenant}),
    )


def test_a_completed_call_leaves_a_record_with_the_tenant_of_the_call() -> None:
    gateway, sink = _rig(_Runtime())
    gateway.invoke(_call())
    assert len(sink.records) == 1
    assert sink.records[0].tenant_id == _TENANT
    assert sink.records[0].as_dict()["tenant_id"] == _TENANT


def test_a_refused_call_also_carries_the_tenant() -> None:
    gateway, sink = _rig(_Runtime(), kill=True)
    with pytest.raises(GatewayError):
        gateway.invoke(_call())
    assert len(sink.records) == 1
    assert sink.records[0].invocation_outcome is InvocationOutcome.BLOCK
    assert sink.records[0].tenant_id == _TENANT


def test_a_call_from_another_cells_region_is_refused_and_still_names_its_tenant() -> None:
    gateway, sink = _rig(_Runtime())
    with pytest.raises(GatewayError):
        gateway.invoke(_call(region="us-east-1"))
    assert [r.tenant_id for r in sink.records] == [_TENANT]
    assert sink.records[0].region == _REGION  # the record still names this cell's own region


def test_no_tenant_gives_an_explicit_null_and_is_never_made_up() -> None:
    gateway, _ = _rig(_Runtime())
    builder = InvocationEvidenceBuilder(
        provenance=_provenance(None),
        invocation_outcome=InvocationOutcome.PROPOSE,
        registry=gateway._registry,
    )
    record = builder.build()
    assert record.tenant_id is None
    as_dict = record.as_dict()
    assert "tenant_id" in as_dict and as_dict["tenant_id"] is None


def test_a_provenance_without_a_tenant_does_not_refuse_the_call() -> None:
    gateway, _ = _rig(_Runtime())
    builder = InvocationEvidenceBuilder(
        provenance=_provenance(None),
        invocation_outcome=InvocationOutcome.PROPOSE,
        registry=gateway._registry,
    )
    assert builder.build().ai_invocation_id  # authorised and built: nothing was refused


def test_concurrent_calls_from_different_tenants_never_show_another_calls_tenant() -> None:
    in_flight = 8
    rounds = 4
    barrier = threading.Barrier(in_flight)
    gateway, sink = _rig(_Runtime(barrier))
    expected: dict[str, str] = {}  # input hash -> the tenant that call came from
    calls: list[bytes] = []
    for n in range(in_flight * rounds):
        marker = f"call-{n}"
        expected[hashlib.sha256(_input(marker)).hexdigest()] = _tenant(n % in_flight)
        calls.append(_call(tenant=_tenant(n % in_flight), marker=marker))

    with ThreadPoolExecutor(max_workers=in_flight) as pool:
        for future in [pool.submit(gateway.invoke, data) for data in calls]:
            future.result(timeout=30)

    assert len(sink.records) == in_flight * rounds
    seen = {r.input_hash: r.tenant_id for r in sink.records}
    assert seen == expected
    assert len({r.tenant_id for r in sink.records}) == in_flight


def _without_tenant(fields: dict[str, Any]) -> str:
    return json.dumps({k: v for k, v in fields.items() if k != "tenant_id"}, default=str)


def test_two_tenants_at_once_share_nothing_in_replies_logs_or_the_evidence_file(
    tmp_path: Path, caplog: pytest.LogCaptureFixture
) -> None:
    tenant_a, tenant_b = _tenant(1), _tenant(2)
    in_flight = 8
    barrier = threading.Barrier(in_flight)
    path = tmp_path / "evidence.jsonl"
    gateway, _ = _rig(_Runtime(barrier), sink=FileEvidenceSink(path, base_dir=tmp_path))

    # Four calls for tenant A and four for tenant B, held at the barrier until all eight
    # are in flight, each with its own marker the runtime echoes back.
    jobs = [(tenant_a if n % 2 == 0 else tenant_b, f"MARK-{n}") for n in range(in_flight)]
    with caplog.at_level(logging.DEBUG), ThreadPoolExecutor(max_workers=in_flight) as pool:
        futures = [
            (tenant, marker, pool.submit(gateway.invoke, _call(tenant=tenant, marker=marker)))
            for tenant, marker in jobs
        ]
        replies = [(tenant, marker, f.result(timeout=30)) for tenant, marker, f in futures]

    both = (tenant_a, tenant_b)
    markers = [marker for _, marker in jobs]

    # Replies to the core: the caller's own answer, no tenant id at all, nothing of another call.
    for _owner, marker, reply in replies:
        text = reply.decode("utf-8")
        assert f"answer for {marker}" in text
        assert not any(t in text for t in both)
        assert not any(other in text for other in markers if other != marker)

    # Log lines hold no tenant id and no marker.
    logged = caplog.text
    assert not any(t in logged for t in both)
    assert not any(m in logged for m in markers)

    # The evidence file as a whole: one line per call; each line names only its own tenant,
    # and the id appears in that one field and nowhere else.
    expected = {
        hashlib.sha256(_input(marker)).hexdigest(): tenant for tenant, marker in jobs
    }
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert len(lines) == in_flight
    for fields in lines:
        own = expected[fields["input_hash"]]
        other = tenant_b if own == tenant_a else tenant_a
        assert fields["tenant_id"] == own
        rest = _without_tenant(fields)
        assert not any(t in rest for t in both)
        assert other not in json.dumps(fields)
        assert not any(m in rest for m in markers)


def test_the_logging_evidence_sink_line_names_only_its_own_tenant(
    caplog: pytest.LogCaptureFixture,
) -> None:
    tenant_a, tenant_b = _tenant(1), _tenant(2)
    gateway, _ = _rig(_Runtime(), sink=LoggingEvidenceSink())
    with caplog.at_level(logging.DEBUG):
        gateway.invoke(_call(tenant=tenant_a, marker="MARK-A"))
        gateway.invoke(_call(tenant=tenant_b, marker="MARK-B"))

    evidence = [r for r in caplog.records if r.name == "ztax_gateway.evidence"]
    other = " | ".join(
        r.getMessage() for r in caplog.records if r.name != "ztax_gateway.evidence"
    )
    assert len(evidence) == 2
    pairs = ((evidence[0], tenant_a, tenant_b), (evidence[1], tenant_b, tenant_a))
    for record, own, foreign in pairs:
        fields = json.loads(record.getMessage())
        assert fields["tenant_id"] == own
        assert foreign not in record.getMessage()
        assert not any(t in _without_tenant(fields) for t in (tenant_a, tenant_b))
    # Every other log line holds no tenant id: the evidence line is the one place that does.
    assert not any(t in other for t in (tenant_a, tenant_b))
