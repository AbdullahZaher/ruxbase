# A11 independent certification (primary): pull request 107

- Candidate commit: `1613195ede317b7366db52f601fca89ed47d31ff`
- Candidate tree: `4783c9ecc8281d21abd84217c3139ade79953480`
- Base (origin/main, also the merge base): `88d92d9d6ca34e3bd87973165821e807eb8b1230`
- Scope: release preparation for v0.43.1. Classified as critical (release notes, release scripts).
- Method: read-only review in a separate temporary worktree. The reviewer did not take part in the implementation.

## Summary of what was checked

This is the second round. The first round reviewed commit `58107a8acd2f5bb2a8e5f5bc6801b3b3679fc1a1`. The only difference to the present candidate is in docs/releases/v0.43.1.md (one commit), verified by diff.

- New statements in the delta: the backup client tool requirement and the two environment variable names match the code and docs/COMPATIBILITY.md; the release configuration signs only the checksum file, with no macOS or Windows operating system signing or notarization; the replication source limits are in docs/REALTIME.md; the replay bound of 100 events is now stated per client, as the code applies it; the remote repository has no tags and no releases.
- Repeated on this candidate: the version alignment gate, its unit tests and the publication gate unit tests succeeded.
- Carried over from round 1, because every file they depend on is unchanged: upstream range verification, server and importer identity, license collection with no difference (52 linked modules), a dashboard rebuild identical to ui/dist, and the other script unit tests. No production, soak or performance claim goes beyond the recorded policy.

## Findings

No mandatory finding. None of the items below blocks the merge.

1. A11P-107-01 (low, resolved). The replay bound is now stated as 100 events per client across its subscriptions.
2. A11P-107-02 (info, resolved). The known limitations now point to the further limits of the optional replication source.
3. A11P-107-03 (info, open, not introduced here). A comment in the CI workflow still names the v0.42.3 parity suite while the test script runs v0.43.1, and the release process document still names v0.42.3 as the first intended aligned release.
4. A11P-107-04 (info, open, not introduced here). Three tests of the audit VPS runner script did not succeed on the reviewer host because the host has no `timeout` command. Neither the script nor its test is changed by this pull request.

## Limitations

- The full Go test suite, lint, the SDK suite and the database backed realtime tests were not run. The realtime fix claims rest on the reviewed merged changes already in the base, checked here only for the documented bounds.
- The licenses were collected with Go 1.27.0, not the pinned 1.27.5.
- The release workflow, signing and SBOM generation were not executed.
- There is no license compatibility review and no dashboard interaction test.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

The version and publication gate results were obtained on this candidate; the other results are from round 1 on files that did not change.

- Version alignment gate with upstream verification: succeeded.
- Version alignment gate against the built server and importer binaries: succeeded.
- `go build ./...`: succeeded.
- Unit tests under scripts/ (license, version, publication gate, certification gate, qualification, upstream monitor and the others): succeeded, except the three host dependent cases of A11P-107-04.
- License collection followed by a working tree comparison: no difference.
- Dashboard install and build followed by a working tree comparison: no difference.

## Verdict

PASS

The candidate is safe to merge. The open items are informational. Merging does not authorize publication, and this record covers only the commit and tree named above.
