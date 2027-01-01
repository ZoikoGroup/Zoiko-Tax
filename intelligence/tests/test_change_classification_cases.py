"""Synthetic before/after cases for the change-type classifier.

All text here is made up. No real tax page, rate or authority is used.

Each case is a single section whose content changes from ``before`` to
``after``, and the label the classifier should give it. "Unknown" is the
label OTHER: the classifier does not guess.

The first group are plain changes. The second group are cases the classifier
used to get wrong, because it matched keywords inside longer words
("corporate" holds "rate", "limited" holds "limit") or let a rate word hide a
date-only change. They are kept so the mistakes cannot come back.

This file adds tests only. It changes no source file and no other test.
"""

from __future__ import annotations

import pytest

from ztax_gateway.change_intelligence import (
    ChangeCandidate,
    ChangeCandidateError,
    ChangeIntelligenceEngine,
    ChangeType,
    CorpusEntry,
)
from ztax_gateway.citation import Citation, SourceChunk, combine
from ztax_gateway.governance import UseCase, UseCaseRegistry
from ztax_gateway.provenance import AuthorityOutcome, Provenance, RiskTier

_USE_CASE = UseCase(
    use_case_id="change-intel",
    owner="lane-l",
    description="Change classification cases",
    max_risk_tier=RiskTier.T2,
    max_authority=AuthorityOutcome.A2,
    permitted_regions=frozenset({"eu-west-1"}),
    permitted_data_classes=frozenset({"INTERNAL"}),
)

_PROVENANCE = Provenance(
    use_case="change-intel",
    model_profile="model:change-intel@2026.09",
    provider_profile="provider:eu-hosted",
    prompt_profile="prompt:change@1",
    region="eu-west-1",
    data_class="INTERNAL",
    risk_tier=RiskTier.T1,
    authority_outcome=AuthorityOutcome.A1,
    ai_train_version="0.5.0",
)


def _citation(source_id: str, content: str) -> Citation:
    raw = content.encode()
    chunk = SourceChunk(
        source_id=source_id, content=raw, byte_start=0, byte_end=len(raw)
    )
    return combine([chunk])


def _entry(content: str, section_id: str = "s1", document_id: str = "doc-1") -> CorpusEntry:
    return CorpusEntry(
        document_id=document_id,
        section_id=section_id,
        content=content,
        citation=_citation(document_id, content),
    )


def _extract(
    prior: list[CorpusEntry], incoming: list[CorpusEntry]
) -> tuple[ChangeCandidate, ...]:
    engine = ChangeIntelligenceEngine(min_confidence=0.0)
    return engine.extract_changes(
        prior, incoming, _PROVENANCE, UseCaseRegistry([_USE_CASE])
    )


def _label(before: str, after: str) -> ChangeType:
    found = _extract([_entry(before)], [_entry(after)])
    assert len(found) == 1
    return found[0].change_type


# (before, after, expected label)
_PLAIN_CHANGES = [
    pytest.param(
        "VAT standard rate: 20%",
        "VAT standard rate: 23%",
        ChangeType.RATE,
        id="rate-change",
    ),
    pytest.param(
        "Standard rates: 20%",
        "Standard rates: 23%",
        ChangeType.RATE,
        id="rate-plural",
    ),
    pytest.param(
        "Registration threshold: EUR 85,000",
        "Registration threshold: EUR 90,000",
        ChangeType.THRESHOLD,
        id="threshold-change",
    ),
    pytest.param(
        "Reporting thresholds: EUR 10,000",
        "Reporting thresholds: EUR 12,000",
        ChangeType.THRESHOLD,
        id="threshold-plural",
    ),
    pytest.param(
        "Reporting threshold: 2000",
        "Reporting threshold: 2050",
        ChangeType.THRESHOLD,
        id="threshold-that-looks-like-a-year",
    ),
    pytest.param(
        "This section applies from 1 January 2026.",
        "This section applies from 1 July 2026.",
        ChangeType.EFFECTIVE_DATE,
        id="date-only-change",
    ),
    pytest.param(
        "Keep your records for five years.",
        "Keep your records for seven years.",
        ChangeType.OTHER,
        id="no-keyword-is-other",
    ),
    pytest.param(
        "You may apply for a refund.",
        "You must apply for a refund.",
        ChangeType.OTHER,
        id="may-is-a-word-not-a-month",
    ),
]

