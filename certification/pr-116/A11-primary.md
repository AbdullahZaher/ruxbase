# A11 independent certification (primary): pull request 116

- Candidate commit: `28948d51d790954d9da13d2d8e29715c6e677458`
- Candidate tree: `0bf6acdb126144d2f2ccec809bb5e75aad03a101`
- Base (merge base): `829fe3328d7cfb9eec17fd026c5377708ad6c898`
- Scope: a hash pinned git bundle supplies the PocketBase v0.43.2 and v0.43.3 commits to the version alignment gate when neither the official host nor the mirror has them, with provenance evidence. Classified as critical (release scripts).
- Method: read-only review. The bundle was verified in a new empty repository and against sources fetched by the reviewer. The reviewer did not take part in the implementation.

## Summary of what was checked

The bundle matches the pinned SHA-256. With the v0.43.1 commit taken from the mirror, git bundle verify succeeded. The bundle holds exactly the two tags. The commits and trees of v0.43.1, v0.43.2 and v0.43.3 equal the values in the provenance file, the history between them has 14 commits, and git fsck reported no error.

The hashes of v0.43.2 and v0.43.3 equal those written into issues 94 and 95 by the workflow bot on 2026-12-18, neither edited since. They also equal the tags the reviewer fetched from the official host on 2026-12-23 at about 17:17 UTC, during an earlier review and before the outage was seen.

The three Go modules were downloaded into an empty module cache with the Go checksum database enabled. Their checksums equal the table. The git tree rebuilt from each module zip equals the commit tree, and each committed source manifest matches its commit file by file, with 934 files and none missing or extra.

The provenance claims were checked: the official host answered 404 on the sampled paths, the mirror is archived and lacks both commits, the module proxy records tag v0.43.3 for the official endpoint and recorded v0.43.2 from the master branch, and the commits carry no signatures.

In the gate, the official host is still tried first, then the mirror, then the bundle. The bundle is used only when the pinned target commit is one of the two listed ones, after the proxy attestation. The commit, tree, ancestry and ledger range checks still apply. Run live with v0.43.3 as a test target, the gate succeeded through the bundle. An altered bundle, a wrong tree, another commit, an incomplete ledger and a v0.43.2 target were refused. No bypass was found. The owner conditions are met, and the source tree only method is not used.

## Findings

No mandatory finding.

1. A11P-116-01 (low, open). docs/releases/RELEASE-PROCESS.md still describes the fallback as fetching commits from the GitHub repository only. It should mention the preserved bundle and its limit to these two versions.
2. A11P-116-02 (info, open). Any failed mirror fetch leads to the bundle, not only a missing commit, so the printed notice can be inaccurate. The content is fixed by the hash pin and the commit identities.
3. A11P-116-03 (info, open). v0.43.2 cannot be a target by itself, because the proxy did not record its tag name. The gate fails closed in that case.
4. A11P-116-04 (info, open). The module checksum and source tree comparisons are recorded evidence, not something the gate repeats. The current manifest still targets v0.43.1, so CI does not yet exercise the bundle path on the real manifest.

## Limitations

- How and when the implementer made the bundle cannot be observed. It is corroborated by the reviewer's own earlier fetch of the same commits.
- A tag moved or withdrawn on the official host after these records cannot be detected.
- The outage was checked on a few paths at one time.
- Go tests were not run because no Go code changes.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

- Bundle verification, identity, history and object checks in an empty repository: succeeded.
- Module downloads with checksum database, tree rebuild and manifest comparison: succeeded.
- Live gate runs with test targets and tampered inputs: behaved as described above.
- Version alignment, fallback, preserved object and publication gate unit tests: succeeded (71 tests).

## Verdict

PASS

The preserved commits are genuine as far as the independent records allow, the evidence claims hold, and the exception is limited and fails closed. The open items are not blocking. Merging does not authorize publication, and this record covers only the commit and tree named above.
