# A11 primary review: PR 97

Candidate commit: a8bde36a191f5d1f968715cec9ecc719b107e2b6
Candidate tree: d5c240419448a906e5513737a1077156565a3ef2
Merge-base: a32bb6c494b47f40cb5f8a184d3aa94620c97bb9
Role: primary. Read-only on the repository.

## Scope and method

- Verified the commit and tree against the request. The diff against the merge-base has 16 files (the 15 of the previous review and the retention test); the certification records were added and removed again, so they are not part of the net diff.
- Read the retention test in full and the head query it relies on; checked the diagnosis against the code and against held-transaction runs on PostgreSQL 18.
- Ran the test and the whole verifier package on PostgreSQL 18, and the lint and vet checks.

## Tests executed

- PASS: delta from dda5236d is limited to bench/soak/internal/verifier/pool_evidence_retention_test.go (git diff --stat)
- PASS: new retention test, alone, three runs (PostgreSQL 18) (about 1 s each)
- PASS: new retention test while a transaction that took an xid is held 20 s on the same server (PostgreSQL 18) (waited about 20 s for the head, then passed) (finding F5)
- PASS: previous retention test (dda5236d) while a transaction is held 15 s (PostgreSQL 18) (passed; CI symptom not reproduced) (finding F5)
- PASS: held-xid probe before the seed on dda5236d (diagnostic) (head non-empty because rows older than the held xid were visible; the probe did not isolate the failure) (finding F5)
- PASS: go test -count=1 ./bench/soak/internal/verifier (whole package, alone, PostgreSQL 18) (ok in 236.7 s)
- PASS: go vet ./bench/soak/internal/verifier; gofmt -l on the changed test (no output)
- PASS: make lint equivalent: golangci-lint run -c ./golangci.yml on the verifier package (0 issues)
- NOT_RUN: PostgreSQL 17 suites [assigned to the other reviewer; this review ran PostgreSQL 18 only]
- NOT_RUN: full PostgreSQL 18 suite on a8bde36a [the delta is one test file in one package; the full run on dda5236d is the reference (F2)]
- NOT_RUN: SDK suite and PocketBase parity (make test-accept) [not run in this pass]
- NOT_RUN: scripts/upgrade_restore.py [not run in this pass]

## Findings

- F1 (medium, mandatory=true, resolved): Carried over from dda5236d and unchanged here: the plaintext dump and the temp directory are private during a backup (real backup on PostgreSQL 18: dir 0700, dump 0600; the previous candidate 0755/0644).
- F2 (low, mandatory=false, open): Carried over: test instability on the shared PostgreSQL server (connection slots and timing in e2e, see the dda5236d record). The verifier retention test is the subject of this delta; the other tests are not changed here.
- F3 (low, mandatory=false, open): Carried over: the OPERATIONS.md restore claim is reproduced only for post-upgrade backups into empty databases on PostgreSQL 18; the pre-upgrade backup and PostgreSQL 17 were not run.
- F4 (info, mandatory=false, open): Carried over: docs/OPERATIONS.md does not mention that the temp directory and dumps are private; not a blocker.
- F5 (info, mandatory=false, resolved): The retention test's diagnosis matches the code: Source.Head (bench/soak/internal/sseevidence/source.go) reports only rows with commit_xid below pg_snapshot_xmin of its own snapshot, and commit_xid is the writing transaction's xid (default pg_current_xact_id()). A transaction that is open on the server and took its xid before the seed hides the seeded rows. The new test's wait showed the effect directly: with a transaction held for 20 s, the head stayed empty until it ended, and the test then passed. The exact CI failure (a single early head read) was not reproduced deterministically: the previous test passed in every attempt. The fix is test-only, bounded to 30 s, and fails closed if the wait expires. The added direct count of the remaining hooks rows after retention strengthens the prune check, because the head check alone cannot tell hidden rows from deleted ones.

## Limitations

- Read-only review: scratch worktrees at dda5236d and a8bde36a. Scratch test files were added to the earlier worktree for the probes and were overwritten to package-only; they are not part of any commit.
- A11 did not read the other reviewer's output and did not use PostgreSQL 17.
- The delta file was read in full; Source.Head and the commit_xid default were read in the code. The 15 product files from the dda5236d review are unchanged in this delta and are listed as inspected from that review.
- The CI failure was not reproduced exactly; the diagnosis is supported by the code and by the wait's observed behaviour, not by a deterministic repro of the old test failing.
- The certification/pr-97 records added by dda5236d are removed in this commit; they are not product code and are not inspected here. Their replacement is the record in the evidence folder.

## Verdict

PASS

Reason: the delta is test-only and the diagnosis matches the code. The new test passes alone and while a transaction holds the head back, the wait recovers, and the whole verifier package passes on PostgreSQL 18. The CI failure itself was not reproduced, which is the only residual. No open mandatory finding remains. Open low items are carried over from the previous review (F2, F3); F4 is informational. This verdict covers commit a8bde36a and tree d5c240419448a906e5513737a1077156565a3ef2 as reviewed; it does not replace the owner's pipeline.
