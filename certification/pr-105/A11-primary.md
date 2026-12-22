# A11 primary assessment: ruxbase/ruxbase PR #105

- Candidate commit: `bb87bc4ec9176357a561c508f83d06b61534a2e7`
- Candidate tree: `911914168f7852166633286e863f07ec0b8d77e1`
- Base (merge-base): `d3698deea645acf9d1e43f276f13eff0527bcd05`
- Agent: A11, model claude-sonnet-5-6, session `a89059ab417d7e7f1`, invoked 2026-12-22T19:19:21Z
- Implementer session: `local_5f0f295e-f919-4009-bf80-93e38d8d0bc0`
- Separation: this agent did not author or edit the candidate. It worked read-only on the repository, using detached worktrees in a scratch directory. It made no commit, push, comment, setting change or workflow run.

## Scope

One commit, three files: `.github/workflows/release.yaml` (preflight declares `environment: release`), `docs/releases/RELEASE-PROCESS.md` (step 3 of the runbook) and `scripts/test_release_identity.py` (one test). Critical scope: yes (release workflow, release docs, scripts). All three diffs and both whole code files were read, together with `scripts/release_publication_gate.py`.

## Assessment

**Workflow semantics.** A job that names an environment resolves `secrets.RUXBASE_RELEASE_SETTINGS_TOKEN` from that environment and is admitted only from a ref allowed by its deployment branch policy. The workflow is `workflow_dispatch` only, and preflight already requires `refs/heads/main`, the canonical repository and the named maintainer as actor and triggering actor. The added line changes none of those guards or the job permissions. A workflow on another branch cannot obtain an environment secret limited to `main`.

**Publication path.** The gate script reads the token only for the immutable-releases request and uses `github.token` for the rest, so it is unaffected. `publish` declares no environment: its `id-token` subject and the Sigstore certificate identity that the workflow and SECURITY.md verify are unchanged, and it still depends on preflight. The preflight artifact hand-off is unchanged. `vars.AGENT_CERT_APP_SLUG` and `vars.AGENT_CERT_APP_ID` are repository variables, and the environment defines none that would override them. The environment has no required reviewers or wait timer, so it adds no manual step. The local pre-tag check reads the token from the operator's shell and is not affected.

**Live configuration (gh api, read only).** Environment `release`: one custom branch policy, `main`, of type branch; `protected_branches` false; `can_admins_bypass` false; branch policy is the only protection rule. Environment secrets: none. Repository secrets: none. Organization secrets visible to the repository: none. Environment variables: none. Repository variables: `AGENT_CERT_APP_ID`, `AGENT_CERT_APP_SLUG`. Immutable releases: enabled. Releases: none. No secret values were read or printed.

**Documentation.** The runbook now says to create the `main`-only environment first and store the token only there, and that publication does not use it. This matches the workflow and the live environment. A search of workflows, scripts and docs found no other instruction to keep it as a repository secret.

**PR text.** Its claims were checked: the 40 release identity, publication gate and evidence tests and the documentation status and reference input checks succeed. The environment already exists as described, and the secret is indeed still to be added.

**CI on the candidate.** At 2026-12-22T19:34Z all jobs that ran succeeded, including every ruleset-required check other than agent-certification, which awaits this evidence. The macOS dev job was not acquired by a runner (A11-105-06).

## Findings

No critical, high, medium or mandatory finding is open.

