# A11 independent certification (primary): pull request 113, round 4

- Candidate commit: `3f41309ac7b8df9ab8806327ac64946d07f65d49`
- Candidate tree: `0b06bfa6bfc68ebf9f96c38a3526c462e4af6ca9`
- Base (merge base): `82bb56b297b4bde452805cc7a461c137863b09bb`
- Scope: the file handling security backport plus a fallback in the version alignment release gate. Classified as critical (security, release scripts).
- Method: read-only review in temporary exports of the commit. The reviewer did not take part in the implementation.

## Summary of what was checked

One commit follows the round 3 candidate. It removes certification/pr-113 and narrows the fallback, with one new test and a wording change in the release process document. The code under core, tools and apis is unchanged since round 2.

The tree comparison function of the agent certification gate accepts this tree with a simulated evidence directory on top. The fallback now runs only when the official endpoint cannot be listed. When the endpoint lists its references but a fetch fails, the original failure is raised. The version alignment gate with upstream verification passed through the fallback against the real services.

## Findings

1. A11P-113-08 (medium, resolved). The candidate no longer contains its evidence directory.
2. A11P-113-09 (info, resolved). A removed tag or a failed fetch on a listable endpoint is no longer replaced by the proxy record.
3. A11P-113-10 (info, open). The upstream monitor and inventory scripts still name the unavailable endpoint. Kept for later work.
4. A11P-113-01, 02 and 05 (resolved in round 2). The code is unchanged.
5. A11P-113-03, 04, 06 and 07 (info, open). Carried from round 2 without change.

No new finding.

## Limitations

- Go tests were not rerun because the Go code is unchanged since round 2.
- The publication preflight and release workflow were not executed.
- The content of the Go module proxy and the GitHub repository is trusted as described and cannot be compared with the unavailable endpoint.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

- Version alignment, fallback and agent certification gate unit tests: succeeded (56 tests).
- Version alignment gate with upstream verification against the real services: succeeded through the fallback.
- Certification gate tree comparison with a simulated evidence directory: succeeded.

## Verdict

PASS

The blocking finding of round 3 is resolved. The open items are informational. Merging does not authorize publication, and this record covers only the commit and tree named above.
