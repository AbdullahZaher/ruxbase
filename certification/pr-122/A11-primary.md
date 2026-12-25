# A11 primary certification review, pull request 122

Candidate commit: aa736add14d3c8dc290bcef6603e1f28b595fe6f
Candidate tree: 199333c39023fe8871d39904ecbd7fe759dba860
Base: bccd8c5d8ec7f3373237918f81561041ae82a55a

## Scope

Follow-up after the publication of v0.43.4. Three files change: the version manifest records the published release, the CI test job gets a short stability step, and the README gets a link to the latest release and short upgrade steps. No product code, migration or dependency changes. The reviewer did not take part in the implementation and did not modify the candidate. Simulations ran in a separate copy, database tests on disposable databases.

## What was checked

- The record is true. The public release v0.43.4 is not a draft or prerelease, is immutable and is the latest release. Its annotated tag is verified and points to the base commit. The release notes name PocketBase v0.43.3 as baseline. In the manifest only the published version and the qualification status change; every upstream field and the published upstream baseline stay at v0.43.3.
- The status "published" is the only fitting one. With v0.43.4 recorded as published and the old status, the version gate rejects the manifest, as reproduced in a copy.
- Consumers of the status. The version gate, the Go version package and the dashboard build all return v0.43.4 for both the old and the new status, so the committed dashboard bundle matches without a rebuild and the snapshot build keeps its version. The publication gate compares the published version with the release history, which now agrees. The upstream monitor derives the next number above the published one.
- The next release can be prepared. In a copy, a manifest for v0.43.5 with maintenance revision 2 passed the version gate after the release notes and the dashboard version were updated, and was rejected while the dashboard was not. A development state of v0.43.5 also passed. Release preparation still requires the status to be set to "qualified_for_release" again.
- Release qualification upgrades from the published version. It will now upgrade from v0.43.4, and the Linux and Windows archives it downloads exist in that release.
- The CI step fails when it should. The exact step script was run with the shell options of the runner: it returned an error when the test was skipped and when the test failed. The pipe status is preserved, and the evidence check requires a pass event of the named test. The step uses only the throwaway database credentials of the job. The duration variable is set for this step only, so later steps still skip the test. Apart from the new step, the parsed workflow is identical to the base: no check is changed, renamed or removed. The 5 minute limit is sensible for a test that took 33 seconds locally.
- The README statements match the release notes and the realtime migration guide: backup, stop all instances, start the new version, no mixed versions, action needed by realtime clients. The version references in the README, security policy, compatibility guide, changelog and release notes are consistent.

## Findings

A11P-122-01, info, open, not mandatory. The README upgrade steps are a summary. They do not repeat that the backup should be test-restored, or that a separate privileged migration step has to run first. The release notes and the migration guide, which the README tells the reader to use, contain both.

A11P-122-02, info, open, not mandatory. Until the next version is prepared, builds from later commits of the main branch report v0.43.4 without a development suffix. This follows from the existing version rules and was already so with the previous status.

## Tests

On this commit:

- TestReleaseStability for 30 seconds on PostgreSQL 17: passed in 33 seconds, with 23 cycles, 667 writes, 276 denied requests, 1449 events and 23 resumes. The evidence check accepted the log.
- The CI step script with a skipped and with a failing test: returned an error both times, as expected.
- Version gate with upstream verification: passed. The upstream repository address was unavailable, so the gate used the Go module proxy attestation.
- Unit tests of the version gate and its fallbacks, publication gate, upstream monitor, release qualification, release identity, upstream inventory and certification gate: passed.
- Go tests of the version package: passed.
- Simulated manifests of the next release in a copy: results as described above.

## Limitations

- CI had not run on this candidate when this review was made, so the new step was not observed on a hosted runner.
- The stability test was not run on PostgreSQL 18 in this review.
- The dashboard was not rebuilt; the match was established from the version gate and the build configuration.
- The release qualification workflow was read, not run. Release archives were not downloaded.
- The optional macOS workflow of the base commit is reported as failed because its job was cancelled. It is not one of the jobs the publication gate requires, and its cause was not investigated.

## Verdict

PASS

No mandatory finding remains open in what this review checked.