- **A11-105-01** (low, not mandatory, open): The new test splits jobs with a pattern that matches only all-lowercase letter job names. A job with a hyphen, digit or underscore placed after preflight is merged into the preceding chunk, so a token reference there is attributed to preflight and the test still succeeds. Reproduced with an added job named extra-job. The candidate workflow itself has only preflight and publish.
- **A11-105-02** (info, not mandatory, open): Protection depends on repository settings that no test or preflight step checks: the main-only branch policy, administrator bypass being off (not mentioned in the runbook), and the absence of a repository or organization secret of the same name, which the job would read as a fallback. The settings observed at review time are correct.
- **A11-105-03** (info, not mandatory, open): RUXBASE_RELEASE_SETTINGS_TOKEN is not configured in the release environment or in the repository. Preflight stops with a missing-token error until the owner adds it, and behaviour with the real token is untested.
- **A11-105-04** (info, not mandatory, open): Existing on the base and disclosed in the PR text: preflight has no statuses: read permission, and draft releases may not be listed to a contents: read token. Neither was verified because no release workflow was run.
- **A11-105-05** (info, not mandatory, open): The full scripts suite on this macOS machine has three test_audit10_vps_runner failures (no timeout command), identical on the base. One run of three on the candidate also had an error in test_m07a_qualification that did not recur. Both files are untouched by the PR, and the Linux CI build job ran all 359 tests successfully.
- **A11-105-06** (info, not mandatory, open): The dev (macos-latest) CI job on the candidate was cancelled because no hosted runner acquired it. It is not in the ruleset required checks, but release preflight requires it to succeed on the post-merge run, so it must be run there.

Suggested follow-up for A11-105-01: split on a job-name pattern such as `[A-Za-z_][A-Za-z0-9_-]*`, or parse the jobs block. It is a weakness of a regression guard, not of the candidate workflow.

## Tests

Run by this agent, except where CI is named.

| Check | Outcome |
| --- | --- |
| python3 -m unittest discover -s scripts -p 'test_release*.py' (43 tests) | pass |
| python3 -m unittest discover -s scripts -p test_release_identity.py -v (7 tests) | pass |
| python3 -m unittest discover -s scripts -p test_release_publication_gate.py (28 tests) | pass |
| python3 -m unittest discover -s scripts -p test_release_evidence.py (5 tests) | pass |
| python3 -m unittest discover -s scripts -p test_agent_certification_gate.py (38 tests) | pass |
| python3 -m unittest discover -s scripts -p 'test_*.py' on macOS (359 tests, 3 failures on every run, 1 intermittent error on one run) | fail (A11-105-05) |
| new workflow test against the base release.yaml (expected to reject it, and did) | pass |
| new workflow test with a token reference added to publish (expected to reject it, and did) | pass |
| new workflow test with a token reference in an added hyphenated job (expected to reject it, did not) | fail (A11-105-01) |
| YAML parse of release.yaml jobs, environment, permissions and needs (ruby) | pass |
| python3 scripts/check-release-evidence.py | pass |
| node --test website/tests/foundation.test.mjs website/tests/legacy-links.test.mjs | pass |
| node scripts/check-documentation-status.mjs | pass |
| verifyReferenceInputs() from website/scripts/export-references.mjs | pass |
| git diff --check d3698deea645acf9d1e43f276f13eff0527bcd05 bb87bc4ec9176357a561c508f83d06b61534a2e7 | pass |

## Limitations

- No release workflow was run, so environment secret resolution, the branch policy and the preflight with a real token were judged from the configuration and GitHub semantics, not observed.
- Environment, secret name, variable, ruleset and immutable-release settings were read once through the API during this review and can be changed afterwards. Organization-level settings were seen only through the repository view.
- actionlint is not installed here; the workflow was checked by YAML parsing and reading.
- Any workflow that reaches main could name the release environment; control of what reaches main rests on the existing ruleset and certification policy, which this review did not reassess.
- The reviewer received background text from the coordinating session, including an owner release directive. It contained no verdict and was treated as context only.
- The agent session_id is the identifier supplied by the coordinator by message and was not independently verified.
- Go, SDK, dashboard and database tests were not run locally; the PR changes no code they cover.
- Agent assessment only; it grants no merge, release or deployment authority.

## Verdict

PASS

The change does what it claims, keeps the publication path intact and agrees with the live environment and the runbook. The open items are one low and several informational notes, none mandatory.
