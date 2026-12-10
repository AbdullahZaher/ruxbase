# A11 primary engineering certification report - PR #84

Pull request #84, "Governance: adopt solo-maintainer agent-based certification", branch
`docs/solo-maintainer-agent-certification-2026-12-10`.

- Candidate commit: `d30f578452266ed661b26b3dbfb94a88118b017a`
- Candidate tree: `a059a4490b8c8fcc1c13e2491db8b0efb338892d` (verified with `git rev-parse HEAD^{tree}` on a fresh clone)
- Merge-base with `main`: `c2175456b20f6fccfaada456947544f5f802b3d8` (verified with `git merge-base`; also the current tip of `main`, so the branch is up to date)
- Live PR head at review time: `d30f578452266ed661b26b3dbfb94a88118b017a` (GET `pulls/84`), state open, base `main`
- Review time: 2026-12-10, roughly 18:45Z to 18:55Z

## Provenance and role separation

I am A11, invoked as a separate read-only certification subagent (model claude-opus-5-5, session label
`claude-code-subagent/A11-primary/pr84/d30f578`). I did not write, fix or suggest any commit in this
candidate. The implementing sessions are `session_01U3tTEyMyANzoSsaAzpoUpf` (commits bf8a1c1 through
d30f578, which carry that Claude-Session trailer) and the owner-authored documentation commits
(5fe2fae through d16c8787). My only writes are this report, its JSON record, and scratch probes in
`/tmp/a11-p7-probes`. I cloned fresh into `/tmp/a11-p7-src`, did not modify the clone (clean
`git status`), and used only GET requests against the GitHub REST API. I did not comment, review,
push or change settings. Earlier review rounds under `governance/pr84/history-*` were read only to
know which findings to re-check; every judgement below is from the code at the candidate commit.

## Scope

Critical scope: the candidate changes `.github/` workflows, `scripts/`, `AGENTS.md`, release docs and
the certification policy itself. Categories: governance policy, CI/workflow security, GitHub App
credential handling, certification evidence gate, release publication preflight, documentation
consistency.

## Files inspected (all 17 changed relative to the merge-base, each read in full)

- `.github/pull_request_template.md`
- `.github/workflows/agent-certification.yml`
- `.github/workflows/release.yaml`
- `AGENTS.md`
- `MASTER-CHECKLIST.md`
- `MASTER-ROADMAP.md`
- `docs/BRANCH-STRATEGY.md`
- `docs/operations/UPSTREAM-MAINTAINER-RUNBOOK.md`
- `docs/releases/RELEASE-PROCESS.md`
- `docs/roadmap/AI-EXECUTION-PROTOCOL.md`
- `docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md`
- `scripts/agent_certification_gate.py` (sha256 3430f29e9af083921e2b0c58af104380e59998dfcd4f236aa9fcb04efe1a707a)
- `scripts/github_app_token.py` (sha256 7880bde424bbafc7af296449198b992590f2572961d5cf43f4ce8151a3d71943)
- `scripts/release_publication_gate.py` (sha256 0cd62d0eaa093ff05e4045cb88be240379d61bc7faa89232bb9c1db8c0446b48)
- `scripts/test_agent_certification_gate.py`
- `scripts/test_github_app_token.py`
- `scripts/test_release_publication_gate.py`

