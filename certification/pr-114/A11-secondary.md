# A11 secondary certification review: pull request 114

- Candidate commit: `d93810729859225058cc13d14360d6bbae4775e1`
- Candidate tree: `0c0c500c2e91d446f6192c3d85826a0e22c8c60e`
- Base: `e1c73be2193ac3fa3095481982087c7ba3a3da1d`
- Role: secondary, independent, read-only. Invoked 2026-12-23T19:46:52Z.
- Scope: adversarial review of moving the macOS dev mode check from `ci.yml` to `ci-macos.yml` and out of the release
  publication job list, by owner decision.

## Summary

Only the intended check stops gating publication. No other release check is lost, and no release workflow or branch
rule still expects the job inside `ci.yml`.

## Findings

- M1 (low, open): `docs/roadmap/SOLO-MAINTAINER-MIGRATION-RECORD.md` still says the release preflight requires every
  CI job including macOS, that the job runs in CI, and that it should be restored as a required check when runners are
  reliable. It is a dated record, and the new amendment in the release qualification decision supersedes it, but the
  text can mislead. A short note pointing to the amendment would fix it.
- M2 (info, open): after this change nothing stops publication when the macOS dev mode test fails or never runs. The
  release still cross-compiles the macOS archives, but no release check executes code on macOS. The amendment states
  the scope; someone should look at the `ci-macos` result of the release commit when a runner becomes available.

## Verification

- The job list in the publication gate equals the job names that `ci.yml` now produces (lint, ui, build, two dev
  jobs, release-snapshot, sdk, two test jobs) and equals the required status checks on `main`, apart from the agent
  certification status. The active rulesets do not require `dev (macos-latest)`; classic branch protection is not
  used.
- The gate reads only `ci.yml` runs for job results, so a queued or failed `ci-macos` run does not affect it.
- The release and qualification workflows do not refer to the moved job or to `ci-macos.yml`.
- The new workflow has the same triggers as `ci.yml`, read-only contents permission, no secrets, no
  `pull_request_target`, and the same steps, Go version and test filter as the removed matrix entry. Both actions are
  pinned to commit identifiers that match the upstream release tags named in the comments.
- The stated reason is supported: on the base commit, three attempts of the macOS job were cancelled after about
  fifteen minutes without an assigned runner, and a fourth was queued at review time.
- The release archive configuration builds darwin targets, as the amendment says.

## Tests

- `python3 -m unittest discover -p 'test_release*.py'` in `scripts`: passed.
- `python3 -m unittest test_release_publication_gate test_agent_certification_gate`: passed.
- YAML parse of the two CI workflows with their job names and permissions: passed.
- Read-only queries of the rulesets, action tags, workflow runs and check runs.

## Limitations

- The CI checks of the candidate were still running at review time and their results were not awaited.
- The publication preflight was not run end to end against GitHub.
- The owner decision was taken from the review request and the commit and decision text; it was not verified
  independently.
- Go tests were not run; no Go code changed.

## Verdict

PASS

The change does what it states. The open items are a stale record and a stated consequence of the owner decision.
