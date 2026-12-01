"""The reconciliation package's own suite.

The crosswalk is evidence a reviewer will rely on, so the parts that turn a
source document into "matches" or "does not" are tested with sources built to
trip them, and the real package is held to its freeze.

    python -m unittest discover -s docs/tools/tests
"""

from __future__ import annotations

import shutil
import tempfile
import unittest
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
import sys  # noqa: E402

sys.path.insert(0, str(HERE.parent))

import reconcile_estate as rec  # noqa: E402

W = 'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"'


def docx(path: Path, rows: list[list[str]]) -> None:
    def cell(text: str) -> str:
        return f"<w:tc><w:p><w:r><w:t>{text}</w:t></w:r></w:p></w:tc>"
    body = "".join("<w:tr>" + "".join(cell(c) for c in r) + "</w:tr>" for r in rows)
    xml = f'<w:document {W}><w:body><w:tbl>{body}</w:tbl></w:body></w:document>'
    with zipfile.ZipFile(path, "w") as z:
        z.writestr("word/document.xml", xml)


class SourceRegister(unittest.TestCase):
    def setUp(self) -> None:
        self.dir = Path(tempfile.mkdtemp(prefix="ztax-recon-"))

    def tearDown(self) -> None:
        shutil.rmtree(self.dir, ignore_errors=True)

    def doc(self, src: str) -> dict:
        return {"document_id": "ZTAX-TST-001", "source_path": src}

    def test_docx_register_and_method_column(self) -> None:
        # The area column reads AUDIT; the method is the last method-shaped cell.
        docx(self.dir / "s.docx", [["ID", "Area", "Requirement", "Verification"],
                                   ["ZTAX-TST-REQ-0001", "AUDIT", "The thing MUST hold.", "DEMONSTRATION"]])
        found = rec.source_register(self.dir, self.doc("s.docx"))
        self.assertEqual(list(found), ["ZTAX-TST-REQ-0001"])
        self.assertEqual(found["ZTAX-TST-REQ-0001"]["method"], "DEMONSTRATION")
        self.assertIn("The thing MUST hold.", found["ZTAX-TST-REQ-0001"]["cells"])

    def test_short_ids_in_the_source_are_normalised(self) -> None:
        docx(self.dir / "s.docx", [["TST-REQ-007", "Short form.", "TEST"]])
        self.assertEqual(list(rec.source_register(self.dir, self.doc("s.docx"))), ["ZTAX-TST-REQ-0007"])

    def test_markdown_code_spans_do_not_count_as_a_difference(self) -> None:
        (self.dir / "s.md").write_text("| `ZTAX-TST-REQ-0001` | `CAP` defaults to `SPLIT` |\n", encoding="utf-8")
        found = rec.source_register(self.dir, self.doc("s.md"))
        self.assertIn("CAP defaults to SPLIT", found["ZTAX-TST-REQ-0001"]["cells"])

    def test_source_not_held(self) -> None:
        self.assertIsNone(rec.source_register(self.dir, self.doc(None)))
        self.assertIsNone(rec.source_register(self.dir, self.doc("absent.docx")))

    def test_ref_state(self) -> None:
        (self.dir / "x_test.go").write_text("func TestA(t *testing.T) {}\n", encoding="utf-8")
        self.assertEqual(rec.ref_state(self.dir, None), "NONE")
        self.assertEqual(rec.ref_state(self.dir, "CTRL-7"), "OPAQUE")
        self.assertEqual(rec.ref_state(self.dir, "./x_test.go::TestA"), "RESOLVES")
        self.assertEqual(rec.ref_state(self.dir, "./x_test.go::TestB"), "BROKEN")
        self.assertEqual(rec.ref_state(self.dir, "./gone_test.go"), "BROKEN")

    def test_section_from_rationale(self) -> None:
        self.assertEqual(rec.section({"rationale": "ZTAX-X-001 v1.0 requirement register (18. Normative Rules)."}),
                         "18. Normative Rules")
        self.assertEqual(rec.section({"rationale": "ZTAX-DET-001 §13 register; normative text."}), "§13")
        self.assertEqual(rec.section({"rationale": "x", "source_section": "§4.2"}), "§4.2")


class RealPackage(unittest.TestCase):
    def test_package_is_current_and_freeze_holds(self) -> None:
        if shutil.which("git") is None or not (REPO / ".git").exists():
            self.skipTest("needs the git history to read the frozen commit")
        outputs, problems = rec.build(REPO)
        self.assertEqual(problems, [])
        for rel, content in outputs.items():
            self.assertEqual((REPO / rel).read_text(encoding="utf-8"), content, f"{rel} is stale")


if __name__ == "__main__":
    unittest.main()
