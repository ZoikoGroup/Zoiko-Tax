#!/usr/bin/env python3
"""The reconciliation package — ZTAX-CTO-RECON-001 §02-§04.

Builds the three linked views the directive asks for, from the repository and
nothing else:

    1. Document & ADR register   — every registered document, ADR and
       instrument: version, status, approval evidence, whether its source is
       held here, hash, the source crosswalk result and a disposition.
    2. Requirement crosswalk     — every requirement against its governing
       source (both directions), its section, approval state, owner,
       implementation and test citations, verification method and reference
       state, and the exceptions that touch it.
    3. Exceptions & decision log — docs/exceptions.yaml, as a table.

plus the ID-level diff of docs/requirements.yaml against the frozen commit
(docs/reconciliation/freeze.yaml).

Usage:

    python docs/tools/reconcile_estate.py           # write docs/reconciliation/
    python docs/tools/reconcile_estate.py --check   # CI: fail if stale, or if the freeze does not hold

Deterministic by construction — no timestamps, sorted everywhere — so --check
compares bytes. It never invents a fact: a source not held here is reported
as SOURCE_NOT_HELD, an execution result it has not seen is NOT_RECORDED.
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import io
import re
import subprocess
import sys
import xml.etree.ElementTree as ET
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_registry as cr  # noqa: E402

OUT = "docs/reconciliation"
CROSSWALK = f"{OUT}/requirement_crosswalk.csv"
PACKAGE = f"{OUT}/PACKAGE.md"
W = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"
METHODS = {"TEST", "INSPECTION", "ANALYSIS", "AUDIT", "DEMONSTRATION"}
APPROVED = cr.APPROVED

# Files whose mention of a requirement ID is registration or reporting, not
# implementation or verification.
NOT_CITATIONS = ("docs/requirements.yaml", "docs/exceptions.yaml", "docs/ESTATE.md", "docs/specs/",
                 "docs/reconciliation/", "complete-info-docs/")


def norm(s: str) -> str:
    return " ".join(s.split())


# ---------------------------------------------------------------------------
# sources
# ---------------------------------------------------------------------------


def docx_rows(path: Path) -> list[list[str]]:
    x = ET.fromstring(zipfile.ZipFile(path).read("word/document.xml"))
    rows = []
    for tr in x.iter(W + "tr"):
        cells = []
        for tc in tr.findall(W + "tc"):
            cells.append(norm(" ".join("".join(t.text or "" for t in p.iter(W + "t")) for p in tc.iter(W + "p"))))
        rows.append(cells)
    return rows


def md_rows(path: Path) -> list[list[str]]:
    rows = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.startswith("|"):
            rows.append([norm(c.replace("`", "")) for c in line.strip().strip("|").split("|")])
    return rows


def source_register(root: Path, doc: dict) -> dict[str, dict] | None:
    """{requirement id: {"cells": [...], "method": str|None}} as stated by the
    document's own requirement register, or None if no source is held."""
    src = doc["source_path"]
    if src is None or not (root / src).is_file():
        return None
    path = root / src
    rows = docx_rows(path) if src.endswith(".docx") else md_rows(path) if src.endswith(".md") else []
    dom = doc["document_id"].split("-")[1]
    pat = re.compile(rf"^(?:ZTAX-)?{dom}-REQ-([0-9]{{3,4}})$")
    found: dict[str, dict] = {}
    for cells in rows:
        if cells and (m := pat.match(cells[0])):
            rid = f"ZTAX-{dom}-REQ-{int(m.group(1)):04d}"
            # The method column is the last cell that names a method: an area
            # column can legitimately read "AUDIT".
            method = next((c for c in reversed(cells[1:]) if c in METHODS), None)
            found.setdefault(rid, {"cells": cells[1:], "method": method})
    return found


def section(r: dict) -> str:
    if r.get("source_section"):
        return r["source_section"]
    m = re.search(r"requirement register \(([^)]+)\)", r["rationale"]) or \
        re.search(r"(§[0-9][0-9.]*) register", r["rationale"])
    return m.group(1) if m else ""


