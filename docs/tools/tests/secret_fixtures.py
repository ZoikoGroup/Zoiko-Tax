"""Negative fixtures for the secret scanners (ZTAX-SEC-REQ-0136, ZTAX-EXC-2026-0016).

The four files below were once exempted whole -- by path in .gitleaks.toml and
by name in check_secrets_manifest.py -- so a real credential added to any of
them passed both scanners. Each fixture is a copy of one of those files with a
real-shaped secret injected, and both scanners must flag every one.

The secrets are generated at run time and never written to the repository, so
neither this file nor the tests carry a credential-shaped literal and neither
needs an allowlist entry of its own.

Used two ways:
  - imported by test_check_secrets_manifest.py (check_secrets_manifest.py);
  - run as a script with a gitleaks binary, which checks .gitleaks.toml the
    same way (CI's secrets job does this):

        python docs/tools/tests/secret_fixtures.py --gitleaks path/to/gitleaks
"""

from __future__ import annotations

import argparse
import json
import math
import os
import re
import secrets
import string
import subprocess
import sys
import tempfile
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[3]

# Exempted whole before ZTAX-EXC-2026-0016. Nothing may exempt them again.
FORMERLY_SANCTIONED = (
    "docker-compose.yml",
    ".env.example",
    "backend/.env.local.example",
    ".github/workflows/CI.yml",
)

# Injection kinds both scanners must catch.
GITLEAKS_KINDS = ("aws", "token", "password")
# Kinds only check_secrets_manifest.py is expected to catch: a token under a
# name that says nothing, and a connection string with a literal password.
# gitleaks keys its generic rule on secret-sounding names and has no
# connection-string rule in its default set.
MANIFEST_ONLY_KINDS = ("opaque", "uri")
ALL_KINDS = GITLEAKS_KINDS + MANIFEST_ONLY_KINDS

_AWS_ALPHABET = string.ascii_uppercase + "234567"
_ASSIGNMENT = re.compile(r"^([ 	]*-?[ 	]*)([A-Z][A-Z0-9_]*)([ 	]*[:=][ 	]*)(.*)$")

# Fixture secrets are random, but drawn so that gitleaks cannot miss one by
# chance; see _random_credential. Its rules also carry entropy floors (3.0 for
# AWS key ids, 3.5 for the generic rule) that a short random string now and
# then falls under. A real credential that unlucky would be missed by gitleaks
# too; check_secrets_manifest.py has no such floor for an assignment to a
# secret-named variable or for an AWS key id.
_MIN_FIXTURE_ENTROPY = 3.8


def _entropy(val: str) -> float:
    n = len(val)
    return -sum(val.count(c) / n * math.log2(val.count(c) / n) for c in set(val))


def fake_aws_access_key_id() -> str:
    """AKIA plus 16 random characters: the shape of a long-term AWS key id."""
    while True:
        out = "AKIA" + "".join(secrets.choice(_AWS_ALPHABET) for _ in range(16))
        if _entropy(out) >= _MIN_FIXTURE_ENTROPY:
            return out


def _random_credential(length: int) -> str:
    """Random characters from the base64 alphabet, mixed-case letters
    alternating with digits.

    The pattern is there for gitleaks, not for check_secrets_manifest.py:
    gitleaks' generic rule drops a candidate that contains any of ~1,400
    stopwords (English words, and also strings such as "md5"), and cuts a
    candidate at '+' or '/'. Measured against v8.28.0, about 1 in 60 plain
    random 40-character alphanumeric tokens slips past it that way. With no
    two letters in a row no stopword can occur, so the fixture check is
    deterministic; the value is still a random, high-entropy token. That gap
    is gitleaks', and check_secrets_manifest.py does not share it.
    """
    letters = string.ascii_letters
    while True:
        out = "".join(
            secrets.choice(string.digits) if i % 2 == 1 else secrets.choice(letters)
            for i in range(length)
        )
        if (any(c.isupper() for c in out) and any(c.islower() for c in out)
                and _entropy(out) >= _MIN_FIXTURE_ENTROPY):
            return out


def fake_token() -> str:
    """A random 40-character base64 token."""
    return _random_credential(40)


def fake_password() -> str:
    """A random 24-character password."""
    return _random_credential(24)


def _first_assignment(lines: list[str]) -> int:
    for idx, line in enumerate(lines):
        if line.lstrip().startswith("#"):
            continue
        if _ASSIGNMENT.match(line):
            return idx
    raise ValueError("no KEY=value or KEY: value line to inject beside")


