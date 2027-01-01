"""Deterministic guard for an AI summary of a page change.

Given the old text, the new text and a summary written about the difference,
:func:`check_change_summary` says whether the summary may be shown to a
reviewer.  It has no model, no network and no clock.  It never rewrites the
summary and never emits an event.

A summary is refused when it:

* is empty, shorter than :data:`MIN_SUMMARY_WORDS` words, or longer than
  :data:`MAX_SUMMARY_CHARS`;
* is about a change that is not there (the two texts are the same);
* contains a number (in digits, or an English number word), month or link that appears in
  neither page;
* gives advice or a legal conclusion ("you should", "legally") in words the pages do not
  use; or
* does not mention what changed: a new figure when there is one, otherwise a changed word
  or currency sign (small words such as "not" and "may" count).

Strict limits (stated plainly)
------------------------------
The guard cannot tell whether a sentence is true.  A real number written
against the wrong thing ("the rate fell from 7% to 6%" when it rose) passes,
because every figure in it is real.  A made-up reason ("because of a new law")
passes if it names the change.  A derived figure ("up by 1 point") is refused,
because 1 is not in either page: this is deliberately strict.  A summary that
says the change in other words than the pages may be refused.  The advice and
number-word checks are lists in English and miss other wording.  A person must
still read the summary next to the old and new text.

The page text is data.  Nothing in it is ever followed as an instruction by
this module, which only reads it.
"""

from __future__ import annotations

import difflib
import re
from dataclasses import dataclass
from decimal import Decimal
from typing import Final

__all__: list[str] = [
    "GUARD_ADVICE",
    "GUARD_DOES_NOT_NAME_THE_CHANGE",
    "GUARD_LINK_NOT_IN_PAGES",
    "GUARD_MONTH_NOT_IN_PAGES",
    "GUARD_NO_CHANGE",
    "GUARD_NUMBER_NOT_IN_PAGES",
    "GUARD_SUMMARY_EMPTY",
    "GUARD_SUMMARY_TOO_LONG",
    "GUARD_SUMMARY_TOO_SHORT",
    "MAX_SUMMARY_CHARS",
    "MIN_SUMMARY_WORDS",
    "TRIAL_LABEL",
    "SummaryCheck",
    "check_change_summary",
]

# ---------------------------------------------------------------------------
# Reason codes.
# ---------------------------------------------------------------------------

GUARD_SUMMARY_EMPTY: Final = "SUMMARY_EMPTY"
GUARD_SUMMARY_TOO_LONG: Final = "SUMMARY_TOO_LONG"
GUARD_SUMMARY_TOO_SHORT: Final = "SUMMARY_TOO_SHORT"
GUARD_NO_CHANGE: Final = "SUMMARY_NO_CHANGE_TO_SUMMARISE"
GUARD_NUMBER_NOT_IN_PAGES: Final = "SUMMARY_NUMBER_NOT_IN_PAGES"
GUARD_MONTH_NOT_IN_PAGES: Final = "SUMMARY_MONTH_NOT_IN_PAGES"
GUARD_LINK_NOT_IN_PAGES: Final = "SUMMARY_LINK_NOT_IN_PAGES"
GUARD_ADVICE: Final = "SUMMARY_GIVES_ADVICE"
GUARD_DOES_NOT_NAME_THE_CHANGE: Final = "SUMMARY_DOES_NOT_NAME_THE_CHANGE"

MAX_SUMMARY_CHARS: Final[int] = 600
MIN_SUMMARY_WORDS: Final[int] = 4

# Every summary shown to a reviewer carries this label.
TRIAL_LABEL: Final = "Trial, not approved. A suggestion for the reviewer, not a decision."

# ---------------------------------------------------------------------------
# Patterns.
# ---------------------------------------------------------------------------

# A number as a person writes it: grouped ("85,000", "2,00,000") or plain
# ("85000", "7.5").  A percent sign is not part of the number.
_NUMBER_RE: Final = re.compile(
    r"(?<!\d)(?<!\d[.,])\d{1,3}(?:,\d{2,3})*,\d{3}(?!\d)(?:\.\d+)?|\d+(?:\.\d+)?"
)
# Words, numbers and currency signs.
_WORD_RE: Final = re.compile(r"[a-z]+|\d[\d,]*(?:\.\d+)?|[$\u00a3\u20ac\u20b9\u00a5]")
_LINK_RE: Final = re.compile(r"(?:https?://|\bwww\.)[^\s)\]>\"']+", re.IGNORECASE)
_LINK_TAIL: Final = ".,;:!?"

