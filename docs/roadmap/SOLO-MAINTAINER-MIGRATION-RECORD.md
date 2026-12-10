# Solo-maintainer governance migration record

Owner decision 2026-12-10. This records what was done and observed when the [Solo Maintainer & Agent-Based Certification Policy](SOLO-MAINTAINER-CERTIFICATION.md) went live. It does not authorize any merge, qualification, release or deployment.

## Sequence

| Time (UTC) | Event |
| --- | --- |
| 2026-12-10 18:41 | Owner restored ruleset #27761929 to 1 required approval after an unplanned drop to 0 at 17:14. |
| 2026-12-10 18:59 | Owner set required approvals to 0 and enabled up-to-date branches (bootstrap step 3, first half). |
| 2026-12-10 19:36 | Owner removed the `dev (macos-latest)` required check because GitHub's macOS runner queue stalled the job; the job still runs in CI. |
| 2026-12-10 20:05 | PR #84 merged (merge commit `3f2dbc62`) with A11 primary and secondary PASS records for candidate `84ecb861`. |
| 2026-12-10 20:07 | Owner added `agent-certification`, pinned to the certification GitHub App (integration ID 6154532). |

Main carried only the PR rule and mandatory CI between 18:59 and 20:07, as the bootstrap risk window described in the policy. Only #84 merged in that period.

## Verified live ruleset (read-only API, 2026-12-10 20:07 UTC)

- Ruleset #27761929, active, `bypass_actors: []`, applies to `main` and `wave/*`.
- Required status checks (strict up-to-date on): `build`, `dev (ubuntu-latest)`, `dev (windows-latest)`, `lint`, `release-snapshot`, `sdk`, `test (17)`, `test (18)`, `ui`, and `agent-certification` pinned to integration 6154532.
- Pull request rule: 0 required approvals, review-thread resolution required.
- Deletion and non-fast-forward rules unchanged.

## Live gate verification log

| Time (UTC) | Run / event | Result |
| --- | --- | --- |
| 2026-12-10 20:08:29 | [Run 48636412775](https://github.com/AbdullahZaher/ruxbase/actions/runs/48636412775), `pull_request_target` on this PR's first head `c924646b` | `startup_failure`: GitHub blocks `pull_request_target` in public repositories unless an Actions event policy allows it (annotation read by the owner). No job started and no status was posted, so the required `agent-certification` check stayed unmet and the PR stayed blocked (fail closed). Preserved unchanged as historical evidence. |
| 2026-12-10 ~20:29 | Owner configured the targeted Actions policy for `.github/workflows/agent-certification.yml` | Policy change only; the ruleset was not touched (snapshot hash compared before and after). |
| 2026-12-10 20:29 | [Run 48640552053](https://github.com/AbdullahZaher/ruxbase/actions/runs/48640552053), `pull_request_target` on head `879a906f` | The workflow started (policy works) but step "Mint statuses-only App token" failed with `HTTPError`; later steps skipped and no status was posted (fail closed, PR stayed blocked). Preserved as evidence. |
| 2026-12-10 ~21:00 | Owner ran the local read-only diagnostic (`governance/pr86/diagnose-app-token.py`) | App authentication HTTP 200, repository installation HTTP 200 (installation 191379953), statuses:write token HTTP 201. The owner then re-saved the verified key as the `agent-certification` environment secret and confirmed `AGENT_CERT_APP_ID`. No key, JWT or token was shared or printed. |
| 2026-12-10 21:00 | [Run 48646420825](https://github.com/AbdullahZaher/ruxbase/actions/runs/48646420825), `pull_request_target` on head `cad299af` (no evidence yet) | Negative test passed. The workflow started, minted the statuses-only App token and published `agent-certification` = `failure` ("no evidence commits under certification/pr-86/ on top of the candidate") as `ruxbase-certification-gate[bot]`. Ruleset 27761929 was byte-identical before and after (`updated_at` 2026-12-10T20:07:23.724Z). |

The positive test (an App-posted `success` after valid A11 evidence) cannot be recorded in this file: a later commit here would change the certified candidate and invalidate the evidence. Its run ID and the verified status identity are recorded in this PR's description instead.

## Known deviations and follow-ups

- `dev (macos-latest)` is not a required check. Restore it once macOS runners are reliable. The release preflight still requires every CI job, including macOS, on the exact post-merge run.
- Live gate verification: the negative test is in the log above; the positive test is recorded in the description of the PR that adds this file.
- Open low findings from the A11 rounds: report heuristics are structural, the release comment is tied to the A11 report by checksum only, the verdict regex is quadratic on pathological input and the gate job has no `timeout-minutes`, and `core/` and `ui/` are not on the critical-path list.
- The critical-path patterns in `scripts/agent_certification_gate.py` are matched case-sensitively (`fnmatch` on Linux), so `*migration*` does not match this file's upper-case name. This PR only adds one documentation file and is therefore classified non-critical, which required a single primary A11 record and no secondary one. Follow-up hardening: match the patterns case-insensitively.
- The first live run on a `wave/*` base is unobserved: the key environment is restricted to `main`.