_USED_TO_BE_WRONG = [
    pytest.param(
        "Corporate filing guide: submit the form online.",
        "Corporate filing guide: submit the form by post.",
        ChangeType.OTHER,
        id="corporate-is-not-a-rate",
    ),
    pytest.param(
        "Limited liability companies must keep records.",
        "Limited liability companies must keep records for six years.",
        ChangeType.OTHER,
        id="limited-is-not-a-threshold",
    ),
    pytest.param(
        "Time limitation for claims is three years.",
        "Time limitation for claims is four years.",
        ChangeType.OTHER,
        id="limitation-is-not-a-threshold",
    ),
    pytest.param(
        "Keep the invoices separate from other papers.",
        "Keep the invoices in a separate file.",
        ChangeType.OTHER,
        id="separate-is-not-a-rate",
    ),
    pytest.param(
        "Private use of company cars is reported yearly.",
        "Private use of company cars is reported quarterly.",
        ChangeType.OTHER,
        id="private-is-not-a-rate",
    ),
    pytest.param(
        "The standard rate of 20% applies from 1 January 2026.",
        "The standard rate of 20% applies from 1 July 2026.",
        ChangeType.EFFECTIVE_DATE,
        id="date-change-beside-rate-text",
    ),
    pytest.param(
        "Registration opens in 2026.",
        "Registration opens in 2027.",
        ChangeType.EFFECTIVE_DATE,
        id="year-only-change",
    ),
]


@pytest.mark.parametrize(("before", "after", "expected"), _PLAIN_CHANGES)
def test_plain_changes_get_the_right_label(
    before: str, after: str, expected: ChangeType
) -> None:
    assert _label(before, after) == expected


@pytest.mark.parametrize(("before", "after", "expected"), _USED_TO_BE_WRONG)
def test_cases_the_classifier_used_to_get_wrong(
    before: str, after: str, expected: ChangeType
) -> None:
    assert _label(before, after) == expected


# ---------------------------------------------------------------------------
# Whole-section changes
# ---------------------------------------------------------------------------


def test_identical_pages_give_no_candidates() -> None:
    page = [_entry("VAT standard rate: 20%")]
    assert _extract(page, page) == ()


def test_removed_section_is_other_with_no_after_state() -> None:
    found = _extract([_entry("Old rule text.")], [])
    assert len(found) == 1
    assert found[0].change_type == ChangeType.OTHER
    assert found[0].source_snapshot_after is None
    assert found[0].source_snapshot_before is not None


def test_added_section_is_other_with_no_before_state() -> None:
    found = _extract([], [_entry("New rule text.")])
    assert len(found) == 1
    assert found[0].change_type == ChangeType.OTHER
    assert found[0].source_snapshot_before is None
    assert found[0].source_snapshot_after is not None


def test_there_are_exactly_eight_change_types() -> None:
    # "unknown" is expressed as OTHER, not as a ninth type.
    assert len(ChangeType) == 8
    assert ChangeType.OTHER in ChangeType


def test_duplicate_section_key_is_refused_in_the_prior_corpus() -> None:
    twice = [_entry("First text."), _entry("Second text.")]
    with pytest.raises(ChangeCandidateError, match="prior"):
        _extract(twice, [_entry("Changed text.")])


def test_duplicate_section_key_is_refused_in_the_incoming_corpus() -> None:
    twice = [_entry("First text."), _entry("Second text.")]
    with pytest.raises(ChangeCandidateError, match="incoming"):
        _extract([_entry("Changed text.")], twice)


def test_same_section_in_different_documents_is_not_a_duplicate() -> None:
    both = [_entry("Text.", document_id="doc-1"), _entry("Text.", document_id="doc-2")]
    assert _extract(both, both) == ()
