# A11 secondary assessment, PR #84 (security and evidence integrity)

## Candidate and provenance

- Candidate commit: d30f578452266ed661b26b3dbfb94a88118b017a
- Candidate tree: a059a4490b8c8fcc1c13e2491db8b0efb338892d (verified with git rev-parse on a fresh clone)
- Merge-base with main: c2175456b20f6fccfaada456947544f5f802b3d8
- Branch: docs/solo-maintainer-agent-certification-2026-12-10; the live PR head equals the candidate (no evidence commits yet).
- Role: secondary, read-only, separately invoked agent (session claude-code-subagent/A11-secondary/pr84/d30f578). Implementer sessions named by the caller: session_01U3tTEyMyANzoSsaAzpoUpf and the owner-authored commits d16c8787 and d561e33e. I did not write, fix, comment on or configure anything; my only writes are these two report files and scratch probes under /tmp/a11-s7-probes.
- Scope: critical (changes to .github/, scripts/, release docs, AGENTS.md and the policy document). Categories: CI workflow with secret access, release publication gate, evidence-integrity gate, governance policy.
- Earlier reviews under /mnt/project-files/governance/pr84/history-* were read; each earlier finding was re-checked against this commit independently (see Findings).

## Files inspected (all 17 changed relative to the merge-base, read in full)

.github/pull_request_template.md, .github/workflows/agent-certification.yml, .github/workflows/release.yaml, AGENTS.md, MASTER-CHECKLIST.md, MASTER-ROADMAP.md, docs/BRANCH-STRATEGY.md, docs/operations/UPSTREAM-MAINTAINER-RUNBOOK.md, docs/releases/RELEASE-PROCESS.md, docs/roadmap/AI-EXECUTION-PROTOCOL.md, docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md, scripts/agent_certification_gate.py, scripts/github_app_token.py, scripts/release_publication_gate.py, scripts/test_agent_certification_gate.py, scripts/test_github_app_token.py, scripts/test_release_publication_gate.py.

## Evidence verified

