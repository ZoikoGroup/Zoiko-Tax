"""Change review demo: compare two versions of a page, get candidates, review one.

DEMO ONLY.  Made-up pages and a made-up state.  No network, no model, no tax
rule is read or changed.  Not approved for production.

The demo has three steps, and nothing else:

  1. COMPARE   Two versions of one made-up page go through the change engine.
               Each difference becomes a candidate with a change type.
  2. CANDIDATE One candidate is shown in full: its type, its confidence, and
               the before and after evidence it carries.
  3. REVIEW    The candidate goes to the human review queue.  A reviewer
               decides.  Approving does not publish or change any rule.

The reviewer here is a scripted stand-in, so the demo runs the same way every
time.  In the product a person makes this decision.  The confidence number is
a fixed placeholder and is not calibrated.

Usage::

    python tools/change_review_demo.py
    python tools/change_review_demo.py --decision reject
    python tools/change_review_demo.py --decision escalate

Exit code is 0 when the demo ran to the end, else 1.
"""

from __future__ import annotations

import argparse
import sys
from collections.abc import Sequence
from datetime import UTC, datetime
from typing import Final

from ztax_gateway.change_intelligence import (
    ChangeCandidate,
    ChangeIntelligenceEngine,
    CorpusEntry,
)
from ztax_gateway.citation import Citation, SourceChunk, combine
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.human_review import (
    ReviewerProfile,
    ReviewOutcome,
    ReviewQueue,
)
from ztax_gateway.provenance import AuthorityOutcome, Provenance, RiskTier

_USE_CASE_ID: Final[str] = "change-intel"
_REGION: Final[str] = "eu-west-1"
_DOCUMENT_ID: Final[str] = "example-state-telecom-guide"

# Made-up page text.  Section id -> (before, after).  None means "not there".
_PAGE: Final[dict[str, tuple[str | None, str | None]]] = {
    "rates": (
        "Telecom services tax rate: 6%.",
        "Telecom services tax rate: 7%.",
    ),
    "start-date": (
        "This section applies from 1 January 2027.",
        "This section applies from 1 March 2027.",
    ),
    "registration": (
        "Registration threshold: USD 85,000.",
        "Registration threshold: USD 90,000.",
    ),
    "guide-wording": (
        "Corporate filing guide: submit the form online.",
        "Corporate filing guide: submit the form by post.",
    ),
    "contact": (
        "Questions: use the help desk form.",
        "Questions: use the help desk form.",
    ),
    "paper-filing": (
        "Paper filing instructions (retired).",
        None,
    ),
    "e-filing": (
        None,
        "New e-filing portal opens for telecom providers.",
    ),
}

_DECISIONS: Final[dict[str, tuple[ReviewOutcome, str]]] = {
    "approve": (
        ReviewOutcome.APPROVE,
        "Made-up source confirms the new rate. Scripted demo reviewer.",
    ),
    "reject": (
        ReviewOutcome.REJECT,
        "Made-up source does not support the new rate. Scripted demo reviewer.",
    ),
    "escalate": (
        ReviewOutcome.ESCALATE,
        "Needs a more senior reviewer. Scripted demo reviewer.",
    ),
}


def _citation(section_id: str, text: str) -> Citation:
    raw = text.encode()
    chunk = SourceChunk(
        source_id=f"{_DOCUMENT_ID}/{section_id}",
        content=raw,
        byte_start=0,
        byte_end=len(raw),
    )
    return combine([chunk])


def _corpus(side: int) -> list[CorpusEntry]:
    entries: list[CorpusEntry] = []
    for section_id, versions in _PAGE.items():
        text = versions[side]
        if text is not None:
            entries.append(
                CorpusEntry(
                    document_id=_DOCUMENT_ID,
                    section_id=section_id,
                    content=text,
                    citation=_citation(section_id, text),
                )
            )
    return entries


def _heading(title: str) -> str:
    return f"\n{title}\n{'-' * len(title)}"


def _what_changed(candidate: ChangeCandidate) -> str:
    before, after = candidate.source_snapshot_before, candidate.source_snapshot_after
    if before is None:
        return "new section"
    if after is None:
        return "section removed"
    return "text changed"


