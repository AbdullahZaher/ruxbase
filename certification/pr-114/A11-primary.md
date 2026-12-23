# A11 independent certification (primary): pull request 114

- Candidate commit: `d93810729859225058cc13d14360d6bbae4775e1`
- Candidate tree: `0c0c500c2e91d446f6192c3d85826a0e22c8c60e`
- Base (merge base): `e1c73be2193ac3fa3095481982087c7ba3a3da1d`
- Scope: by owner decision, the macOS dev mode job moves from ci.yml to a new ci-macos.yml and leaves the publication gate's required job list. Classified as critical (workflows, release scripts).
- Method: read-only review of the diff, the publication gate, the live rules of main and its history, and CI run records. The reviewer did not take part in the implementation.

## Summary of what was checked

The change has four files. The new workflow runs the same job with the same pinned actions, Go version and test command, on pull requests and on pushes to main and wave branches, with read only permission. The matrix in ci.yml loses only the macOS entry. CI_JOBS loses only the same job name.

The job names which ci.yml now produces are exactly the names in CI_JOBS. The required status checks of main contain no macOS check, now or in the previous ruleset version, so every required context is a job of ci.yml or the agent certification status. The publication gate reads ci.yml runs only, so job name matching keeps working. No merge requirement is removed.

The amendment was compared with the records. On the base commit the macOS job had three attempts, each cancelled after about fifteen minutes with no runner assigned, and a fourth was queued. The other nine jobs succeeded. The job runs only the embedded PostgreSQL dev mode tests. The release build configuration builds both binaries for macOS amd64 and arm64, and release-snapshot runs that configuration.

## Findings

1. A11P-114-01 (info, open). The one thing weakened is that publication no longer depends on the macOS job. A failing result, not only a missing runner, would no longer stop a release. The result of ci-macos should be read before publication.
2. A11P-114-02 (info, open). No required check now runs any code on macOS, while macOS archives are published. They are cross built. The dev mode job was the only macOS runtime check and it covered the dev mode only.

No mandatory finding. No other check, permission, ruleset or gate condition is changed by this pull request.

## Limitations

- The new workflow had not completed a run; its macOS job was still queued.
- The other CI jobs of the pull request were still running when this review ended.
- The publication preflight was not executed.
- The snapshot archives were not downloaded; the macOS build statement rests on the build configuration and the job result.
- Go tests were not run because no Go code changes.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

- Release script unit tests (test_release*.py) on the candidate: succeeded (58 tests).
- Comparison of ci.yml job names with CI_JOBS: equal.
- Live ruleset and ruleset history of main: no macOS context.
- CI attempt records for the base commit: agree with the amendment.

## Verdict

PASS

The change does what the owner decided and weakens nothing else. The open items are informational. Merging does not authorize publication, and this record covers only the commit and tree named above.
