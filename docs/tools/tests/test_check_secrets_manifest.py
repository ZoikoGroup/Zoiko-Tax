"""Tests for docs/tools/check_secrets_manifest.py.

Run standalone (no discover needed):
    cd docs/tools/tests && python -m unittest test_check_secrets_manifest
Or via discover:
    python -m unittest discover -s docs/tools/tests
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))   # docs/tools/ — same pattern as test_check_registry.py

import check_secrets_manifest  # noqa: E402

sys.path.insert(0, str(HERE))
import secret_fixtures  # noqa: E402


class _ScannerHarness(unittest.TestCase):

    def setUp(self) -> None:
        self.tmp_dir = tempfile.TemporaryDirectory()
        self.repo_root = self.tmp_dir.name

    def tearDown(self) -> None:
        self.tmp_dir.cleanup()

    def write_file(self, rel_path: str, content: str) -> str:
        abs_path = os.path.join(self.repo_root, rel_path)
        os.makedirs(os.path.dirname(abs_path), exist_ok=True)
        with open(abs_path, "w", encoding="utf-8") as f:
            f.write(content)
        return abs_path

    def _run(self, files: list[str], content_map: dict[str, str]):
        """Write files, mock git ls-files, run main(), return (exit_code, stdout_lines)."""
        for rel, content in content_map.items():
            self.write_file(rel, content)
        git_out = "\n".join(files) + "\n"
        with patch("subprocess.check_output", return_value=git_out):
            with patch("os.path.abspath", return_value=self.repo_root):
                printed = []
                with patch("builtins.print", side_effect=lambda *a: printed.append(" ".join(str(x) for x in a))):
                    with patch("sys.exit") as mock_exit:
                        check_secrets_manifest.main()
                        exit_code = mock_exit.call_args[0][0]
        return exit_code, printed


class TestCheckSecretsManifest(_ScannerHarness):

    # ------------------------------------------------------------------ #
    # No file is exempt (ZTAX-SEC-REQ-0136, ZTAX-EXC-2026-0016). These     #
    # four were once skipped whole; a literal in any of them now fails.    #
    # ------------------------------------------------------------------ #

    def test_docker_compose_no_longer_exempt(self):
        """docker-compose.yml was skipped whole; a literal value now fails."""
        exit_code, printed = self._run(
            ["docker-compose.yml"],
            {"docker-compose.yml": "POSTGRES_PASSWORD: my-secret-value\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("docker-compose.yml:1" in line for line in printed), printed)

    def test_env_local_example_no_longer_exempt(self):
        """backend/.env.local.example was skipped whole; a literal now fails."""
        exit_code, printed = self._run(
            ["backend/.env.local.example"],
            {"backend/.env.local.example": "API_KEY=real_secret\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("API_KEY" in line for line in printed), printed)

    def test_no_file_exemption_list_exists(self):
        """The script carries no list of files to skip."""
        self.assertFalse(hasattr(check_secrets_manifest, "SANCTIONED_FILES"))

    # ------------------------------------------------------------------ #
    # Safe values — must exit 0                                             #
    # Fixtures live under .github/workflows/ -- an in-scope path per        #
    # ADR-0017 §2.4 (CI workflow) -- so these exercise check_file()'s       #
    # value-safety logic rather than being skipped by the scope gate.       #
    # ------------------------------------------------------------------ #

    def test_vault_reference_is_safe(self):
        """ZTAX_TEST_REF=vault://cells/eu-west-1/db must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "ZTAX_TEST_REF=vault://cells/eu-west-1/db\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_shell_substitution_is_safe(self):
        """DB_PASSWORD=${DB_PASSWORD} must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "DB_PASSWORD=${DB_PASSWORD}\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_ci_only_is_safe(self):
        """POSTGRES_PASSWORD: ci-only must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "POSTGRES_PASSWORD: ci-only\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_local_dev_only_is_safe(self):
        """POSTGRES_PASSWORD: local-dev-only must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "POSTGRES_PASSWORD: local-dev-only\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_gha_expression_is_safe(self):
        """password: ${{ secrets.GITHUB_TOKEN }} must pass (GHA expression)."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "password: ${{ secrets.GITHUB_TOKEN }}\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_local_reference_is_safe(self):
        """ZTAX_DB=local://postgres must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "ZTAX_DB=local://postgres\n"},
        )
        self.assertEqual(exit_code, 0)

    # ------------------------------------------------------------------ #
    # Literal secrets — must exit 1                                         #
    # ------------------------------------------------------------------ #

    def test_literal_password_fails(self):
        """password: hunter2realpass must be flagged (lowercase key, yaml form)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "password: hunter2realpass\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("password" in line for line in printed), printed)

    def test_api_key_camelcase_fails(self):
        """apiKey: AKIAIOSFODNN7EXAMPLE must be flagged (camelCase key)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "apiKey: AKIAIOSFODNN7EXAMPLE\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("apiKey" in line for line in printed), printed)

    def test_dotted_value_with_secret_word_fails(self):
        """DB_PASSWORD=my.real.secret.value must be flagged (dotted value, secret word)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "DB_PASSWORD=my.real.secret.value\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("DB_PASSWORD" in line for line in printed), printed)

    def test_token_with_trailing_comma_fails(self):
        """AUTH_TOKEN=ghp_abc..., must be flagged (trailing comma stripped first)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "AUTH_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789,\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("AUTH_TOKEN" in line for line in printed), printed)

    def test_literal_secret_uppercase(self):
        """SECRET_KEY=12345 must be flagged."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "SECRET_KEY=12345\n"},
        )
        self.assertEqual(exit_code, 1)

    def test_disguised_secret_with_safe_substring_fails(self):
        """DB_PASSWORD: actualSecret123vault://suffix must fail (not a pure vault:// reference)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "DB_PASSWORD: actualSecret123vault://notreallyasecretithink\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("DB_PASSWORD" in line for line in printed), printed)

    # ------------------------------------------------------------------ #
    # URI / connection-string checks                                        #
    # ------------------------------------------------------------------ #

    def test_literal_connection_string_fails(self):
        """postgres://user:literal_pass@host must be flagged."""
        exit_code, _ = self._run(
            ["infra/tofu/config.json"],
            {"infra/tofu/config.json": '{"db": "postgres://user:literal_pass@host/db"}\n'},
        )
        self.assertEqual(exit_code, 1)

    def test_safe_local_connection_string_passes(self):
        """postgres://user:local-dev-only@host must pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "DB_URL=postgres://user:local-dev-only@postgres:5432/ztax\n"},
        )
        self.assertEqual(exit_code, 0)

    # ------------------------------------------------------------------ #
    # Scope narrowing (ADR-0017 §2.4): only config/manifest/CI-workflow     #
    # files are in scope -- a data/schema catalog is not, regardless of    #
    # how secret-shaped its field names look.                              #
    # ------------------------------------------------------------------ #

    def test_data_catalog_outside_scope_not_flagged(self):
        """A privacy/data-classification catalog (not a deployment manifest
        or config file) must not be scanned at all, even though its
        "..._key" fields open a nested object -- the same shape that used to
        produce 13 false positives in backend/migrations/privacy_catalog.json."""
        exit_code, printed = self._run(
            ["backend/migrations/privacy_catalog.json"],
            {
                "backend/migrations/privacy_catalog.json": (
                    '{\n  "accumulator_key": {\n    "class": "P0"\n  }\n}\n'
                )
            },
        )
        self.assertEqual(exit_code, 0)
        self.assertEqual(printed, [check_secrets_manifest.OK_MESSAGE])

    def test_topology_key_not_flagged(self):
        """topologyKey: topology.kubernetes.io/zone is a k8s spread-constraint
        field, not a secret -- must not be flagged even inside an in-scope
        Kubernetes manifest."""
        exit_code, _ = self._run(
            ["infra/kubernetes/base/core.yaml"],
            {"infra/kubernetes/base/core.yaml": "topologyKey: topology.kubernetes.io/zone\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_secret_key_ref_structural_reference_not_flagged(self):
        """A genuine secretKeyRef/ExternalSecret-style k8s reference -- key:
        dsn, secretKey: dsn, key: ztax/euc1-dev-01/database/migrate -- names
        WHERE a secret lives, not the secret itself, and must not be flagged."""
        exit_code, _ = self._run(
            ["infra/kubernetes/overlays/euc1-dev-01/migrate-credential.yaml"],
            {
                "infra/kubernetes/overlays/euc1-dev-01/migrate-credential.yaml": (
                    "secretKey: dsn\n"
                    "key: ztax/euc1-dev-01/database/migrate\n"
                )
            },
        )
        self.assertEqual(exit_code, 0)

    def test_secret_key_ref_with_real_credential_still_flagged(self):
        """The structural carve-out must not swallow a real pasted credential
        placed in the same secretKey/key position -- a long, unbroken,
        random-looking value still fails."""
        exit_code, printed = self._run(
            ["infra/kubernetes/overlays/euc1-dev-01/migrate-credential.yaml"],
            {
                "infra/kubernetes/overlays/euc1-dev-01/migrate-credential.yaml": (
                    "secretKey: AKIAIOSFODNN7EXAMPLE\n"
                )
            },
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("secretKey" in line for line in printed), printed)

    # ------------------------------------------------------------------ #
    # Gap closure: _is_structural_key_reference() required only "short and  #
    # alnum" to treat a value as a safe field-name reference, so a short    #
    # real secret (admin123, hunter2) was indistinguishable from a field    #
    # name by shape alone. It now also requires the value to match a known #
    # field-name word, a "/"-path, or a "."-path with no secret-word        #
    # segment.                                                              #
    # ------------------------------------------------------------------ #

    def test_secret_key_short_real_secret_fails(self):
        """secretKey: hunter2 is a plain short secret, not a recognizable
        field-name word or a path -- must be flagged (was wrongly passed
        before this fix: 'hunter2' matched the old bare-alnum carve-out)."""
        exit_code, printed = self._run(
            ["infra/kubernetes/base/core.yaml"],
            {"infra/kubernetes/base/core.yaml": "secretKey: hunter2\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("secretKey" in line for line in printed), printed)

    def test_key_dsn_still_passes(self):
        """key: dsn is a recognized field-name word -- must still pass."""
        exit_code, _ = self._run(
            ["infra/kubernetes/base/core.yaml"],
            {"infra/kubernetes/base/core.yaml": "key: dsn\n"},
        )
        self.assertEqual(exit_code, 0)

    def test_secret_key_vault_style_path_still_passes(self):
        """secretKey: ztax/euc1-dev-01/database/migrate is a vault-style
        store path, not a secret value -- must still pass."""
        exit_code, _ = self._run(
            ["infra/kubernetes/base/core.yaml"],
            {
                "infra/kubernetes/base/core.yaml": (
                    "secretKey: ztax/euc1-dev-01/database/migrate\n"
                )
            },
        )
        self.assertEqual(exit_code, 0)

    def test_bare_key_field_name_with_real_secret_fails(self):
        """key: admin123 must now be flagged. key/secretKey/secretKeyRef are
        routed straight into _is_structural_key_reference() regardless of
        the secret_key_re keyword gate (which never matched bare "key" by
        itself), so a real secret value in one of these three field names
        is no longer skipped just because the field name isn't a generic
        secret-shaped keyword."""
        exit_code, printed = self._run(
            ["infra/kubernetes/base/core.yaml"],
            {"infra/kubernetes/base/core.yaml": "key: admin123\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("key" in line for line in printed), printed)

    # ------------------------------------------------------------------ #
    # Regression: the 3 planted-secret cases from the original detection   #
    # proof, re-run against the narrowed scope and tightened keyword list  #
    # to confirm detection was not weakened.                                #
    # ------------------------------------------------------------------ #

    def test_regression_literal_secret_still_caught(self):
        """ZTAX_API_SECRET=sk_live_<...> must still be flagged. The value is
        assembled at run time so this file carries no Stripe-shaped literal
        for gitleaks to need an allowlist entry for."""
        value = "sk_" + "live_" + "abcdef1234567890realkey"
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": f"ZTAX_API_SECRET={value}\n"},
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("ZTAX_API_SECRET" in line for line in printed), printed)

    def test_regression_disguised_vault_suffix_still_caught(self):
        """DB_PASSWORD: actualSecret123vault://notreallyasecretithink must still
        be flagged (a safe-looking substring is not enough)."""
        exit_code, printed = self._run(
            [".github/workflows/config.yml"],
            {
                ".github/workflows/config.yml": (
                    "DB_PASSWORD: actualSecret123vault://notreallyasecretithink\n"
                )
            },
        )
        self.assertEqual(exit_code, 1)
        self.assertTrue(any("DB_PASSWORD" in line for line in printed), printed)

    def test_regression_legitimate_vault_reference_still_passes(self):
        """ZTAX_TEST_REF=vault://cells/eu-west-1/db must still pass."""
        exit_code, _ = self._run(
            [".github/workflows/config.yml"],
            {".github/workflows/config.yml": "ZTAX_TEST_REF=vault://cells/eu-west-1/db\n"},
        )
        self.assertEqual(exit_code, 0)


