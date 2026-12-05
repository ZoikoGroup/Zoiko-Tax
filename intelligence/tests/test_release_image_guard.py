"""The demo cannot reach a release by accident.

The live demo (a real hosted model, a hand-made approved list, demo prompts) is switched on by an
overlay that mounts files into the gateway container. A release image is built from
``intelligence/Dockerfile``. These tests read the build files and the source, and fail when a
change would carry demo material into the image or bake a provider setting into it:

* the image holds only the installed package, built from ``pyproject.toml`` and ``src/``;
* no ``tools/`` or ``config/`` file is copied into it, and no key or hosted-model setting is
  baked in by ``ENV`` or ``ARG``;
* the packaged source never imports a demo script;
* every demo prompt says ``DEMO ONLY`` and the demo approved list says it is synthetic.

Pure reads of files in the repository: no network, no key, no container.
"""

from __future__ import annotations

import ast
import json
import re
from pathlib import Path

_ROOT = Path(__file__).resolve().parent.parent
_DOCKERFILE = (_ROOT / "Dockerfile").read_text(encoding="utf-8")
_SRC = _ROOT / "src"
_DEMO_MODULES = frozenset({"groq_demo_runtime", "serve_live_demo", "report_ai_http", "live_demo"})
_BAKED_WORDS = ("GROQ", "HOSTED", "API_KEY", "SECRET", "TOKEN", "PASSWORD")


def _instructions(keyword: str) -> list[str]:
    """The text after each ``keyword`` line of the Dockerfile (comments and blanks skipped)."""
    out: list[str] = []
    for raw in _DOCKERFILE.splitlines():
        line = raw.strip()
        if line.startswith("#") or not line:
            continue
        head, _, rest = line.partition(" ")
        if head.upper() == keyword:
            out.append(rest.strip())
    return out


def test_the_build_stage_copies_only_the_project_file_and_the_source() -> None:
    sources = [c.split()[0] for c in _instructions("COPY") if not c.startswith("--from")]
    assert sources == ["pyproject.toml", "src/"]


def test_the_runtime_stage_copies_only_from_the_build_stage() -> None:
    copies = _instructions("COPY")
    runtime = [c for c in copies if c.startswith("--from")]
    assert runtime == ["--from=build /out /usr/local/lib/python3.12/site-packages"]
    assert not _instructions("ADD")


def test_nothing_from_tools_or_config_is_named_anywhere_in_the_dockerfile() -> None:
    body = "\n".join(
        line for line in _DOCKERFILE.splitlines() if not line.strip().startswith("#")
    )
    assert "tools" not in body
    assert "config" not in body
    assert "live-demo" not in body


def test_no_key_or_hosted_model_setting_is_baked_in_by_env_or_arg() -> None:
    for keyword in ("ENV", "ARG"):
        for text in _instructions(keyword):
            name = re.split(r"[= ]", text, maxsplit=1)[0].upper()
            assert not any(word in name for word in _BAKED_WORDS), f"{keyword} {name}"


def test_the_package_is_found_only_under_src() -> None:
    pyproject = (_ROOT / "pyproject.toml").read_text(encoding="utf-8")
    assert '[tool.setuptools.packages.find]\nwhere = ["src"]' in pyproject
    assert not (_SRC / "tools").exists()
    assert not (_SRC / "ztax_gateway" / "tools").exists()


def _imported_modules(path: Path) -> set[str]:
    tree = ast.parse(path.read_text(encoding="utf-8-sig"))  # a few files start with a BOM
    found: set[str] = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            found.update(part for alias in node.names for part in alias.name.split("."))
        elif isinstance(node, ast.ImportFrom):
            found.update((node.module or "").split("."))
            found.update(alias.name for alias in node.names)
    return found


def test_the_packaged_source_never_imports_a_demo_script() -> None:
    offenders = [
        str(path.relative_to(_SRC))
        for path in sorted(_SRC.rglob("*.py"))
        if _imported_modules(path) & _DEMO_MODULES
    ]
    assert offenders == []


def test_every_demo_prompt_says_demo_only() -> None:
    doc = json.loads((_ROOT / "config" / "prompt_profiles.live-demo.json").read_text("utf-8"))
    assert doc["profiles"]
    for profile in doc["profiles"]:
        assert "DEMO ONLY" in profile["system_prompt"], profile["profile_id"]
        assert any("DEMO ONLY" in rule for rule in profile["safety_rules"]), profile["profile_id"]


def test_the_demo_approved_list_says_it_is_synthetic() -> None:
    doc = json.loads((_ROOT / "config" / "approved_ontology.live-demo.json").read_text("utf-8"))
    assert "synthetic" in doc["list_version"]