Also read for context (unchanged): `.github/workflows/ci.yml` (confirms `python3 -m unittest discover -s scripts -p 'test_*.py'` runs in required CI, line 70), the unchanged remainder of `scripts/release_publication_gate.py`, and the history reports. No file was deleted by the candidate; historic rows (for example the MASTER-CHECKLIST PR #63 approval by `vibress`) are kept and relabelled as historical rather than rewritten.

Workflow file sha256: `.github/workflows/agent-certification.yml` 936976282deca6ebacfbd2aedd07d39595233f56c6aa396d4feb62fcefb8ebe4.

## What I verified in the code

Key handling and trust boundary. `agent-certification.yml` runs on `pull_request_target` for bases
`main` and `wave/*`, has `permissions: {}` at top level, skips fork PRs at job level, and checks out
only `scripts` from `github.event.repository.default_branch` with `persist-credentials: false`. No PR
code is checked out or executed. The App key enters only the mint step via env, `github_app_token.py`
signs a 9-minute RS256 JWT with openssl from a 0600 temp file, requests an installation token scoped to
this repository with `statuses: write`, and rejects any returned token that carries any permission
other than `statuses: write` plus read-only extras. The token is masked, used for pending/final status
posts, and revoked in an `always()` step. The gate script itself only reads through `gh api` with the
workflow token (`contents: read`, `pull-requests: read`).

Untrusted interpolation. The only `${{ }}` expressions in `run:` blocks are `steps.gate.outputs.code`
(an exit status written by the trusted step). PR number, head SHA and run URL go through env. The
failure description comes from the gate's JSON reason (which can contain attacker-chosen file names)
but is passed as a quoted shell variable to `gh api -f`, so it cannot inject commands.

Status spoofing and reuse. The ruleset pin to the App's integration ID (documented as the migration
target) is what stops a PR workflow posting `agent-certification` as GitHub Actions. The workflow posts
`pending` on the exact head before evaluating, which closes the reuse window once a run starts; the
`edited` trigger re-runs on retargeting. The remaining SHA-scoped reuse case (a run that never posts)
is accurately disclosed.

Candidate, tree and compare logic. The candidate is the newest PR commit whose own file list is not
entirely inside `certification/pr-<N>/` (lists at or above the 300-file cap never count as evidence).
Head must be `ahead` of the candidate, the post-candidate compare must contain only `added` files in
this PR's evidence directory, and an exact top-level and `certification/` subtree comparison of the
candidate and head trees must agree except for `pr-<N>`, which must not exist in the candidate. This
is independent of API list truncation. Rename sources count both for coverage and for critical-path
classification. Commit and file listing paginate; PRs above 250 commits cannot reach the head and fail.
The head is checked against the event SHA at the start and re-read at the end. Merge commits in the
evidence tail cannot carry code because of the exact tree comparison.

Record and report validation. All schema fields documented in the policy are enforced; findings rated
high or critical count as mandatory regardless of the flag; JSON verdict must be PASS; a failed test is
accepted only when it names a low or info, non-mandatory finding in the same record; at least one test
must pass; `invoked_at` must fall between the candidate committer date and now; sessions and report
checksums must be distinct across records; every evidence file must be referenced; critical paths force
`scope.critical` on every record and a `secondary` record. The report checks are structural (length,
commit and tree present, section words present, one ASCII Verdict section whose first line is exactly
PASS and which contains no other verdict token, no line elsewhere that states a non-PASS verdict). The policy now
says plainly that the gate does not interpret report prose and that the JSON is authoritative, which
matches the code.

Release preflight. `release_publication_gate.py` requires the current `main` head as the release commit,
immutable releases, separate certification and authorization comments by the owner account with the
authorization strictly later, the exact merge of the release-preparation PR, merge tree equal to the
gated PR head tree, a committed report under that PR's evidence directory matching the comment's
checksum, a latest `agent-certification` status of `success` created by `<configured slug>[bot]` on the
PR head, a `main` ruleset that requires that context with the configured integration ID and strict
up-to-date checks, a successful post-merge `ci.yml` push run with every required job, no pre-existing
release for the tag, and (on publication) an annotated tag that GitHub verifies as signed and that
points at the exact commit. `release.yaml` keeps its owner-only actor guard and reads the App slug and
ID from repository variables; missing values fail closed.

