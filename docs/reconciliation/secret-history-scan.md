# Secret scan of all history

Answers US-08 Part 5 (secret scanning, ZTAX-EXC-2026-0016) as of 2026-12-28. Scanned with gitleaks 8.30.1 (the `zricethezav/gitleaks` image), output redacted. Every finding was then read in full at its commit.

## Result

**No real secret, signing key or customer portal credential has ever been committed.** Every finding is a published example, a development placeholder or a test fixture. Nothing needs rotating.

## What was scanned

| Scope | Commits | Findings |
| --- | --- | --- |
| Every local branch, remote branch, tag and stash (`--all`), merge commits diffed against each parent (`-m`), **no allowlist and no ignore file** | 690 | 51 (12 distinct values) |
| The same history with the repository's `.gitleaks.toml` and `.gitleaksignore` | 690 | 27 (4 distinct values) |
| The same history with the repository's config, merges not diffed (what a plain `gitleaks git --log-opts=--all` reports) | 494 | 7 (4 distinct values) |
| Commits reachable only from GitHub's 129 pull request head refs (`refs/pull/*/head`), which keep closed and deleted branches | 4 | 0 |
| Untracked files in the working tree (`docs/ZoikoTax-US-consolidated.md`, `docs/demo/`) | n/a | 0 |

The scan with no allowlist means nothing was skipped: the files the old path allowlists exempted (`docker-compose.yml`, `.env.example`, `backend/.env.local.example`, the CI workflow, the secrets-manifest tests) were all scanned.

## The 12 distinct values

| # | Where | What it is | Covered by the repository's config? |
| --- | --- | --- | --- |
| 1 | `.env.example`, `ZTAX_WEBHOOK_KEY=` | Local-stack webhook sealing key; base64 of `local-dev-only-webhook-key-32byt`. The resolver refuses it outside development. | Yes, exact value and variable |
| 2 | `docs/tools/check_secrets_manifest.py`, placeholder list | The same value as 1 | Yes |
| 3 | `docker-compose.yml`, `ZTAX_LOCAL_SECRET_WEBHOOK_KEY:` (2026-10-07 to its removal) | The same value as 1, under the compose variable name. Since replaced by `${ZTAX_WEBHOOK_KEY:?…}`. | **No** |
| 4–5 | `contracts/openapi/ztax.v1.yaml` and its 1.3.1 export, `token:` | The old example set-password token in the contract; never issued by any cell | Yes |
| 6–7 | The same contract files, `secret:` | Example webhook signing secrets: base64 of bytes 0x00–0x1f and 0x20–0x3f | Yes |
| 8 | `backend/internal/domain/webhook/webhook_test.go` | The Standard Webhooks specification's published test vector | Yes |
| 9 | `backend/internal/domain/content/governance_test.go` | A requirement ID after the word "key" in a fixture | Yes |
| 10 | `frontend/src/data/mockDecisions.ts` (since deleted) | Mock idempotency keys such as `IDEMP-ACRO-INV-99201` | **No** |
| 11–12 | `docs/tools/tests/test_check_secrets_manifest.py`, lines 330 and 333 | The made-up `sk_live_…realkey` value the test feeds the manifest checker to prove it is caught | **No** |

Rows 3, 10 and 11–12 are why a full-history scan with the repository's config still reports findings. CI does not see them: its secrets job scans only the commits of each pull request (`--log-opts=BASE..HEAD`), and these commits predate every open pull request.

## Signing keys and portal credentials (Part 5 step 5)

- No `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.der`, `.asc`, `.gpg`, `id_rsa`, `id_ed25519`, JWKS or `.env` file has ever been committed on any ref. The only `.env` files in history are the two `.example` templates.
- No PEM private key appears in any blob. The only `BEGIN … PRIVATE KEY` text in history is a detector string (`_PEM_HEADER`) in the content-screening prototype, added in `ea0c8f9`.
- The seal signing key is referenced only by path (`.seal-keys/signing.pem`, `/etc/ztax/seal-keys/signing.pem`). `.seal-keys/` is in `.gitignore`, and no commit has ever touched it.
- No literal password, API key, client secret or portal credential appears in an added line outside tests, apart from the `local-dev-only` values of the local stack.

## Part 5, step by step

| Step | State |
| --- | --- |
| 1. No whole-file allowlist entries | Done: `.gitleaks.toml` has no `paths` allowlist (ZTAX-EXC-2026-0016). |
| 2. Scan all history on all branches, skipped files included | Done: this report. |
| 3. Rotate any real secret | Nothing real was found, so nothing to rotate. |
| 4. Allow a false positive only by its own fingerprint, with a reason, owner and expiry | **Open.** Rows 3, 10 and 11–12 are not allowed at all yet. The existing `.gitleaksignore` entries give a reason but no owner or expiry. |
| 5. Signing keys and portal credentials never in the repository | Done for the repository: see above. Branches deleted from GitHub with no pull request, and the GitHub audit log, **need GitHub data**. |

## Limits

- Coverage is what this clone can reach: every branch on `origin`, every pull request head, local branches and the stash. A branch pushed and deleted without a pull request leaves no ref and is not covered.
- Gitleaks finds secrets by pattern and entropy. A secret with an unusual shape and no telltale variable name can slip past it.
- Raw reports (redacted JSON) are kept outside the repository. They can be regenerated from the commands below.

## How to reproduce

```sh
# No allowlist, merges included
printf '[extend]\nuseDefault = true\n' > bare.toml; : > empty-ignore
gitleaks git . --config bare.toml --gitleaks-ignore-path empty-ignore \
  --log-opts="--all -m" --redact --report-format json --report-path bare.json

# Pull request heads not reachable from any branch
git fetch origin '+refs/pull/*/head:refs/ztax-scan/pr/*'
gitleaks git . --config bare.toml --gitleaks-ignore-path empty-ignore --redact \
  --log-opts="-m --glob=refs/ztax-scan/* --not --branches --remotes --tags"
```