# "may" is handled by _MAY_AS_MONTH_RE: it is also an ordinary word.
_MONTHS: Final[frozenset[str]] = frozenset(
    {"january", "february", "march", "april", "june", "july", "august",
     "september", "october", "november", "december"}
)
# A short form is read as the full name, so "Jan" on a page matches "January".
_SHORT_MONTHS: Final[dict[str, str]] = {
    "jan": "january", "feb": "february", "mar": "march", "apr": "april",
    "jun": "june", "jul": "july", "aug": "august", "sep": "september",
    "sept": "september", "oct": "october", "nov": "november", "dec": "december",
}
# "May" is a month after "from", "in", a day and the like, or before a day or year.
_MAY_AS_MONTH_RE: Final = re.compile(
    r"\b(?:[Ff]rom|[Ii]n|[Uu]ntil|[Bb]y|[Ss]ince|[Oo]f|\d{1,2}(?:st|nd|rd|th)?)\s+May\b"
    r"|\bMay,?\s+\d"
)

# English number words.  "one" is left out: it is also an ordinary word.
_NUMBER_WORDS: Final[dict[str, int]] = {
    "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8,
    "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13,
    "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17,
    "eighteen": 18, "nineteen": 19, "twenty": 20, "thirty": 30, "forty": 40,
    "fifty": 50, "sixty": 60, "seventy": 70, "eighty": 80, "ninety": 90,
    "hundred": 100, "thousand": 1000, "million": 1000000, "billion": 1000000000,
}

# Advice and legal conclusions.  A list on purpose: see the limits above.  A phrase
# the pages themselves use is reporting the page, and is allowed.
_ADVICE_RE: Final = re.compile(
    r"\bmust\b|\bshould\b|\bought\s+to\b|\b(?:need|needs|have|has)\s+to\b"
    r"|\b(?:we|i)\s+(?:recommend|advise|suggest)\b"
    r"|\brecommend(?:ed|s|ation)?\b"
    r"|\badvis(?:e|ed|es|able)\b|\bmandatory\b"
    r"|\blegally\b|\billegal\b|\bunlawful\b|\bnon-?compliant\b",
    re.IGNORECASE,
)

# Words that say nothing about what changed.  "not", "may", "only", "will" and
# "shall" are not here: they change what a sentence means.
_FILLER: Final[frozenset[str]] = frozenset(
    {"a", "an", "and", "are", "as", "at", "be", "by", "for", "in", "is", "it",
     "its", "of", "on", "or", "the", "to", "was", "were", "this", "that",
     "with", "from", "have", "into", "been", "than", "them", "they", "their",
     "which", "where", "when", "also", "such", "these", "those", "each", "more",
     "most", "some", "other", "page", "text", "changed", "change", "changes",
     "section", "now", "says", "said"}
)
_NEGATIONS: Final[frozenset[str]] = frozenset({"not", "no", "never"})
# Filler on their own, but the change itself when one is put in place of another
# word: "at least" to "at most", "and" to "or".
_SWAPPABLE: Final[frozenset[str]] = frozenset({"and", "or", "more", "most"})


@dataclass(frozen=True, slots=True)
class SummaryCheck:
    """The outcome of :func:`check_change_summary`.

    ``ok``       -- True only when no check refused the summary.
    ``reasons``  -- the ``GUARD_*`` codes that refused it, in a fixed order.
    ``details``  -- one plain sentence per refusal, for the reviewer or a log.
    """

    ok: bool
    reasons: tuple[str, ...] = ()
    details: tuple[str, ...] = ()


def _numbers(text: str) -> set[Decimal]:
    return {Decimal(m.replace(",", "")) for m in _NUMBER_RE.findall(text)}


def _words(text: str) -> list[str]:
    found = (w.rstrip(",") for w in _WORD_RE.findall(text.lower()))
    return [_SHORT_MONTHS.get(w, w) for w in found]


def _squash(text: str) -> str:
    return " ".join(text.lower().split())


def _links(text: str) -> set[str]:
    return {link.lower().rstrip(_LINK_TAIL) for link in _LINK_RE.findall(text)}


