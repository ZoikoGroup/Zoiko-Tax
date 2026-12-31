# Governance gate gap report

Answers the "Report required" table of US-08 (Repository Governance Restoration, Parts 1 and 2) for ZTAX-EXC-2026-0001. Prepared 2026-12-28 from the repository and a re-run of the gates. Facts that need GitHub's own records (Actions run history, pull request reviews, branch protection) are marked **needs GitHub data**; nothing here was taken from those records.

## Answers

| Question | Answer |
| --- | --- |
| Why did the gates stop? | Commit `b9f70cc` (2026-11-04 12:20 IST) deleted the whole `.github/workflows/` directory: nine workflows, 2,343 lines, including the register gate, secret, code, dependency and image scans, and release. It was made in the GitHub web interface by the shared `ZoikoGroup` account and pushed straight to `main`, with the message "Delete .github/workflows directory" and no reason. A deploy workflow was added 59 seconds later (`4e5723d`). **Who and why: needs the person behind the ZoikoGroup account to answer.** |
| Last proven green commit | `4c69cc5`, merge of PR #82 (2026-11-04 11:44 IST), the last commit before the deletion. Re-run as of its own date, it passes the gate suite, register, quarantine and defects gates. **That CI also passed on it at the time needs the Actions run record.** |
| Commits and merges in the gap | `main` gained 301 commits from `4c69cc5` to `ed6d7a8` (2026-12-23): 53 on the first-parent line, of which 46 are pull request merges and 7 are direct pushes. The governance gate returned to `main` with PR #114 (2026-12-01), so `main` ran without it for 27 days (36 first-parent commits, `b9f70cc` to `59a6fb7`). |
| Failures found, by type | See [Failures](#failures). Two kinds: the gate suite fails on every commit from the deletion to PR #113 because the CI aggregate test cannot find the workflow it checks; the register gate fails from PR #89 (2026-11-10) to PR #113, first for an unregistered document ID, later also for 13 lapsed document reviews. No quarantine or defects gate failure. Every commit from PR #114 on passes all five gates. |
| Releases made in the gap | Every push to `main` deploys to the VM (`deploy.yml`, on push since `786457a`, 2026-11-04 12:40; before that it ran after CI). So each of the 51 first-parent commits from `786457a` on is a release, 34 of them made while the governance gate was off. **Which deploy runs succeeded needs the Actions run record.** |
| Refused decisions that posted: count and value | 0 on the local development cell (2026-12-28: 4 refused decisions of 53, no rows with effects; `docs/tools/refused_decision_effects.sql`). **The deployed VM's database has not been checked.** |
| Keys shared across sellers: count | Not yet checked. |
| Secrets found and rotated | None found, so none rotated. Every branch, tag and pull request head was scanned with no allowlist, merges included (2026-12-28): 12 distinct findings, all published examples, development placeholders or test fixtures. No signing key or portal credential was ever committed. See `secret-history-scan.md`. |

## Failures

Each first-parent commit on `main` was checked out in a clean clone and given its own versions of the governance gates, with the clock set to the commit's own time, so a review date is judged as it stood that day. Full table: `gate-gap-main.tsv` beside this file.

| Range (first-parent on `main`) | Commits | Gate suite | Register | Quarantine | Defects | Reconciliation check |
| --- | --- | --- | --- | --- | --- | --- |
| `4c69cc5` (PR #82, baseline) | 1 | pass | pass | pass | pass | did not exist |
| `b9f70cc` to `ddb98a8` (deletion to PR #88) | 11 | **fail** | pass | pass | pass | did not exist |
| `7dd5564` to `59a6fb7` (PR #89 to PR #113) | 25 | **fail** | **fail** | pass | pass | did not exist |
| `4ab36ad` to `ed6d7a8` (PR #114 to PR #128) | 17 | pass | pass | pass | pass | pass |

- **Gate suite.** `test_ci_aggregate_gate` errors in setup: it reads the CI workflow, which the deletion removed. This is the deletion itself showing, not a defect in merged code.
- **Register, from PR #89.** PR #89 (`sanchit-dev`, levy responsibility) cited a document ID, ENG-007, that the register does not hold, in code, the migration and the generated SDKs. From 2026-11-29 the register also reports 13 mandatory document reviews as lapsed (ZTAX-EXC-2026-0021). Both were resolved in PR #114. Neither changes a computed figure.

## Classification under US-08 Part 2

| Finding | US-08 action | Commits |
| --- | --- | --- |
| Fails, already released | Open an incident and check affected decisions | 36 commits fail a gate; the 34 from `786457a` on were deployed. The failures are register and test-harness failures, not fiscal ones, so the decisions to check are none; the incident record is still owed. |
| Touches rates, rules, authority, signing or posting | Second human review even if it passes | 13 merges: #83, #89, #92, #99, #102, #105, #106, #109, #110 (content packs and sources), #112, #114, #118 (authority, refund, remittance), #127. 12 of them are migrations or fiscal code. List: `gate-gap-sensitive.tsv`. |
| No reviewer, or author approved own change | Independent review now | All 46 merges were made by the shared `ZoikoGroup` account, so the merger names no person. **Who approved each pull request needs GitHub's review record.** |
| Direct pushes to `main`, no pull request | Independent review now | 7: `b9f70cc`, `4e5723d`, `786457a`, `b0e5b7c`, `5bf649d` (workflow deletion, deploy and CI setup) and `7d331ff`, `6e74c67` (deploy debugging, 2026-12-21). All by `ZoikoGroup`. |
| Branch history was rewritten | Treat the range as failed until explained | No sign in the local clone: `4c69cc5` is an ancestor of `main` and the first-parent line is continuous. **Force pushes are visible only in GitHub's audit log.** |

## What else was off in the gap

The replacement `CI.yml` (2026-11-06) runs backend, integration, contract and frontend checks on pull requests only. It does not run on a push, so the 7 direct pushes were not checked by anything. It did not restore the secret, code, dependency or image scans, the release workflow, the SDK jobs, the decimal cross-check or the stack smoke test; whether to restore them is the CTO decision ZTAX-EXC-2026-0001 already records.

## Open, needing GitHub access

1. Actions run history for `4c69cc5` and for every deploy since `786457a`.
2. Pull request review records for the 46 merges.
3. Branch protection on `main`: whether `all checks` is required, administrators are included, and direct pushes are blocked (US-08 Part 1 step 2). `deploy.yml` itself says this must be set.
4. The audit log for force pushes and for who acted as `ZoikoGroup` on 2026-11-04.

## Other branches

`sanchit-dev` is `main` plus one commit (`f34ed94`, ZTAX-EXC-2026-0010), whose gates pass. `main` is the only branch that deploys; the other remote branches are feature branches and were not checked.