def run(decision: str) -> list[str]:
    """Run the three steps and return the lines printed."""
    lines: list[str] = []

    def emit(text: str = "") -> None:
        lines.append(text)
        print(text)

    registry = UseCaseRegistry(
        [
            UseCase(
                use_case_id=_USE_CASE_ID,
                owner="lane-l",
                description="Change review demo",
                max_risk_tier=RiskTier.T2,
                max_authority=AuthorityOutcome.A2,
                permitted_regions=frozenset({_REGION}),
                permitted_data_classes=frozenset({"INTERNAL"}),
            )
        ]
    )
    provenance = Provenance(
        use_case=_USE_CASE_ID,
        model_profile="model:change-intel@demo",
        provider_profile="provider:none",
        prompt_profile="prompt:change@demo",
        region=_REGION,
        data_class="INTERNAL",
        risk_tier=RiskTier.T1,
        authority_outcome=AuthorityOutcome.A1,
        ai_train_version="0.0.0-demo",
    )
    engine = ChangeIntelligenceEngine(min_confidence=0.0)

    emit("CHANGE REVIEW DEMO")
    emit("Made-up pages. No network, no model. Trial, not approved.")

    # ---- Step 1: compare ------------------------------------------------
    emit(_heading("Step 1 of 3: COMPARE two versions of one page"))
    candidates = engine.extract_changes(_corpus(0), _corpus(1), provenance, registry)
    unchanged = [
        name for name, (before, after) in _PAGE.items() if before == after
    ]
    for candidate in candidates:
        emit(
            f"  {candidate.target_rule_or_section:<14} "
            f"{candidate.change_type.value:<15} {_what_changed(candidate)}"
        )
    for name in unchanged:
        emit(f"  {name:<14} {'(no candidate)':<15} no change")
    emit(
        f"  {len(candidates)} candidates from {len(_PAGE)} sections. "
        "OTHER also means unknown: the engine does not guess."
    )
    emit(
        "  Note: 'guide-wording' contains the word 'Corporate'. It is OTHER, "
        "not a rate change."
    )

    # ---- Step 2: candidate ----------------------------------------------
    emit(_heading("Step 2 of 3: one CANDIDATE in full"))
    chosen = next(c for c in candidates if c.target_rule_or_section == "rates")
    assert chosen.source_snapshot_before is not None
    assert chosen.source_snapshot_after is not None
    emit(f"  candidate id : {chosen.candidate_id}")
    emit(f"  section      : {chosen.target_rule_or_section}")
    emit(f"  change type  : {chosen.change_type.value}")
    emit(f"  confidence   : {chosen.confidence_score:.2f} (placeholder, not calibrated)")
    emit(f"  before       : {chosen.source_snapshot_before.citation_id}")
    emit(f"  after        : {chosen.source_snapshot_after.citation_id}")
    for diff_line in chosen.proposed_diff.splitlines():
        emit(f"  | {diff_line}" if diff_line else "  |")

    # ---- Step 3: human review -------------------------------------------
    emit(_heading("Step 3 of 3: HUMAN REVIEW"))
    queue = ReviewQueue()
    item = engine.to_review_item(chosen, queue, registry)
    emit(f"  sent to the review queue. Status: {queue.status(item.review_item_id).value}")
    emit(f"  summary: {' '.join(item.summary.split())}")
    outcome, rationale = _DECISIONS[decision]
    reviewer = ReviewerProfile(
        reviewer_id="reviewer:demo-scripted",
        max_authority=AuthorityOutcome.A2,
        permitted_regions=frozenset({_REGION}),
        permitted_jurisdictions=frozenset({"EXAMPLE-STATE"}),
        qualified_since=datetime(2026, 1, 1, tzinfo=UTC),
    )
    made = queue.decide(
        review_item_id=item.review_item_id,
        reviewer_profile=reviewer,
        outcome=outcome,
        rationale=rationale,
    )
    emit(f"  reviewer     : {made.reviewer_id} (a stand-in for a person)")
    emit(f"  decision     : {made.outcome.value}")
    emit(f"  reason       : {made.rationale}")
    emit(f"  status now   : {queue.status(item.review_item_id).value}")

    emit(_heading("What this shows"))
    emit("  The engine finds and labels changes. A person decides.")
    emit("  No tax rule was changed. Approving a candidate does not publish it.")
    return lines


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Change review demo (made-up data).")
    parser.add_argument(
        "--decision",
        choices=sorted(_DECISIONS),
        default="approve",
        help="what the scripted reviewer decides (default: approve)",
    )
    args = parser.parse_args(argv)
    run(args.decision)
    return 0


if __name__ == "__main__":
    sys.exit(main())
