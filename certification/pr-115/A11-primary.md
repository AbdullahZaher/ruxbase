# A11 independent certification (primary): pull request 115, round 2

- Candidate commit: `7d813f8ba781cbf8efac2898547ba92b95763c8f`
- Candidate tree: `5826908ac86b940047080b51e89a2d6cae8afb7a`
- Base (merge base): `3362ae8d6e35b65d12337f7325137ac95e5c6408`
- Scope: release workflow fixes by owner directive: bounded retry for a delayed release attestation, detection of an existing release before build and upload, a verification only path for published releases, and regression tests. Classified as critical (workflows, release scripts).
- Method: read-only review of the workflow, the scripts, the tests, the publication gate and the records of the last publication run. The reviewer did not take part in the implementation. No workflow was dispatched or rerun.

## Summary of what was checked

Round 1 passed commit `8ead5de250610c41de6a9dcc8a6b59c3759f93c0`. One commit follows. It makes the verification script require exactly the expected archives and SBOMs, adds tests, and prints a notice in verification only mode. The delta was reviewed. The expected set matches the build configuration, and together with the four evidence files it equals the asset names of the published release. The stricter check can only refuse more. The notice changes no condition or output. The rest of the round 1 review still applies and is restated here.

Publication still requires the gate. The publish job needs a successful preflight whose mode is publish, and in that mode the gate step runs under the same condition; a gate failure fails the job. The publish job repeats the release check and can only skip its steps, never turn a verification run into a publication. An empty or unexpected mode publishes nothing. A failed release listing fails the step.

Rerun behaviour was traced. A rerun after a draft was left stops in the publish job before any build. A rerun after publication skips the gate, build and upload and runs verification only, both for failed jobs and for all jobs. A rerun of a failed verify job runs that read-only job alone. The second attempt of the last publication run, which tried to upload to a published release, is covered by this.

Nothing verified before publication was removed: the version check of the binaries, tag, commit and clean tree checks, the archive checksums, both signatures and the draft asset digests are unchanged. The release attestation check after publication moved to the verify job, which adds asset digests, the signed checksum set, both signatures, the provenance against the annotated tag and each asset attestation. The verify job has read access only.

The retry applies only to the missing attestation message, which is the message that failed the first attempt of the last publication run, and is bounded to twenty attempts. Other failures are reported at once.

## Findings

No mandatory finding.

1. A11P-115-01 (info, open). GitHub lists draft releases only to callers with write access, so the read-only preflight job does not see a draft. The publish job does, and stops before any build. The gate still runs first in that case.
2. A11P-115-02 (info, open, not introduced here). A rerun of only the failed publish job reuses the earlier gate result and evidence file. The publish job still checks the tag object, the main head and that no release exists.
3. A11P-115-03 (info, open). A verification only run does not use the certification and authorization inputs, so its success says nothing about them. It publishes nothing. The run now states this in a notice.
4. A11P-115-04 (info, open). The workflow tests match text; the job conditions, the verify job token and rerun behaviour have not been exercised on GitHub.
5. A11P-115-05 (info, open). The expected platform list is written in the verification script. It must change together with the build configuration, and a later change would make the script on main refuse to verify older releases with a different set.

## Limitations

- No workflow run was made for this candidate.
- The signature checks of the new verification script were not run because cosign is not installed on the review host. In round 1 a trial against the published release downloaded its public assets into a temporary directory, and the asset digest and checksum checks succeeded before the script stopped at cosign.
- No release asset was downloaded in this round. The behaviour of rerun artifacts is unchanged by this pull request and was not tested.
- Go tests were not run because no Go code changes.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

- Release script unit tests (test_release*.py) on the candidate: succeeded (76 tests).
- [round 1] Release state on the live release listing for the published tag: verify.
- [round 1] Release attestation check of the published release with the GitHub client: succeeded.
- Expected asset names compared with the published release asset names: equal.
- Full verification script against the published release: not completed, see the limitations.

## Verdict

PASS

The change keeps publication behind the gate, keeps the earlier checks and handles the two failures of the last publication. The open items are informational. Merging does not authorize publication, and this record covers only the commit and tree named above.