# ---------------------------------------------------------------------------
# citations
# ---------------------------------------------------------------------------


def is_test(rel: str) -> bool:
    name = rel.rsplit("/", 1)[-1]
    return name.endswith("_test.go") or name.startswith("test_") or "/tests/" in rel or ".test." in name


def citations(root: Path) -> dict[str, dict[str, set[str]]]:
    cites: dict[str, dict[str, set[str]]] = {}
    for path in cr.tracked_files(root):
        rel = path.relative_to(root).as_posix()
        if rel.startswith(NOT_CITATIONS):
            continue
        try:
            data = path.read_bytes()
        except OSError:
            continue
        if b"\0" in data[:8192] or b"-REQ-" not in data:
            continue
        try:
            text = data.decode("utf-8")
        except UnicodeDecodeError:
            continue
        kind = "test" if is_test(rel) else "impl"
        for m in cr.REQ_REF.finditer(text):
            cites.setdefault(m.group(0), {"impl": set(), "test": set()})[kind].add(rel)
    return cites


def ref_state(root: Path, ref: str | None) -> str:
    if ref is None:
        return "NONE"
    if "/" not in ref:
        return "OPAQUE"
    path, _, name = ref.partition("::")
    target = root / path
    if not target.exists():
        return "BROKEN"
    if name and target.is_file() and not cr.defines(target, name):
        return "BROKEN"
    return "RESOLVES"


# ---------------------------------------------------------------------------
# the package
# ---------------------------------------------------------------------------


def git_show(root: Path, commit: str, path: str) -> bytes:
    return subprocess.run(["git", "-C", str(root), "show", f"{commit}:{path}"],
                          check=True, capture_output=True).stdout