Governance reconciliation. AGENTS.md, BRANCH-STRATEGY, AI-EXECUTION-PROTOCOL, MASTER-ROADMAP,
MASTER-CHECKLIST, UPSTREAM-MAINTAINER-RUNBOOK, RELEASE-PROCESS and the PR template all state the same
model: second human optional, independently invoked A11 agent certification, owner as separate final
authority for merge, qualification, release and deployment, no impersonation, no bypass, protected PRs
and mandatory CI preserved. Each document conditions the new required status on completion of the
ruleset migration.

Bootstrap. The four-step order is feasible: the gate cannot run on `pull_request_target` until merged,
the branch is up to date with `main`, and the risk window is now correctly placed inside step 3 with a
zero-window alternative described. That alternative relies on the owner posting the App status by hand,
which the policy records as the owner's own authority.

## Tests

1. `python3 -m unittest discover -s scripts -p 'test_*.py'` in the fresh clone: 105 tests, OK
   (one harmless ResourceWarning from the App token test). Outcome: pass.
2. Fake-API probe suite `/tmp/a11-p7-probes/probes.py` (outside the repository, imports the candidate
   modules and the candidate test fakes, monkeypatches the App token HTTP layer): 47 probes, all behaved
   as documented. Outcome: pass. Highlights:
   - Rejected as documented: failed test linked to a medium, a mandatory, a missing or no finding; no
     passing test; Verdict first line `PASS after the listed fixes land`; HOLD or NOT PASS in the Verdict
     body; two Verdict headings; non-ASCII Verdict body; an earlier line stating a non-PASS verdict;
     report without the tree; head tree differing outside `certification/`; other PR evidence added;
     unreferenced evidence file; evidence blob above 1 MB; head moving mid-run; expected head mismatch;
     rename out of `scripts/` without critical classification; rename source not inspected;
     post-candidate evidence file with status other than added; invoked_at before the candidate commit;
     secondary record from the same session; a non-PASS JSON verdict; certification reference into another
     PR's directory.
   - Accepted as documented: complete record; failed test linked to a low, non-mandatory finding;
     150-commit PR across two pages; qualifier prose under a sub-heading or in lowercase after a PASS
     first line (the policy says prose is not interpreted).
   - Release preflight: rejected a status created by `github-actions[bot]`, a newer failure status, an
     unpinned ruleset requirement, an authorization in the same second as the certification, a checksum
     mismatch, a report path in another PR's directory, a merge tree differing from the gated head tree,
     an unverified tag, immutable releases off, and unset App slug or ID. A comment whose agent session
     differs from the committed record was accepted, consistent with the documented limitation that the
     preflight checks only path and checksum (finding A11-P7-1).
   - App token: narrow statuses-write token accepted; a token with contents write or without statuses
     rejected.
   - Static workflow checks: no untrusted event fields interpolated; default-branch checkout with
     credentials not persisted.
3. Live read-only API checks (GET): ruleset 27761929, PR 84 head and state, combined status and check
   runs for the candidate, `main` tip. Outcome: pass (observations recorded below). App, environment and
   Actions variables endpoints returned 403 through the session proxy and were not verified.

## Findings

- A11-P7-1 (low, not mandatory, open): the release preflight ties the owner-posted certification comment
  to the committed A11 report only by path prefix and SHA-256. It does not confirm the file is the
  `report.path` of a gate-validated JSON record, nor cross-check the comment's agent, session or result
  fields against the committed record. RELEASE-PROCESS discloses that the preflight does not re-read the
  report content, and the gate status on the PR head covers the committed records, so the gap is
  bounded. Carried from A11-P6-4. Probe R12 shows the documented behaviour.
- A11-P7-2 (info, not mandatory, open): the policy's gate paragraph says "at least one independently
  executed test passed and none failed" and two sentences later allows a failed test linked to a low or
  info, non-mandatory finding. The code implements the second sentence. Wording inconsistency only.