class TestFormerlySanctionedFiles(_ScannerHarness):
    """Negative fixtures for ZTAX-EXC-2026-0016: the real content of each file
    that used to be exempted whole, with one real-shaped secret injected. The
    secrets are generated per run (secret_fixtures.py), so nothing here is a
    credential-shaped literal."""

    def _assert_flagged(self, rel: str, content: str, line_no: int) -> None:
        exit_code, printed = self._run([rel], {rel: content})
        self.assertEqual(exit_code, 1, printed)
        self.assertTrue(
            any(line.startswith(f"VIOLATION: {rel}:{line_no} ") for line in printed),
            printed,
        )

    def test_untouched_files_pass(self):
        """Each formerly exempted file, as committed, passes on its own: its
        placeholders are admitted by the exact-value allowlist, not by name."""
        for rel in secret_fixtures.FORMERLY_SANCTIONED:
            with self.subTest(file=rel):
                exit_code, printed = self._run(
                    [rel], {rel: secret_fixtures.read_original(rel)}
                )
                self.assertEqual(exit_code, 0, printed)

    def test_injected_secret_is_flagged_in_every_formerly_exempt_file(self):
        """AWS key id, 40-character base64 token, password=<random>, an
        opaque token under a neutral name, and a connection string with a
        literal password: each, injected into each file, is flagged on the
        injected line."""
        for rel in secret_fixtures.FORMERLY_SANCTIONED:
            original = secret_fixtures.read_original(rel)
            for kind in secret_fixtures.ALL_KINDS:
                with self.subTest(file=rel, kind=kind):
                    content, line_no, _ = secret_fixtures.inject(original, kind)
                    self._assert_flagged(rel, content, line_no)

    def test_password_injection_is_the_literal_password_key(self):
        """The password fixture really is `password=<random>` in a dotenv file
        and `password: <random>` in YAML."""
        content, line_no, secret = secret_fixtures.inject(
            secret_fixtures.read_original(".env.example"), "password")
        self.assertEqual(content.splitlines()[line_no - 1], f"password={secret}")
        content, line_no, secret = secret_fixtures.inject(
            secret_fixtures.read_original("docker-compose.yml"), "password")
        self.assertEqual(content.splitlines()[line_no - 1].strip(), f"password: {secret}")

    # The allowlist is exact: an entry admits its one value for its one name.

    def _env_example_with(self, old_line: str, new_line: str) -> tuple[str, int]:
        original = secret_fixtures.read_original(".env.example")
        lines = original.splitlines(keepends=True)
        idx = next(i for i, l in enumerate(lines) if l.rstrip("\r\n") == old_line)
        lines[idx] = new_line + "\n"
        return "".join(lines), idx + 1

    def test_real_bootstrap_password_replacing_placeholder_is_flagged(self):
        content, line_no = self._env_example_with(
            "ZTAX_BOOTSTRAP_ADMIN_PASSWORD=local-dev-only-password",
            f"ZTAX_BOOTSTRAP_ADMIN_PASSWORD={secret_fixtures.fake_password()}",
        )
        self._assert_flagged(".env.example", content, line_no)

    def test_real_webhook_key_replacing_placeholder_is_flagged(self):
        placeholder = dict(check_secrets_manifest.PLACEHOLDER_ALLOWLIST)["ZTAX_WEBHOOK_KEY"]
        content, line_no = self._env_example_with(
            f"ZTAX_WEBHOOK_KEY={placeholder}",
            f"ZTAX_WEBHOOK_KEY={secret_fixtures.fake_token()}=",
        )
        self._assert_flagged(".env.example", content, line_no)

    def test_placeholder_value_under_another_name_is_flagged(self):
        """The webhook placeholder is admitted for ZTAX_WEBHOOK_KEY only."""
        placeholder = dict(check_secrets_manifest.PLACEHOLDER_ALLOWLIST)["ZTAX_WEBHOOK_KEY"]
        content, line_no = self._env_example_with(
            f"ZTAX_WEBHOOK_KEY={placeholder}",
            f"ZTAX_SIGNING_KEY={placeholder}",
        )
        self._assert_flagged(".env.example", content, line_no)

    def test_placeholder_prefix_is_not_enough(self):
        """local-dev-only-password is exact; a value that merely starts with
        it is a literal."""
        content, line_no = self._env_example_with(
            "ZTAX_BOOTSTRAP_ADMIN_PASSWORD=local-dev-only-password",
            "ZTAX_BOOTSTRAP_ADMIN_PASSWORD=local-dev-only-password-and-more",
        )
        self._assert_flagged(".env.example", content, line_no)

    # docker-compose.yml interpolates; the interpolation's own text is checked.

    def test_compose_default_carrying_a_secret_is_flagged(self):
        rel = "docker-compose.yml"
        pw = secret_fixtures.fake_password()
        content = (
            "services:\n  ztax-core:\n    environment:\n"
            f"      ZTAX_LOCAL_SECRET_SMTP_PASSWORD: ${{ZTAX_SMTP_PASSWORD:-{pw}}}\n"
        )
        self._assert_flagged(rel, content, 4)

    def test_compose_uri_with_literal_password_is_flagged(self):
        rel = "docker-compose.yml"
        pw = secret_fixtures.fake_password()
        content = (
            "services:\n  ztax-core:\n    environment:\n"
            f"      ZTAX_LOCAL_SECRET_POSTGRES: postgres://${{POSTGRES_USER}}:{pw}@postgres:5432/ztax\n"
        )
        self._assert_flagged(rel, content, 4)

    def test_compose_interpolations_pass(self):
        """The forms docker-compose.yml actually uses are references."""
        rel = "docker-compose.yml"
        content = (
            "services:\n  ztax-core:\n    environment:\n"
            "      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD:?set POSTGRES_PASSWORD in .env; copy .env.example}\n"
            "      ZTAX_LOCAL_SECRET_POSTGRES: postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}?sslmode=disable\n"
            "      ZTAX_SMTP_PASSWORD_REF: ${ZTAX_SMTP_PASSWORD:+local://smtp-password}\n"
            "      ZTAX_LOCAL_SECRET_SMTP_PASSWORD: ${ZTAX_SMTP_PASSWORD:-}\n"
        )
        exit_code, printed = self._run([rel], {rel: content})
        self.assertEqual(exit_code, 0, printed)


class TestRealTree(unittest.TestCase):
    """The committed tree passes with no exemption: no false positive."""

    def test_repository_passes(self):
        script = HERE.parent / "check_secrets_manifest.py"
        # The child prints "§"; without this a Windows console encoding makes
        # its output undecodable here.
        env = dict(os.environ, PYTHONIOENCODING="utf-8")
        proc = subprocess.run(
            [sys.executable, str(script)], capture_output=True, text=True,
            encoding="utf-8", env=env,
        )
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn(check_secrets_manifest.OK_MESSAGE, proc.stdout)


if __name__ == "__main__":
    unittest.main()
