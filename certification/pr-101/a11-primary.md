# A11 primary certification: ruxbase/ruxbase PR #101

## Identity and provenance

- Candidate commit: 65a4e0258062d1dbecddda54e29d6e5ad97512fe (merge of main into release-identity-migration)
- Candidate tree: 501d7d02624db47f26873664d0926648a43dfe24
- Base (merge-base): 4fcc1fa8bd86f22d052ac1d8a5e646aa7e192311
- At review time refs/pull/101/head equalled the candidate and refs/heads/main equalled the base.
- Reviewer: A11, role primary, model claude-sonnet-5-6, sessionId local_71269d71-9142-4840-8fda-7f6fde087dde.
- Implementer sessions: local_5f0f295e-f919-4009-bf80-93e38d8d0bc0, local_279d07ff-bbc9-4fe8-9b1a-bdd4c0ff78b5. The reviewer is neither. local_5f0f295e requested this review and supplied the checks to make, not a verdict.
- The same session earlier gave the primary A11 record for PR #100. It authored no code in either change. Every conclusion here comes from checks made on this candidate.
- Read-only: no edit to the repository, commit, push, tag, release, publication or workflow dispatch. Runs and mutations used disposable clones. Only these records and logs were written outside them.

## Scope

Critical: release preflight, publication authorization, signature verification instructions and CI.

All 14 changed files were inspected by full diff. release_publication_gate.py, release.yaml, SECURITY.md (verification section) and the new test were also read in context.

- .github/workflows/release.yaml: only the repository string in the preflight condition changes. refs/heads/main, actor and triggering_actor restrictions are unchanged, and publish still needs preflight.
- scripts/release_publication_gate.py: REPO moves to ruxbase/ruxbase; a full_name equality check is added; the comment author for both records is pinned to account id 29790195 instead of repo.owner.id. All other checks are unchanged.
- .github/SECURITY.md and .goreleaser.yaml: cosign identity is the exact ruxbase/ruxbase release.yaml@refs/heads/main identity with the GitHub OIDC issuer.
- .github/workflows/ci.yml: adds a "Release guard tests" step to the lint job; permissions stay contents: read; lint is in the gate's CI_JOBS, so a failure blocks publication.
- scripts/agent_certification_gate.py: only the fallback value of GITHUB_REPOSITORY.
- scripts/test_release_identity.py (new) and scripts/test_release_publication_gate.py: guard tests.
- bug_report.yml, ISSUE_TEMPLATE/config.yml, CONTRIBUTING.md, Dockerfile (image source label), docs/UPSTREAM-ANCESTRY.md (clone URL): URL changes only.
- docs/releases/RELEASE-PROCESS.md: describes the pinned maintainer account; the record requirements are unchanged.

## Authorization judgement

Not weakened. `gh api users/AbdullahZaher` returns id 29790195, type User. The repository owner is now the organization ruxbase (id 340578817), which cannot author comments, so the old owner-id rule could never be satisfied: it failed closed. The new rule restores authority to the same person who held it as repository owner before the transfer, by immutable account id, and still requires type User and unedited comments. Organization membership or admin rights do not confer it. The one behavioural difference: authority no longer follows repository ownership, so changing the maintainer now needs a reviewed code change to a critical path. That is stricter. The full_name check additionally rejects a renamed or re-transferred repository.

## Signing identity judgement

release.yaml is triggered only by workflow_dispatch, its preflight requires refs/heads/main, and its publish step verifies `https://github.com/$GITHUB_REPOSITORY/.github/workflows/release.yaml@refs/heads/main`. SECURITY.md and .goreleaser.yaml now match that exactly. The removed SECURITY.md pattern required @refs/tags/v, which this workflow never produces, and it allowed a prefix match; the new exact identity is correct and stricter. ruxbase/ruxbase has 0 GitHub releases and 0 remote tags, and the old repository path resolves to the same repository, so no published release depends on the old identity.

## Tests

Run by this reviewer at the candidate, Python 3.13.7, macOS, PYTHONDONTWRITEBYTECODE=1:

| Command | Result |
| --- | --- |
| unittest discover -s scripts -p 'test_release*.py' | 42 tests, OK |
| unittest discover -s scripts -p 'test_verify_release*.py' | 1 test, OK |
| unittest discover -s scripts -p 'test_agent_certification*.py' | 38 tests, OK |
| unittest discover -s scripts -p 'test_*.py' | 358 tests, 3 failures (F2), same 3 on the unchanged base |
| new tests against base code | fail: 5 identity failures and the publication module cannot import MAINTAINER_ID; with only that constant added, the publication tests fail as well |
| seven single mutations of the guards | each makes test_release*.py fail (logs/mutation.log) |

Mutations covered the full_name check, the author id check, the User type check, the pinned id, the triggering_actor and ref clauses, and replacing the exact cosign identity with a pattern.

## Remaining old-identity references

No non-import reference remains in Go code, the UI sources or the release path other than the intended actor name AbdullahZaher and the Go module path (including -X ldflags, evaluator package names and upstream tooling). The rest are historical records, certification and evidence files, links to past issues, pull requests and runs, test fixtures, and the items in F3.

## Findings

No critical, high, medium or low finding. No mandatory finding.

- F1 (info, open, outside this PR): publication is not currently possible and fails closed. Immutable releases are disabled and the repository lists no Actions variables or secrets (AGENT_CERT_APP_ID, AGENT_CERT_APP_SLUG, RUXBASE_RELEASE_SETTINGS_TOKEN). The owner must configure these before any release.
- F2 (info, open, predates this PR): three tests in scripts/test_audit10_vps_runner.py fail on macOS with "BLOCKED: missing timeout". Same result on the base; neither the test nor the runner is changed. CI runs on Linux.
- F3 (info, open): bench/soak/README.md line 54 (clone command), the bench/soak systemd unit's Documentation= line and documentation-platform.md still name the old location. None affects the release path.
- F4 (info, open, predates this PR): SECURITY.md says releases exist "from v1.1.0", but the repository has no releases or remote tags.
- F5 (info, open): the new CI step repeats tests the build job's full discovery already runs. Harmless.

## Limitations

- At the last check, CI jobs release-snapshot, test (17) and test (18) were pending; this report does not attest them. They must pass on this commit before merge. agent-certification fails only because no evidence is committed yet.
- The release workflow and publication preflight were not executed against GitHub, and no signature was produced or verified.
- The test_release_go_inventory step that needs release archives was run only as unit tests.
- Organization-level variables, secrets and membership settings were not inspected.

## Verdict

PASS

This certifies the candidate's change only. It is not merge, tag, release, publication or deployment authorization.