def _names_the_change(summary: str, old_text: str, new_text: str) -> bool:
    """True when *summary* mentions what differs between the two texts.

    A new figure must be given when there is one.  Otherwise a changed word or
    currency sign, or a figure that was removed, is enough.
    """
    before, after = _words(old_text), _words(new_text)
    removed: list[str] = []
    added: list[str] = []
    swapped_in: set[str] = set()
    matcher = difflib.SequenceMatcher(None, before, after, autojunk=False)
    for tag, i1, i2, j1, j2 in matcher.get_opcodes():
        if tag != "equal":
            removed.extend(before[i1:i2])
            added.extend(after[j1:j2])
        if tag == "replace" and i2 - i1 == 1 and j2 - j1 == 1 and after[j1] in _SWAPPABLE:
            swapped_in.add(after[j1])
    given = _numbers(summary)
    new_figures = _numbers(" ".join(added))
    if new_figures:
        return bool(new_figures & given)
    if _numbers(" ".join(removed)) & given:
        return True
    changed = {w for w in removed + added if not w[0].isdigit() and w not in _FILLER}
    changed |= swapped_in
    said = set(_words(summary))
    if changed & _NEGATIONS and said & _NEGATIONS:
        return True
    return bool(changed & said)


def check_change_summary(summary: str, old_text: str, new_text: str) -> SummaryCheck:
    """Say whether *summary* may be shown as a summary of old_text -> new_text."""
    reasons: list[str] = []
    details: list[str] = []

    def refuse(code: str, detail: str) -> None:
        reasons.append(code)
        details.append(detail)

    text = summary.strip()
    if not text:
        return SummaryCheck(
            False, (GUARD_SUMMARY_EMPTY,), ("The summary is empty.",)
        )
    if _squash(old_text) == _squash(new_text):
        return SummaryCheck(
            False,
            (GUARD_NO_CHANGE,),
            ("The old and new text are the same, so there is nothing to summarise.",),
        )
    if len(text) > MAX_SUMMARY_CHARS:
        refuse(
            GUARD_SUMMARY_TOO_LONG,
            f"The summary is {len(text)} characters; the limit is {MAX_SUMMARY_CHARS}.",
        )
    if len(text.split()) < MIN_SUMMARY_WORDS:
        refuse(
            GUARD_SUMMARY_TOO_SHORT,
            f"The summary has fewer than {MIN_SUMMARY_WORDS} words, so it is not a summary.",
        )

    pages = f"{old_text} {new_text}"
    page_numbers = _numbers(pages)
    unknown_numbers = sorted(_numbers(text) - page_numbers)
    if unknown_numbers:
        shown = ", ".join(format(n, "f") for n in unknown_numbers)
        refuse(
            GUARD_NUMBER_NOT_IN_PAGES,
            f"The summary uses a number that is in neither page: {shown}.",
        )

    said = _words(text)
    page_words = set(_words(pages))
    invented_words = sorted(
        {
            w
            for w in said
            if w in _NUMBER_WORDS
            and w not in page_words
            and Decimal(_NUMBER_WORDS[w]) not in page_numbers
        }
    )
    if invented_words and GUARD_NUMBER_NOT_IN_PAGES not in reasons:
        refuse(
            GUARD_NUMBER_NOT_IN_PAGES,
            f"The summary uses a number that is in neither page: {', '.join(invented_words)}.",
        )

    unknown_months = sorted({w for w in said if w in _MONTHS} - page_words)
    if _MAY_AS_MONTH_RE.search(text) and not _MAY_AS_MONTH_RE.search(pages):
        unknown_months.append("may")
    if unknown_months:
        refuse(
            GUARD_MONTH_NOT_IN_PAGES,
            f"The summary names a month that is in neither page: {', '.join(unknown_months)}.",
        )

    if _links(text) - _links(pages):
        refuse(GUARD_LINK_NOT_IN_PAGES, "The summary contains a link that is in neither page.")

    squashed_pages = _squash(pages)
    if any(
        not re.search(rf"\b{re.escape(_squash(m.group()))}\b", squashed_pages)
        for m in _ADVICE_RE.finditer(text)
    ):
        refuse(
            GUARD_ADVICE,
            "The summary gives advice or a legal conclusion. It should only say what changed.",
        )

    if not _names_the_change(text, old_text, new_text):
        refuse(
            GUARD_DOES_NOT_NAME_THE_CHANGE,
            "The summary does not mention anything that actually changed.",
        )

    return SummaryCheck(not reasons, tuple(reasons), tuple(details))
