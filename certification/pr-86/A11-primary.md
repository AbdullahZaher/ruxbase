# A11 primary certification report - PR #86

Role: A11 primary assessor. Read-only. Independently invoked; no participation in authoring the candidate.

| Item | Value |
| --- | --- |
| Pull request | AbdullahZaher/ruxbase #86, branch `claude/project-thread-njjggj` into `main` |
| Candidate commit | `9f477aa3323db3b012193ef34ff4b3d88896a64f` (committed 2026-12-10T21:01:43Z) |
| Candidate tree | `589f2426f46d80fca8baa97550e8442552cab48e` |
| Merge-base (base) | `3f2dbc6201ddcd782d9cf2cf774aea9d5d259992` (ancestor of the candidate, confirmed with git) |
| Agent | A11, model claude-sonnet-5-5, session `claude-code-subagent/A11-primary/pr86/9f477aa` |
| Invoked at | 2026-12-10T21:02:36Z (later than the candidate commit time) |
| Implementer session named by the caller | `session_01U3tTEyMyANzoSsaAzpoUpf` (not this session) |

## Inspected source

Working copy: `git clone --no-checkout /home/claude/ruxbase /tmp/a11-pr86/clone`, then `git checkout 9f477aa3323db3b012193ef34ff4b3d88896a64f`. Nothing was written inside `/home/claude/ruxbase`.

