# A11 secondary certification, pull request 122

## Candidate

- commit `aa736add14d3c8dc290bcef6603e1f28b595fe6f`
- tree `199333c39023fe8871d39904ecbd7fe759dba860`
- base `bccd8c5d8ec7f3373237918f81561041ae82a55a` (main and the commit of tag v0.43.4)

Read-only assessment by a separate agent session that took no part in the implementation.

## Scope

Critical (a workflow file changes). All three changed files were inspected: `.github/workflows/ci.yml`, `README.md`, `upstream/pocketbase.json`.

## Checks

**Publication record.** The public release v0.43.4 exists, is the latest release, is not a draft or prerelease, is
marked immutable and has its assets listed. The annotated tag v0.43.4 points to the base commit, which is also the
head of main and the commit named in the release publication evidence. The manifest changes only
`published_ruxbase_version` (v0.43.4) and `release_qualification_status` (`published`); both match the public state.
The upstream baseline fields, including `published_upstream_baseline` v0.43.3, are unchanged.

**Workflow.** The change only adds one step to the existing `test` job, for PostgreSQL 17 and 18. No job or check name
changes, no step is removed or changed, and no permission or secret is added; the step uses the existing throwaway
database credential of the CI container. `set -o pipefail` keeps a failing `go test` from being hidden by `tee`, and
`scripts/require_tests.py` rejects a failed, skipped or filtered test. `go test` is bounded at 5 minutes and the test
has its own stall watchdog. The 12 minute run in `release-qualification.yml` is unchanged. The 30 second run uses the
same test as a short regression signal on pull requests; it is not release evidence and does not repeat the 12 minute
duration. The full suite in the same job skips this test because the duration variable is set on the new step only.

**README.** The latest-release link redirects to the v0.43.4 release, and the local links to the verification section
and the realtime migration guide resolve. The upgrade text (release notes, backup, stop all instances, no mixed
versions, realtime client migration) agrees with `docs/releases/v0.43.4.md`, `docs/REALTIME-MIGRATION.md` and the
upgrade section of `docs/CLUSTER.md`. No contradicting installation, upgrade or version statement was found by
reading and searching README, `.github/SECURITY.md` (0.43.x supported), `docs/COMPATIBILITY.md`, `CHANGELOG.md` and
`docs/public`.

## Tests

| Command | Outcome | Note |
| --- | --- | --- |
| `python3 scripts/version_alignment_gate.py --verify-upstream` | pass | status PASS, runtime v0.43.4, proxy attestation fallback |
| `git hash-object comparison of the 57 evidence entries of docs/contracts/reference.json` | pass | no mismatch |
| `python3 -m unittest: test_version_alignment_gate, test_version_alignment_preserved, test_release_publication_gate, test_upstream_monitor, test_release_go_inventory, test_agent_certification_gate` | pass | 24, 17, 37, 22, 3 and 38 tests |
| `git diff --check bccd8c5d8ec7f3373237918f81561041ae82a55a aa736add14d3c8dc290bcef6603e1f28b595fe6f` | pass | clean |
| `RUXBASE_STABILITY_DURATION=30s go test -json -count=1 -timeout 5m -run ^TestReleaseStability$ ./tests/e2e (PostgreSQL 18), then scripts/require_tests.py` | pass | 23 cycles, 667 writes, 276 denied requests, 1449 events, 23 resumes, goroutines 55 to 55 |
| `same command without RUXBASE_STABILITY_DURATION, then scripts/require_tests.py` | pass | negative control: test skipped, go test exit 0, require_tests.py rejected it with exit 1 |
| `YAML parse of .github/workflows/ci.yml` | pass | same seven jobs, permissions contents: read |
| `full suites, PostgreSQL 17, GitHub Actions run of the changed workflow` | not_run | out of scope of this bounded certification; required CI runs them on the pull request |

## Findings

No mandatory finding. Informational findings, none blocking:

- **A11S-1** (info, not mandatory, open): The README upgrade summary asks for a backup but does not repeat the release notes step of verifying that the backup restores on a scratch database. It points to the release notes first, so the two do not contradict.
- **A11S-2** (info, not mandatory, open): The new CI step checks its log for failures and for a pass of the named test but does not run scripts/check-recovered-panics.sh on it, as several later steps of the job do. The local run had no unexpected recovered panic.
- **A11S-3** (info, not mandatory, open): The new step runs before the full test suite, so a smoke failure skips the later steps of that matrix job. The job still fails, which is fail-closed.

## Limitations

- The changed workflow was not run on GitHub Actions; it was parsed as YAML and its command was run locally. actionlint was not available.
- The smoke test was run once on PostgreSQL 18 only; PostgreSQL 17 was not run.
- The added job time (about a minute) is an estimate from a local run of about 39 seconds, not a CI measurement.
- The upstream Git repository was unavailable; the version gate used its Go module proxy attestation fallback.
- Release assets were listed, not downloaded or signature-verified. No full test suite, race detector, lint or benchmark was run.

## Verdict

PASS