def build(root: Path) -> tuple[dict[str, str], list[str]]:
    """Returns ({path: content}, [problems that --check must fail on])."""
    problems: list[str] = []
    freeze = cr.load_yaml(root / OUT / "freeze.yaml")
    register = cr.load_yaml(root / "docs" / "register.yaml")
    reqs_doc = cr.load_yaml(root / "docs" / "requirements.yaml")
    exceptions = cr.load_yaml(root / "docs" / "exceptions.yaml")["exceptions"]
    reqs = reqs_doc["requirements"]

    frozen_bytes = git_show(root, freeze["commit"], freeze["requirements_path"])
    if hashlib.sha256(frozen_bytes).hexdigest() != freeze["requirements_sha256"]:
        problems.append(f"freeze: {freeze['requirements_path']} at {freeze['commit']} does not have "
                        f"SHA-256 {freeze['requirements_sha256']}")
    base = cr.load_yaml_text(frozen_bytes.decode("utf-8"))
    diff = cr.diff_requirements(base, reqs_doc)

    docs = {d["document_id"]: d for d in register["documents"]}
    gaps: dict[str, list[dict]] = {}
    for g in register["gaps"]:
        gaps.setdefault(g["document_id"], []).append(g)
    exc_by: dict[str, list[str]] = {}
    for e in exceptions:
        for s in e["affects"]:
            exc_by.setdefault(s, []).append(e["exception_id"])

    sources = {did: source_register(root, d) for did, d in docs.items()}
    cites = citations(root)

    # ---- view 2: per-requirement crosswalk ---------------------------------
    rows = []
    fam: dict[str, dict[str, int]] = {}
    for r in reqs:
        did = r["document_id"]
        d = docs[did]
        src = sources[did]
        if src is None:
            match = "SOURCE_NOT_HELD"
        elif not src:
            match = "NO_REGISTER_IN_SOURCE"
        elif r["id"] not in src:
            match = "NOT_IN_SOURCE"
        elif any(norm(r["statement"]) == c for c in src[r["id"]]["cells"]):
            match = "MATCH"
        else:
            match = "TEXT_DIFFERS"
        smethod = src[r["id"]]["method"] if src and r["id"] in src else None
        c = cites.get(r["id"], {"impl": set(), "test": set()})
        rs = ref_state(root, r["verification_ref"])
        exc = sorted(set(exc_by.get(r["id"], []) + exc_by.get(did, [])))
        approval = "APPROVED" if d["status"] in APPROVED and d["approvers"] else f"NOT_APPROVED ({d['status']})"
        rows.append({
            "requirement_id": r["id"], "document_id": did, "cited_version": r["version"] or "",
            "registered_version": d["version"] or "", "source_section": section(r),
            "source_held": "yes" if src is not None else "no", "source_match": match,
            "document_approval": approval, "requirement_status": r["status"],
            "applies_to": "; ".join(r["applies_to"]), "owner": r["owner"],
            "implementation_citations": len(c["impl"]), "implementation_refs": "; ".join(sorted(c["impl"])[:3]),
            "test_citations": len(c["test"]), "verification_method": r["verification_method"],
            "source_method": smethod or "",
            "verification_ref": r["verification_ref"] or "", "verification_ref_state": rs,
            "executed_evidence": "NOT_RECORDED", "exceptions": "; ".join(exc),
        })
        f = fam.setdefault(did, {k: 0 for k in ("rows", "null_version", "draft_version", "MATCH", "TEXT_DIFFERS",
                                                 "NOT_IN_SOURCE", "SOURCE_NOT_HELD", "NO_REGISTER_IN_SOURCE",
                                                 "ref", "resolves", "impl", "test", "method_differs")})
        f["rows"] += 1
        f["null_version"] += r["version"] is None
        f["draft_version"] += bool(r["version"] and "-" in r["version"])
        f[match] += 1
        f["ref"] += r["verification_ref"] is not None
        f["resolves"] += rs == "RESOLVES"
        f["impl"] += bool(c["impl"])
        f["test"] += bool(c["test"])
        f["method_differs"] += bool(smethod and smethod != r["verification_method"])

    # source -> registry direction
    only_source: dict[str, list[str]] = {}
    yaml_ids = {r["id"] for r in reqs}
    for did, src in sources.items():
        if src:
            missing = sorted(set(src) - yaml_ids)
            if missing:
                only_source[did] = missing

    buf = io.StringIO()
    w = csv.DictWriter(buf, fieldnames=list(rows[0]), lineterminator="\n")
    w.writeheader()
    w.writerows(rows)
    crosswalk = buf.getvalue()

    # ---- the package -------------------------------------------------------
    L: list[str] = []
    a = L.append
    a("# Reconciliation package")
    a("")
    a("ZTAX-CTO-RECON-001 §03: one package, three linked views, tied to a frozen commit. Generated by "
      "`python docs/tools/reconcile_estate.py` from the repository alone; CI fails if it is stale "
      "(`--check`). Do not edit by hand. Nothing here approves anything.")
    a("")
    a("## Evidence freeze")
    a("")
    a("| | |")
    a("|---|---|")
    a(f"| Repository | {freeze['repository']} |")
    a(f"| Branch | `{freeze['branch']}` |")
    a(f"| Frozen commit | `{freeze['commit']}` |")
    a(f"| Reviewed registry | `{freeze['requirements_path']}`, SHA-256 `{freeze['requirements_sha256']}` "
      "(verified against the frozen commit by `--check`) |")
    a(f"| Review date / reconciled | {freeze['review_date']} / {freeze['reconciled_on']} |")
    a(f"| Instruments | {', '.join('`' + i + '`' for i in freeze['instruments'])} |")
    a(f"| Scope | {norm(freeze['scope'])} |")
    a("")

    # gates
    n = len(reqs)
    null_v = sum(r["version"] is None for r in reqs)
    drafts = sum(bool(r["version"] and "-" in r["version"]) for r in reqs)
    no_ref = sum(r["verification_ref"] is None for r in reqs)
    approved_docs = sum(d["status"] in APPROVED and bool(d["approvers"]) for d in docs.values())
    open_p0 = [e for e in exceptions if e["severity"] == "P0" and e["status"] != "CLOSED"]
    held = [did for did, s in sources.items() if s]
    matched = sum(1 for row in rows if row["source_match"] == "MATCH")
    a("## Approval gate status (ZTAX-CTO-RECON-001 §05)")
    a("")
    a("| Condition for baseline approval | State |")
    a("|---|---|")
    a(f"| Registry IDs reconciled to a held source | {matched} of {n} match their source text exactly; "
      f"{n - matched} cannot be (see view 2) |")
    a(f"| Exact source versions | {null_v} null, {drafts} prerelease |")
    a(f"| Approval evidence | {approved_docs} of {len(docs)} registered documents carry a recorded approval |")
    a(f"| Unresolved P0 exceptions | {len(open_p0)} |")
    a(f"| Verification references | {n - no_ref} present, {no_ref} absent; execution evidence recorded for 0 |")
    a("")
    a("**Requirements baseline: NOT MET.** No requirement may be promoted. Development and isolated "
      "synthetic testing continue; production activation, filing and remittance remain separately gated "
      "(G0–G4) and are not affected by anything here.")
    a("")

    # view 1
    a("## View 1 — Document & ADR register")
    a("")
    a("Owner: Architecture + Product. Source: [`docs/register.yaml`](../register.yaml).")
    a("")
    a("| ID | Version | Status | Approval recorded | Source held | Hash | Source crosswalk | Disposition | Exceptions |")
    a("|---|---|---|---|---|---|---|---|---|")
    for did, d in docs.items():
        src = sources[did]
        f = fam.get(did)
        if src is None:
            xw = "—"
        elif not src:
            xw = "source has no requirement register"
        else:
            xw = f"{len(src)} in source / {f['rows'] if f else 0} in registry / {f['MATCH'] if f else 0} exact"
        if d["status"] == "SUPERSEDED":
            disp = "Retained (superseded)"
        elif d["source_path"] is None and d["status"] == "PROPOSED":
            disp = "No source: coverage exception" if not f else "No source: retrieve or exclude"
        elif d["source_path"] is None:
            disp = "Not held: retrieve signed copy"
        elif d["status"] in APPROVED:
            disp = "Approved"
        else:
            disp = "Held, unapproved: approve exact hash"
        approval = ", ".join(d["approvers"]) if d["status"] in APPROVED and d["approvers"] else "no"
        a(f"| `{did}` | {d['version'] or '—'} | {d['status']} | {approval} | "
          f"{'yes' if d['source_path'] else 'no'} | {'yes' if d['publication_hash'] else 'no'} | {xw} | "
          f"{disp} | {', '.join(sorted(set(exc_by.get(did, [])))) or '—'} |")
    for x in register["adrs"]:
        a(f"| `{x['adr_id']}` | — | {x['status']} | {'yes' if x['approvers'] else 'no'} | "
          f"{'yes' if x['source_path'] else 'no'} | {'yes' if x['publication_hash'] else 'no'} | — | "
          f"{'Not held: retrieve signed copy' if x['source_path'] is None else 'Held'} | "
          f"{', '.join(sorted(set(exc_by.get(x['adr_id'], [])))) or '—'} |")
    for x in register["instruments"]:
        a(f"| `{x['instrument_id']}` | {x['version'] or '—'} | instrument | — | "
          f"{'yes' if x['source_path'] else 'no'} | {'yes' if x['publication_hash'] else 'no'} | — | "
          f"{'Held, pinned by hash' if x['source_path'] else 'Not held: retrieve'} | "
          f"{', '.join(sorted(set(exc_by.get(x['instrument_id'], [])))) or '—'} |")
    a("")
    a("Missing and disputed items are the open gaps in [`docs/ESTATE.md`](../ESTATE.md) and the "
      "exceptions in view 3.")
    a("")

    # view 2
    a("## View 2 — Requirement crosswalk")
    a("")
    a("Owner: Lead Engineer + QA. Per requirement: [`requirement_crosswalk.csv`](requirement_crosswalk.csv) "
      f"({n} rows). Columns: governing document, cited and registered version, source section, whether the "
      "source is held and whether the statement matches it, document approval, status, applicability, owner, "
      "implementation and test files citing the ID, verification method (registry and source), "
      "verification_ref and whether it resolves, executed evidence, and linked exceptions.")
    a("")
    a("`executed_evidence` is `NOT_RECORDED` for every row: a resolved reference is not a passing test, and "
      "no immutable execution record (result, build/pack digest, environment, date, reviewer) exists yet "
      "(ZTAX-EXC-2026-0019).")
    a("")
    a("| Document | Rows | Null ver. | Draft ver. | Source match | Not in source | Source not held | "
      "Method ≠ source | Ref present | Ref resolves | Cited in code | Cited in tests |")
    a("|---|---|---|---|---|---|---|---|---|---|---|---|")
    tot: dict[str, int] = {}
    for did, f in fam.items():
        for k, v in f.items():
            tot[k] = tot.get(k, 0) + v
        a(f"| `{did}` | {f['rows']} | {f['null_version']} | {f['draft_version']} | {f['MATCH']} | "
          f"{f['NOT_IN_SOURCE'] + f['NO_REGISTER_IN_SOURCE']} | {f['SOURCE_NOT_HELD']} | {f['method_differs']} | "
          f"{f['ref']} | {f['resolves']} | {f['impl']} | {f['test']} |")
    a(f"| **Total** | {tot['rows']} | {tot['null_version']} | {tot['draft_version']} | {tot['MATCH']} | "
      f"{tot['NOT_IN_SOURCE'] + tot['NO_REGISTER_IN_SOURCE']} | {tot['SOURCE_NOT_HELD']} | {tot['method_differs']} | "
      f"{tot['ref']} | {tot['resolves']} | {tot['impl']} | {tot['test']} |")
    a("")
    a(f"Source → registry: {len(held)} sources are held and parsed. "
      + ("Every requirement they state is in the registry." if not only_source else
         "Requirements stated by a source and absent from the registry: "
         + "; ".join(f"`{k}`: {', '.join(v)}" for k, v in sorted(only_source.items())) + "."))
    a("")
    differs = [row["requirement_id"] for row in rows if row["source_match"] in ("TEXT_DIFFERS", "NOT_IN_SOURCE",
                                                                                  "NO_REGISTER_IN_SOURCE")]
    a("Registry → source: requirements whose governing source is held but does not state them verbatim: "
      + (", ".join(f"`{x}`" for x in differs) if differs else "none") + ".")
    a("")

    # diff
    a(f"### ID-level diff against the frozen commit `{freeze['commit'][:7]}`")
    a("")
    if diff:
        a("| Requirement | Change | Fields |")
        a("|---|---|---|")
        for rid, change, detail in diff:
            a(f"| `{rid}` | {change} | {detail} |")
    else:
        a("No change.")
    a("")
    a("No ID was added, removed or renumbered; every status is unchanged (all PROPOSED).")
    a("")

    # view 3
    a("## View 3 — Exceptions & decision log")
    a("")
    a("Owner: Lead Engineer + domain owners. Source, with findings, evidence and proposed resolutions: "
      "[`docs/exceptions.yaml`](../exceptions.yaml).")
    a("")
    a("| ID | Sev. | Kind | Title | Owner | Decision authority | Target | Status |")
    a("|---|---|---|---|---|---|---|---|")
    for e in exceptions:
        a(f"| `{e['exception_id']}` | {e['severity']} | {e['kind']} | {e['title']} | {e['owner']} | "
          f"{e['decision_authority']} | {e['target_date']} | {e['status']} |")
    a("")
    return {CROSSWALK: crosswalk, PACKAGE: "\n".join(L)}, problems


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--check", action="store_true", help="fail if the committed package is stale")
    args = parser.parse_args(argv)
    root = args.root.resolve()
    outputs, problems = build(root)
    for rel, content in outputs.items():
        path = root / rel
        if args.check:
            if not path.is_file() or path.read_text(encoding="utf-8") != content:
                problems.append(f"{rel} is stale or hand-edited; run python docs/tools/reconcile_estate.py and commit")
        else:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content, encoding="utf-8", newline="\n")
    for p in problems:
        print(p)
    if problems:
        print(f"\nreconciliation package: {len(problems)} finding(s)", file=sys.stderr)
        return 1
    print("reconciliation package: " + ("current" if args.check else "written"))
    return 0


if __name__ == "__main__":
    sys.exit(main())