- Key handling: only the mint step reads the App ID variable and key secret. The job needs the environment agent-certification, which is restricted to main, and pull_request_target evaluates against the base ref. The workflow definition comes from the base branch, scripts are checked out from the default branch (sparse, no persisted credentials), and the Python is run with -I. For wave/* bases the environment policy would refuse the job, which fails closed and is now disclosed. No PR-controlled value is interpolated into a shell command: the only expression inside a run block is a numeric exit code written by the workflow itself; head SHA, PR number and URL arrive through env.
- Token scope: github_app_token.py requests statuses:write for the single repository, then rejects any response whose permissions include statuses other than write or any non-read extra permission. The token is masked before it is placed in GITHUB_ENV and revoked in an always-run step. The key goes through a 0600 temporary file to openssl and is never printed; failures print only the exception type.
- App token presence in the gate step: APP_TOKEN is in the environment of the step that parses untrusted JSON, but the code is default-branch code that does no exec, eval or shell interpolation of that data. No path to disclosure was found.
- Status integrity: the status is posted to the event head SHA, the gate fails if the PR head differs at start or at the final re-check, and the ruleset (once configured) pins the App integration ID, so a PR workflow posting as GitHub Actions does not satisfy it. SHA-scoped status reuse after retarget or head sharing is disclosed in the policy.
- Candidate logic: candidate is the newest commit not limited to this PR's evidence directory (rename sources counted, 300-file cap treated as non-evidence). Head must be a strict descendant, the post-candidate compare must be added files only under the PR directory, and an exact tree comparison (certification directory excepted) removes the dependence on API file-list limits. Merge commits, empty commits and renames out of certification/ were probed and fail closed or are caught.
- Record validation: schema, kind, PR, exact commit, tree and base, A11 identity, independence flags, implementer session exclusion, case-folded distinct sessions across roles, invocation time bounded by candidate commit time, evidence and report checksums against committed bytes, stray evidence rejection, critical-scope classification with a required secondary record, failed tests accepted only with a linked low or info non-mandatory finding.
- Release preflight: separate owner comments, authorization strictly later than certification, certification after merge, report path confined to the release PR directory with a checksum match at the merge commit, App login and configured App ID pinning, ruleset integration ID and strict policy, tree equality between merge commit and gated PR head. The removal of the auditor-account check and of the minimum approval count is consistent with the documentation, which states plainly that agent authorship cannot be proven from an owner-posted comment.
- Live observations (separate from the candidate, see A11-S7-5): ruleset 27761929 read via the API shows required_approving_review_count 1, strict policy false, no agent-certification rule, no bypass actors, updated 2026-12-10T18:41:11Z. Environment, variable and App settings could not be read (proxy refuses those paths).

## Tests

- python3 -m unittest discover -s scripts -p 'test_*.py' in the fresh clone: 105 tests, all OK.
- Fake-API probes in /tmp/a11-s7-probes/probes.py reuse the repository fixture and exercise the real gate code. Baseline accepted. Verdict-block variants (lowercase, PASS followed by HOLD, Not a PASS, FAILED token) rejected; bold PASS and a PASS line followed by prose accepted as documented. Failed-test linking accepted only for a low, non-mandatory, existing finding. Critical scope without classification or without a secondary record rejected; two distinct sessions accepted; the same session differing only by case rejected. Rename from certification/, head tree drift, top-level mode-only change after the candidate and stray evidence file all rejected. A quoted earlier prose hold in the report body is rejected (fail closed, A11-S7-2). A timing probe showed quadratic regex cost (A11-S7-1).

## Findings

- A11-S7-1 (low, not mandatory, open): the verdict-line regex starts with a character class that includes whitespace and newlines and is applied at every line start, so run time is quadratic in blank-line runs (20k newlines 2s, 80k newlines 26s, extrapolating to hours near the 1 MB contents-API ceiling). A same-repository pusher could stall the gate job (no timeout-minutes set), burning Actions minutes; the status stays pending, so the requirement remains unmet and the next push cancels it. Fail closed, not a bypass.
- A11-S7-2 (info, open): any report text before or inside the Verdict section matching the word verdict followed within five non-word characters by HOLD or REQUEST_CHANGES is rejected, including innocent quotations of earlier rounds. Fail closed and undocumented; authors must avoid such phrasing.
- A11-S7-3 (info, open): the policy sentence says no test failed and a later sentence admits a failed test linked to a low or info finding; the code implements the latter. Wording only.
- A11-S7-4 (info, open): accurately disclosed or inherent heuristics remain: records and comments are self-asserted by the single owner account, release preflight ties the owner-posted comment to the committed report by checksum only, critical path patterns omit core Go and ui sources, a cancelled run can post a failure on a head, PR base.sha can be stale for the base field, the first live run on a wave/* base is unobserved.
- A11-S7-5 (info, open, live settings, does not bear on the candidate verdict): ruleset 27761929 is at 1 approval, strict false and has no agent-certification requirement, which is the documented pre-bootstrap state; the owner-reported App, environment and variables are unverified by me.
- A11-S7-6 (info, resolved): the earlier findings were checked independently at this commit and are fixed or disclosed: status spoofing by Actions, 300-file truncation, renames, head race and late re-check, path quoting, key exposure to base-branch scripts, private App lookup, fork griefing, verdict heuristics (now an exact first-line rule with JSON authoritative), bootstrap order and risk-window wording, wave/* environment note, and the doc and preflight carry-overs.

## Limitations

- Live GitHub behaviour (pull_request_target event policy, environment branch policy evaluated against the base ref, App permissions and installation, ruleset pin) was not exercised; probes use fake API data and the repository tests.
- I cannot read repository variables, environments or App configuration; the owner's statements about them are unverified.
- The evidence is committed by the sole owner account; neither this report nor the gate can prove that an agent rather than a person wrote it.
- This assessment shares an underlying model family with the implementing session, so independence is role-based only.
- The App private key, token minting against the real API and the openssl signing path were covered only by the existing unit test, not by a live mint.

## Verdict

PASS

Scope: exact candidate d30f578452266ed661b26b3dbfb94a88118b017a with tree a059a4490b8c8fcc1c13e2491db8b0efb338892d. No mandatory issue was found in the code or documentation; the low and info items above are non-mandatory. Live settings and bootstrap execution are outside this verdict and remain the owner's responsibility.
