# A11 secondary assessment, PR 105

- Candidate commit: bb87bc4ec9176357a561c508f83d06b61534a2e7
- Candidate tree: 911914168f7852166633286e863f07ec0b8d77e1
- Merge-base: d3698deea645acf9d1e43f276f13eff0527bcd05
- Role: secondary. Scope: critical (release infrastructure, handling of the release settings token).
- Agent: A11, claude-sonnet-5-6, session a69172a23b68ad3a4. No part in the implementation. No other reviewer's output for this PR was read. No repository file, setting, comment or workflow run was changed.

## Scope and method

All three changed files were inspected: .github/workflows/release.yaml, docs/releases/RELEASE-PROCESS.md and scripts/test_release_identity.py. The publication gate, the agent certification workflow and gate, the certification policy and the CI test steps were read for context. Tests ran in detached worktrees of the candidate and of the merge-base, which change only local Git worktree metadata. Mutations ran on copies outside the repository. Live repository configuration was read with read-only GitHub API calls on 2026-12-22.

## Observed behaviour

- The preflight job declares the environment `release` and is the only job in any workflow of the candidate that reads RUXBASE_RELEASE_SETTINGS_TOKEN.
- Live configuration: the `release` environment has a custom deployment branch policy with one entry, the branch `main`; administrators cannot bypass it; it has no required reviewers, secrets or variables at the time of reading. The repository has no Actions secrets and no organization secrets shared with it.
- Untrusted ref: a workflow on another branch or tag can name the environment but is refused by the branch policy, and without the environment it has no secret of that name to read. Pull request merge refs do not match `main`. A number of existing branches still carry a workflow that names the token; with no repository secret they receive nothing.
- Runs whose ref is the default branch satisfy the policy. Their workflow files come from `main`. The one pull_request_target workflow checks out only the default branch and does not name the `release` environment. No workflow_run or issue_comment trigger was found.
- Preflight and publication gate: scripts/release_publication_gate.py is unchanged. It still reads the token from the same variable and stops when it is absent or empty (checked directly). Job permissions, the publish job and the signing identity are unchanged, and the publish job has no environment.
- Documentation: the changed step matches the workflow and the live environment, and gives the safe order (environment with its branch limit first, secret second). The local pre-tag step, which takes the token from the command environment, is unaffected.

## Findings

No mandatory, critical, high or medium finding.

- L1 (low): the new test is narrower than the protection it guards. It fails when the environment line is removed, renamed, commented out or moved, and when the publish job or a plainly named new job reads the token. It still passes when the token is read by a new job with a hyphenated name placed between preflight and publish, by a workflow-level env block, by index syntax secrets['...'], or by another workflow file. None of these exists in the candidate. A search over all workflow files with a parsed job list would close this.
- I1 (info): the protection rests on two settings outside the tree: the environment branch policy, and the absence of a repository or organization secret with the same name. No test or preflight check verifies either. The documentation states the requirement.
- I2 (info, by reading configuration, not exercised): the environment trusts whatever is merged into `main`, without a separate deployment approval. That trust has the limits the certification policy states under its residual limits. The change does not widen them.
- I3 (info): the token is not yet present as an environment secret, so the preflight stops with a missing token message until the owner adds it to the `release` environment.
- I4 (info): three tests in scripts/test_audit10_vps_runner.py fail on this macOS host because Linux tools are missing. They fail the same way on the merge-base, and all tests pass when stand-ins for those tools are on PATH. The file is not changed by this PR.

## Tests

| Check | Result |
|---|---|
| test_release*.py on the candidate | 43 passed |
| test_*.py on the candidate, plain macOS host | 359 run, 3 did not pass (I4) |
| test_*.py on the merge-base, plain macOS host | 358 run, the same 3 did not pass (I4) |
| test_*.py on the candidate with tool stand-ins | 359 passed |
| Mutation of release.yaml against test_release*.py | 7 of 11 mutations detected (L1) |
| Gate with the token absent and empty | stops in both cases |
| git diff --check | clean |

## Limitations

- release.yaml was not dispatched, so environment admission of the preflight job and refusal of other refs follow from the live configuration and GitHub's documented behaviour, not from a run.
- actionlint is not installed; the workflow was parsed as YAML only.
- CI was not complete when this was written: the test (17), test (18), release-snapshot and dev (macos-latest) jobs were still running or queued. The other CI jobs shown had passed. The agent-certification status was failing, as expected before evidence is committed.
- Organization-level secret settings could not be listed with the available access; only the repository view of shared organization secrets was read.
- Go, PostgreSQL, SDK and dashboard tests were not run; no such code changed.
- The session identifier was supplied by the coordinating session.

## Verdict

PASS

The change does what it states and leaves the preflight and publication logic as they were. The open items are non-mandatory. This assessment is not owner approval or publication authorization.