def inject(content: str, kind: str, secret: str | None = None) -> tuple[str, int, str]:
    """Insert one real-shaped secret as a new line directly after the file's
    first assignment, in that line's own indentation and separator, so the
    copy stays well-formed (a compose environment entry, a workflow env
    entry, a dotenv line).

    Returns (new content, 1-based line number of the injected line, secret).
    """
    lines = content.splitlines(keepends=True)
    idx = _first_assignment(lines)
    indent, _, sep, _ = _ASSIGNMENT.match(lines[idx].rstrip("\r\n")).groups()
    if kind == "aws":
        secret = secret or fake_aws_access_key_id()
        new = f"{indent}ZTAX_UPSTREAM_ACCESS_KEY_ID{sep}{secret}"
    elif kind == "token":
        secret = secret or fake_token()
        new = f"{indent}ZTAX_UPSTREAM_TOKEN{sep}{secret}"
    elif kind == "password":
        secret = secret or fake_password()
        new = f"{indent}password{sep}{secret}"
    elif kind == "opaque":
        secret = secret or fake_token()
        new = f"{indent}ZTAX_UPSTREAM_VALUE{sep}{secret}"
    elif kind == "uri":
        secret = secret or fake_password()
        new = f"{indent}ZTAX_UPSTREAM_DSN{sep}postgres://svc:{secret}@db.internal:5432/ztax"
    else:
        raise ValueError(f"unknown kind {kind!r}")
    eol = "\r\n" if lines[idx].endswith("\r\n") else "\n"
    lines.insert(idx + 1, new + eol)
    return "".join(lines), idx + 2, secret


def read_original(rel_path: str) -> str:
    return (REPO_ROOT / rel_path).read_text(encoding="utf-8")


def write_fixtures(out_dir: Path, kinds: tuple[str, ...]) -> dict[tuple[str, str], str]:
    """Write <out_dir>/<kind>/<rel_path> for every kind and formerly sanctioned
    file, plus <out_dir>/clean/<rel_path> untouched. Returns the injected
    secret for each (kind, rel_path)."""
    injected: dict[tuple[str, str], str] = {}
    for rel in FORMERLY_SANCTIONED:
        original = read_original(rel)
        clean = out_dir / "clean" / rel
        clean.parent.mkdir(parents=True, exist_ok=True)
        clean.write_text(original, encoding="utf-8", newline="")
        for kind in kinds:
            content, _, secret = inject(original, kind)
            dest = out_dir / kind / rel
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_text(content, encoding="utf-8", newline="")
            injected[(kind, rel)] = secret
    return injected


def check_gitleaks(gitleaks: str, config: Path) -> int:
    """Run gitleaks over the fixtures. Every injected secret must be reported
    and the untouched copies must report nothing."""
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp) / "fixtures"
        injected = write_fixtures(root, GITLEAKS_KINDS)
        report = Path(tmp) / "report.json"
        proc = subprocess.run(
            [gitleaks, "dir", "--config", str(config), "--no-banner",
             "--report-format", "json", "--report-path", str(report),
             "--exit-code", "0", str(root)],
            capture_output=True, text=True,
        )
        if proc.returncode != 0:
            print(proc.stdout + proc.stderr, file=sys.stderr)
            print("FAIL: gitleaks did not run", file=sys.stderr)
            return 1
        findings = json.loads(report.read_text(encoding="utf-8") or "[]")

    found: dict[tuple[str, str], list[str]] = {}
    for f in findings:
        rel = Path(f["File"]).resolve().relative_to(root.resolve()).as_posix()
        kind, _, rel_path = rel.partition("/")
        found.setdefault((kind, rel_path), []).append(f["Secret"])

    failures = []
    for (kind, rel), secret in sorted(injected.items()):
        if not any(secret in s or s in secret for s in found.get((kind, rel), [])):
            failures.append(f"not flagged: {kind} secret injected into {rel}")
    for (kind, rel), secrets_found in sorted(found.items()):
        if kind == "clean":
            failures.append(f"false positive in untouched {rel}: {len(secrets_found)} finding(s)")
        elif len(secrets_found) != 1:
            failures.append(f"{kind}/{rel}: expected 1 finding, got {len(secrets_found)}")

    for line in failures:
        print(f"FAIL: {line}", file=sys.stderr)
    if failures:
        return 1
    print(f"OK: .gitleaks.toml flags all {len(injected)} injected secrets in the "
          f"{len(FORMERLY_SANCTIONED)} formerly exempted files and nothing in their "
          f"untouched copies.")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--gitleaks", required=True, help="path to the gitleaks binary")
    ap.add_argument("--config", default=str(REPO_ROOT / ".gitleaks.toml"))
    args = ap.parse_args()
    return check_gitleaks(args.gitleaks, Path(args.config))


if __name__ == "__main__":
    sys.exit(main())