- A11-P7-3 (info, not mandatory, open): the report checks remain structural heuristics (section names by
  substring, Verdict body ends at the next heading of any level, prose qualifiers not interpreted). The
  checks also err in the fail-closed direction: a report that merely quotes a non-PASS verdict phrase while describing the gate is rejected. The policy now describes them accurately and makes the JSON authoritative, so the earlier overstatement
  (A11-P6-1) is resolved; the heuristic itself is a disclosed limit, not a defect.
- A11-P7-4 (info, not mandatory, open): disclosed residuals re-verified as accurately described and fail
  closed where it matters: SHA-scoped status reuse when a run cannot post; self-asserted records committed
  by the owner account; App token present in the job env while the trusted gate parses untrusted JSON
  (no execution path); candidate committer date is author-settable, so the `invoked_at` lower bound is
  weak; configured App slug and ID are not cross-checked against each other (a mismatch fails closed);
  critical patterns do not cover `core/` or `ui/` source generally; wave PRs may get no status if the
  main-only environment is evaluated against a wave base (now disclosed, resolving A11-P6-3).
- A11-P7-5 (info, not mandatory, resolved): verified fixed at this commit: bootstrap risk window placed
  correctly inside step 3 with a zero-window alternative (A11-P6-2, A11-P5-3); prose word-list replaced
  by an exact first-line rule with accurate documentation (A11-P6-1); wave environment behaviour
  disclosed (A11-P6-3); earlier fixes still hold (App-pinned status, exact tree comparison, file-list cap
  guards, rename handling, head race re-checks, path quoting, default-branch-only key handling, verified
  statuses-only token, fork skip, no untrusted interpolation, fail-closed exception handling, configured
  App ID pinning in the preflight).
- A11-P7-L1 (info, not mandatory, open; LIVE SETTING, not candidate code, does not bear on the candidate
  verdict): ruleset 27761929 updated 2026-12-10T18:41:11.628Z is active on `main` and `wave/*`, with
  `required_approving_review_count: 1`, review thread resolution required, ten required CI contexts,
  `strict_required_status_checks_policy: false`, no `agent-certification` requirement, deletion and
  non-fast-forward rules, and `bypass_actors: []` as returned to this token. This is the documented
  pre-bootstrap state. The ruleset also has `require_extra_approval_for_unattributed_changes: true` and
  allows merge, squash and rebase; the owner should confirm during step 3 that the first setting does not
  still demand an approval at 0 required approvals. `main` has not moved since 2026-12-04, so nothing was
  merged during any earlier window. CI check runs on the candidate were still in progress at review time.

No finding is mandatory, and no finding is rated high or critical.

## Limitations

- The GitHub App (reported ID 6154532, slug ruxbase-certification-gate), the `agent-certification`
  environment and its deployment-branch policy, the Actions event policy and the repository variables
  could not be read (HTTP 403 through the session proxy). Their existence and configuration are unverified.
- The workflow has never run live (it cannot until merged), so the `pull_request_target` environment
  evaluation, status creator login, token permissions as returned by GitHub, and cancellation behaviour
  were judged from documentation and code, not observed.
- `bypass_actors` may be redacted for a non-admin token; an empty list here is not proof.
- Mandatory CI on the candidate had not finished when I reviewed it; I did not judge CI results.
- Probes use fake API responses modelled on GitHub's documented shapes; real API edge cases (for example
  merge-commit file lists) may differ.
- I share a model family with the implementing session; independence rests on separate invocation and
  read-only operation, not on a different model.
- The gate cannot prove agent authorship of records committed by the owner account; this is an inherent
  solo-account limit and is disclosed in the policy.

## Verdict

PASS
Scope: candidate code and documentation at commit d30f578452266ed661b26b3dbfb94a88118b017a, tree a059a4490b8c8fcc1c13e2491db8b0efb338892d, against base c2175456b20f6fccfaada456947544f5f802b3d8. This is agent technical certification only, not owner authorization, not live gate enforcement and not release qualification.