- `git rev-parse HEAD HEAD^{tree}` returned `9f477aa3323db3b012193ef34ff4b3d88896a64f` and `589f2426f46d80fca8baa97550e8442552cab48e`, equal to the SHAs given.
- `git merge-base --is-ancestor 3f2dbc62... HEAD` succeeded and `git merge-base 3f2dbc62... HEAD` returned `3f2dbc6201ddcd782d9cf2cf774aea9d5d259992`.
- `git diff --name-status <base> HEAD` returned exactly one line: `A docs/roadmap/SOLO-MAINTAINER-MIGRATION-RECORD.md` (42 lines, 5149 bytes). GitHub agrees: `pulls/86/files` lists that one added file, `changed_files` is 1.
- Four commits sit on the base: c924646b, 879a906f, cad299af, 9f477aa3 (all docs commits touching only that file, by the same implementing author).
- Files read in full: the new document, `docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md`, `AGENTS.md`, `scripts/agent_certification_gate.py`, `.github/workflows/agent-certification.yml`, and `certification/pr-84/A11-primary.json` (format reference and the PR #84 evidence the document cites). The PR #84 secondary record and both PR #84 reports were parsed or searched for the specific values the new document relies on, not read end to end.

## Scope decision

Gate arithmetic: `is_critical_path("docs/roadmap/SOLO-MAINTAINER-MIGRATION-RECORD.md")` returns False, no critical pattern matches, so `critical_paths` is empty for this candidate.

Judgment on substance: the change is documentation only. It adds no code, workflow, script, policy text, ruleset change, permission, dependency or release document, grants no authority (the first paragraph says it authorizes no merge, qualification, release or deployment), contains no secret or private data (see below), and every material state claim in it was checked against live read-only API data. Its subject is governance, but it records state; it does not change any control. I therefore judge it not critical in nature, and I set scope.critical to false. One honest caveat: the gate classifies it non-critical only because of a case-sensitivity gap in the classifier that the document itself discloses (see Evidence, item 7 and finding A11-P86-3). My non-critical call does not depend on that gap; it rests on the points above. If the owner prefers belt and braces for a security-flavoured record, a secondary assessment is permitted but I do not consider it required.

## Evidence checked

All GitHub access was GET only, through `gh api repos/AbdullahZaher/ruxbase/...`, at about 21:03Z to 21:08Z on 2026-12-10.

1. Ruleset 27761929 (`gh api repos/AbdullahZaher/ruxbase/rulesets/27761929`). Returned: name `branch-governance-main-and-waves`, enforcement `active`, `bypass_actors: []`, `current_user_can_bypass: "never"`, conditions include `refs/heads/main` and `refs/heads/wave/*`, `updated_at` 2026-12-10T20:07:23.724Z. Rules: `deletion`; `non_fast_forward`; `required_status_checks` with `strict_required_status_checks_policy: true` and ten contexts: build, dev (ubuntu-latest), dev (windows-latest), lint, release-snapshot, sdk, test (17), test (18), ui, and `agent-certification` with `integration_id: 6154532`; `pull_request` with `required_approving_review_count: 0` and `required_review_thread_resolution: true` (also `dismiss_stale_reviews_on_push: true`, not mentioned in the document). `dev (macos-latest)` is absent. `gh api repos/.../rulesets` lists only this one ruleset, and `gh api repos/.../rules/branches/main` shows the same four rule types all from ruleset 27761929. Classic branch protection on main returns 404. Every ruleset statement in the document matches, including the unchanged `updated_at`.

2. Run 48636412775 (`actions/runs/48636412775`). Event `pull_request_target`, head_sha `c924646b3d974509de6e4b1b4ae92c53a66a3507`, status completed, conclusion `startup_failure`, created 2026-12-10T20:08:29Z, workflow path `.github/workflows/agent-certification.yml`. `actions/runs/48636412775/jobs` returned `total_count: 0` (no job started). `commits/c924646b.../statuses` returned an empty list (no status posted). Matches the document row, except the cause (the Actions event policy annotation), which I could not read: the run's check suite has zero check runs. That cause is owner-reported.

3. Run 48640552053. Event `pull_request_target`, head_sha `879a906f946a0e3c0e5043899560457d6b2e84bc`, conclusion `failure`, created 20:29:34Z. One job `gate`: steps 1 and 2 success, step 3 "Mint statuses-only App token" failure, steps 4 to 7 skipped. The job log contains `agent-certification App token: FAIL (HTTPError)` and a single error annotation "Process completed with exit code 1". No statuses exist on 879a906f. Matches the document (failed step, HTTPError, later steps skipped, no status, fail closed).

4. Run 48646420825. Event `pull_request_target`, head_sha `cad299af63ff08e635030b43d446428c11188a94`, created 21:00:35Z, conclusion `failure`. Job `gate`: mint step success, "Mark the exact head pending" success, "Validate A11 certification evidence" failure, "Publish result on the exact head" success, "Revoke App token" success. The log shows `{"pr": 86, "result": "FAIL", "reason": "GateError: no evidence commits under certification/pr-86/ on top of the candidate"}`. The run conclusion is `failure` by design (the gate step exits non-zero); the document calls this "Negative test passed", meaning the expected outcome occurred.

5. Statuses on cad299af (`commits/cad299af.../statuses`): `agent-certification` pending at 21:00:45Z, "Validating A11 agent certification evidence", and `agent-certification` failure at 21:00:48Z, description `GateError: no evidence commits under certification/pr-86/ on top of the candidate`, both with creator login `ruxbase-certification-gate[bot]` (type Bot) and target URL run 48646420825. The document quotes the description without the `GateError: ` prefix. The candidate 9f477aa itself carries the same pending and failure pair from a fourth run, 48646670960, at 21:02:07Z to 21:02:09Z; the document does not claim anything about it, and that outcome is expected for a candidate with no evidence yet.

6. PR #84 and its evidence. `pulls/84`: state closed, merged true, merged_at 2026-12-10T20:05:36Z, merge_commit_sha `3f2dbc6201ddcd782d9cf2cf774aea9d5d259992`. `commits/3f2dbc62...` has parents c2175456 and d01c27e7. `branches/main` is 3f2dbc62, the base of this PR. In the repository at the base, `certification/pr-84/A11-primary.json` and `A11-secondary.json` both record verdict PASS for candidate `84ecb8614c68cc3c0e9f8d33bc3ed611cabe1614`, matching "A11 primary and secondary PASS records for candidate 84ecb861". The earlier A11 secondary record for PR #84 also states the ruleset was updated 19:36:16Z, which independently corroborates the document's 19:36 macOS-check removal time.

7. Case-sensitive matching claim, reproduced with `python3 -I` importing `agent_certification_gate` from the clone. `fnmatch('docs/roadmap/SOLO-MAINTAINER-MIGRATION-RECORD.md', '*migration*')` returned False; `fnmatchcase` also False; the lower-cased path returned True. Patterns matching the path: none. `is_critical_path` on the path: False. For contrast, `docs/migration-guide.md` returned True and `docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md` returned True. The document's statement is exactly right.

8. Carried low findings quoted by the document. `grep -c timeout-minutes .github/workflows/agent-certification.yml` returned 0. `VERDICT_LINE_RE.findall` on a `## Verdict` heading followed by blank lines took 0.089 s, 0.344 s and 1.353 s for 2000, 4000 and 8000 blank lines (about four times per doubling), consistent with the quadratic claim. `CRITICAL_PATTERNS` contains `ui/package.json` but no `core/` or `ui/` directory pattern. The release-comment checksum tie is the earlier A11 finding A11-P8-8 in `certification/pr-84/A11-primary.json`. All consistent with the document. The only branches in the repository are main and the PR branch, so a first run on a `wave/*` base is indeed unobserved.

9. "Main carried only the PR rule and mandatory CI between 18:59 and 20:07 ... Only #84 merged in that period." `git`/API history shows main moved from c2175456 (2026-12-04) to 3f2dbc62 (2026-12-10T20:05:35Z) with exactly one first-parent step, the #84 merge commit. So exactly one merge commit landed on main in the window (and none in the unplanned 17:14 to 18:41 zero-approval window either). However `pulls/85` (a second pull request from the same branch, head d01c27e7, identical to #84's head, `merged_by` null) is also shown by GitHub as merged at 20:05:38Z with merge commit 3f2dbc62. It is a duplicate that GitHub marked merged with the same merge; no second change reached main. The sentence is correct about content and imprecise about pull request count (finding A11-P86-1).

10. Secret and privacy scan of the document: searched for private-key headers, `ghp_`/`gho_`/`ghs_`/`ghu_`/`github_pat_`, JWT-shaped `eyJ` strings, cloud key prefixes, long base64 or hex runs, and non-ASCII bytes. Hits were only the words "token", "secret" and "key" in prose describing controls. The numeric identifiers present are the public App ID 6154532, ruleset ID 27761929, three run IDs and an installation ID (191379953), none of which is a credential. No key material, JWT, token or personal data appears. No trailing whitespace, no non-ASCII.

11. Links. The relative link `SOLO-MAINTAINER-CERTIFICATION.md` resolves to an existing file in the same directory. The three run URLs use exactly the run IDs in their labels and resolve to real runs of this repository (items 2 to 4). The local path `governance/pr86/diagnose-app-token.py` is not in the repository (`git ls-files` finds only an unrelated `graphify-diagnose.json`); it is a reference to an owner-local file.

12. Consistency with policy and gate. The document's account of the bootstrap matches the policy's steps and risk window, the workflow step names it cites exist verbatim in the workflow, the claim that a later commit would invalidate certified evidence matches the gate's candidate and evidence-only-tail rules, and "single primary record, no secondary" matches the gate for a non-critical change.

## Tests

Executed independently in the clone at the candidate (Python 3.13.18):

- `python3 -m unittest discover -s scripts -p 'test_*.py'` ran 111 tests in 0.807 s and ended `OK`. It printed one `SyntaxWarning: invalid escape sequence '\u'` from `scripts/test_agent_certification_gate.py` line 318; this is the already known info finding A11-P8-4 from PR #84, unchanged by this candidate. The gate's own error output line (`"reason": "OSError: network down"`) is a test fixture, not a failure.
- `cd scripts && python3 -m unittest test_agent_certification_gate test_github_app_token` ran 44 tests, `OK`.
- `python3 -I` reproduction of the fnmatch case-sensitivity claim (item 7): matches the document.
- `python3 -I` timing of the verdict regex and a `grep -c timeout-minutes` count (item 8): matches the document.
- Read-only GitHub API verification of the ruleset, runs, jobs, statuses, PRs and history (items 1 to 6, 9): matches the document except for the small imprecisions in findings A11-P86-1 and A11-P86-4.

Not run: any Go, UI, integration or soak tests (documentation-only candidate, no runtime code touched); the positive live gate test (an App-posted success needs committed A11 evidence on a PR head, which cannot exist on the candidate itself and is not part of this document); an automated Markdown renderer or link crawler (links were checked by hand and by API as in item 11).

## Findings

No critical, high or mandatory finding. All findings below are informational and non-mandatory.

- A11-P86-1 (info): The sentence "Only #84 merged in that period" omits pull request #85, which GitHub also reports as merged at 20:05:38Z (same head d01c27e7 as #84, `merged_by` null, merge commit 3f2dbc62). The substance holds: one merge commit reached main. Suggest rewording to name the single merge commit 3f2dbc62 and mention the duplicate #85. The document also does not say that nothing merged during the earlier unplanned 17:14 to 18:41 zero-approval window; the history shows nothing did.
- A11-P86-2 (info): Lines 34 and 39 say the positive-test run ID and verified status identity are recorded in the description of this PR. The description currently holds only a placeholder ("to be recorded here as it happens"), and a PR description is editable and not versioned. The forward reference is honest today but is not evidence until the owner writes it, so the positive test is unverified by this record.
- A11-P86-3 (info): The non-critical classification of this file relies on the case-sensitive `fnmatch` gap the document discloses (a case-insensitive `*migration*` would classify it critical). I reproduced the gap. The disclosed follow-up hardening is sound. My own scope judgment (not critical) does not depend on it.
- A11-P86-4 (info): Minor wording imprecision: the quoted status description omits the real `GateError: ` prefix, and "Negative test passed" is not accompanied by the fact that the run's own conclusion is `failure` by design. The `governance/pr86/diagnose-app-token.py` script named in the log is not in the repository and was not inspected.
- A11-P86-5 (info): Carried low items quoted by the document were re-confirmed and are unchanged by this candidate (no `timeout-minutes` on the gate job, quadratic verdict regex, `core/` and `ui/` not critical paths, SyntaxWarning in the test file). They are already disclosed as known deviations.

## Limitations

Owner-reported and not verified by me:

- The timeline events at 17:14 (unplanned drop to 0 approvals), 18:41 (restore to 1), 18:59 (set to 0, strict on) and the 19:36 and 20:07 changes as owner actions. The ruleset history endpoint returned 403. Only two times are corroborated: 19:36:16Z (earlier A11 PR #84 secondary record) and 20:07:23.724Z (`updated_at`).
- The Actions event policy: its existence, its targeted scope for `.github/workflows/agent-certification.yml`, the time it was set, and the annotation text for the startup failure. The Actions permissions API is blocked by the proxy and the first run has no readable check-run annotation. The causal story (policy block, then policy set, then run starts) is consistent with the runs I observed but is not proven by me.
- The local diagnostic: its HTTP results, the installation ID, the secret re-save, confirmation of the `AGENT_CERT_APP_ID` variable, that no key or token was exposed, and that the key environment is restricted to `main`. Environments, variables, secrets and the App endpoints are blocked or need an App JWT (a probe of the installation endpoint returned 401, and I supplied no credential). Run 48646420825 shows that minting and status posting now work, which corroborates the outcome but not the specific steps.
- "Snapshot hash compared before and after" and "byte-identical": I can only see that `updated_at` is still 2026-12-10T20:07:23.724Z now.
- That the bot login `ruxbase-certification-gate[bot]` is the App with ID 6154532 (the apps endpoint was blocked). The ruleset pin is to 6154532, the statuses come from that bot login, and the PR is still blocked, but I did not prove the mapping.

Other limits:

- The positive gate test was not observed and cannot be on this candidate.
- Live state may change after my reads (about 21:03Z to 21:08Z).
- Independence is role-based: the same model family as the implementing session cannot be excluded, and I rely on the caller's statement about the implementer session ID.
- No runtime, integration or release tests were run; none apply to a documentation-only change.
- The local mirror's `main` ref was stale (c2175456), so repository-wide history claims were taken from the GitHub API, not from the mirror.
- This report certifies the exact candidate named above only; any later change to the candidate invalidates it.

## Verdict

PASS

The candidate adds one documentation file whose factual claims about ruleset 27761929, the three live runs, the bot-posted statuses, PR #84 and the case-sensitive pattern matching were independently confirmed from read-only data, or are clearly attributed to the owner. It contains no secret or private data, it authorizes nothing, the executed tests pass (111 of 111), and no mandatory or high-severity finding is open. Scope is judged not critical, so a single primary record suffices.
