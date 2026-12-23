# A11 secondary certification review: pull request 113, round 4

- Candidate commit: `3f41309ac7b8df9ab8806327ac64946d07f65d49`
- Candidate tree: `0b06bfa6bfc68ebf9f96c38a3526c462e4af6ca9`
- Base: `82bb56b297b4bde452805cc7a461c137863b09bb`
- Role: secondary, independent, read-only. Invoked 2026-12-23T18:31:36Z.
- Scope: the file handling backport reviewed in rounds 1 and 2, the upstream verification fallback reviewed in round 3,
  and the commit that answers the round 3 findings.

## Summary

Both round 3 findings are resolved. The candidate no longer contains this pull request's evidence directory, and the
fallback runs only when the official endpoint cannot be listed. No new defect was found.

## Findings

- G1 (medium, resolved): `certification/pr-113` is absent from the candidate tree, and the newest commit also changes
  files outside it, so the certification gate selects this commit as the candidate.
- G2 (low, resolved): when a fetch fails and the endpoint can still be listed, the original error is raised and the
  gate fails. A deleted pinned tag on a reachable endpoint no longer passes; the new test covers it.
- G3 (info, open): the proxy origin record is not covered by the Go checksum database, the standard library client
  follows redirects, and a tag moved after the proxy recorded it is not visible. The last point is documented.
- F1 (medium, resolved): failed creates inside a transaction remove their uploads again.
- F2 (info, open): the commit ledger does not list the backport.
- F3 (info, open): release wording is slightly broader than the cleanup behavior.

## Other observations

The listing check uses the same redirect setting as the fetch. A timeout or failure of both the fetch and the listing
selects the fallback, which still requires the proxy attestation and all range checks. The file handling code is
unchanged since round 2, so its probe results carry over.

## Tests

- `python3 scripts/version_alignment_gate.py --verify-upstream` with a system certificate file: passed (fallback).
- `python3 -m unittest test_version_alignment_fallback test_version_alignment_gate`: 18 tests passed.
- Probes for a deleted tag and altered commit ranges against local fixtures and the real ledger: the deleted tag is
  now rejected and the altered ranges are rejected.
- `core` and `apis` repository tests: not run by this reviewer; they run in CI for this commit.

## Limitations

- The `core` and `apis` tests were not run successfully by this reviewer in any round after round 1, and their CI
  results for this commit were not checked. Round 2 relied on independent probes on PostgreSQL 17 and 18.
- The gate was run on macOS, not on a clean GitHub runner.
- Redirect and TLS behavior were assessed by reading the code.
- Full suites, lint, S3 storage and strict row level security paths were not tested.

## Verdict

PASS

No blocking finding remains. Merge still depends on the required CI checks for this commit.
