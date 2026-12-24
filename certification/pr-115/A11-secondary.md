# A11 secondary certification review: pull request 115, updated candidate

- Candidate commit: `7d813f8ba781cbf8efac2898547ba92b95763c8f`
- Candidate tree: `5826908ac86b940047080b51e89a2d6cae8afb7a`
- Base: `3362ae8d6e35b65d12337f7325137ac95e5c6408`
- Role: secondary, independent, read-only. Invoked 2026-12-24T04:00:09Z.
- Scope: the release workflow corrections (existing release detection, verification-only mode, read-only verification
  job with bounded attestation retries), with the commit that answers the first review.

## Summary

The verifier now requires the full archive and SBOM set of the tag, the missing protections are pinned by tests, and a
verification-only run says so. No path was found that builds or publishes without the publication gate.

## Findings

- P1 (low, resolved): the signed checksums must list exactly the 15 archives of the tag version and their SBOMs.
- P2 (low, resolved): changes to copies of the code that ignore the signature result, unpin the identity, drop the
  draft and immutability check, drop the preflight condition of the verify job, widen its permissions, mask the gate
  result or drop the expected set are now caught. A few redundant checks can still be removed one at a time without a
  failing test (asset digest or checksum comparison, download result, annotated tag); another check covers each of the
  first three.
- P3 (info, open): a leftover draft is refused by the publish job, not by preflight, whose read-only token does not
  list drafts.
- P4 (info, resolved): preflight now prints a notice that the run only verifies and that the certification and
  authorization inputs are not evaluated. The tag signature is still not re-checked in that mode.
- P5 (info, open): the platform lists are written out in the verifier, and the test compares counts and one name, not
  the build configuration. A platform added to `.goreleaser.yaml` alone would make verification fail after
  publication. It fails closed.

## Publication gate and permissions

Unchanged from the first review apart from the notice, which prints the tag only when it matched an existing release.
`publish` still needs a successful preflight with mode `publish`, and `verify` still has read access only.

## Tests

- `python3 -m unittest discover -p 'test_release*.py'` in `scripts`: passed.
- Mutation probes on a private copy: results in P2.
- The expected set for v0.43.1 equals the asset names of the published release, read from its metadata.
- From the first review, still applicable: the published checksums list the SBOMs, `gh release verify` succeeds for
  v0.43.1, and the text for a missing attestation matches the retry condition.

## Limitations

- No workflow was dispatched; the new jobs have not run on GitHub, including attestation reads with a read-only token.
- The verifier was not run end to end: no assets were downloaded and `cosign` is not installed here.
- CI results of the candidate were not checked. Go tests were not run; no Go code changed.

## Verdict

PASS

The change is sound for its purpose. The open items are informational.
