# Secondary A11 review: PR 97 candidate a8bde36a191f5d1f968715cec9ecc719b107e2b6

Candidate commit: a8bde36a191f5d1f968715cec9ecc719b107e2b6
Candidate tree: d5c240419448a906e5513737a1077156565a3ef2
Base: a32bb6c494b47f40cb5f8a184d3aa94620c97bb9 (16 changed files)

## Scope

Read-only review of a git archive export of the candidate. Nothing was committed, pushed or changed in the repository. The delta from dda5236d (the commit reviewed earlier as PASS) is one test file, bench/soak/internal/verifier/pool_evidence_retention_test.go. The same commit removes the committed certification/pr-97 records; those are not in the candidate tree. The verdict is this reviewer's own.

## Diagnosis and fix

The diagnosis matches the code. Source.Head (bench/soak/internal/sseevidence/source.go) returns only hooks rows with commit_xid below pg_snapshot_xmin(pg_current_snapshot()). That horizon is the oldest in-progress transaction on the whole cluster, so a transaction open in another database can hide freshly committed rows.

The fix has two parts. First, the test polls Head for up to 30 s until it sees a row, and fails closed if none appears. Second, after retention runs, the test counts the remaining hooks rows directly. That second part is a real strengthening: before this change, an empty Head after retention could pass while rows still existed but were hidden by the horizon.

## Experiment

With a transaction holding the cluster xmin for 25 s on PG17: the new test waited about 24 s, covering the hold, and passed. The dda5236d version also passed, in about 23 s. So the exact CI failure state was not reproduced, and F-14 records this. The fix is still sound as a bounded, fail-closed wait plus a stronger assertion.

## Findings

F-14 (info, open): the CI failure state (seeded rows hidden at the first Head call) was not reproduced locally. The diagnosis is confirmed by code reading, not by a failing run.

## Limitations

The 15 files unchanged since dda5236d are byte-identical to the earlier review. The certification records removed by this commit are kept in the evidence folder, not in the repository. Not run: -race, other packages, the SDK, upgrade and parity suites.

## Tests

On PostgreSQL 17: the full verifier package passes (229 s). The retention test passes without the hold and under the 25 s hold. go vet and golangci-lint are clean for the changed package.

## Verdict

PASS

Basis: the diagnosis matches the code, the fix is a bounded and fail-closed wait with a stronger post-prune assertion, and the full verifier package passes on PG17. No open mandatory finding remains. F-14 is informational.
