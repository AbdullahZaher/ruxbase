# A11 independent certification review (secondary), round 3 - pull request 108

## Candidate

- Commit: b7fc530c7bdfea0615b2061620a53102125828e0
- Tree: 4ff97f1577819303b9e2c3356cd7d8479ab5c5c4
- Base: a620494ba0d8bce92a026c97d07d568bdac3e084 (also the merge base)

The identities were checked locally. The reviewer did not take part in the implementation, did not read the primary reviewer's material, and did not modify the candidate worktree. Probes and mutations ran in separate copies, which were deleted afterwards.

Round 1 (commit 3c9a021e) asked for changes. Round 2 (commit bf61f0d3) accepted the change with two open items, R7 and R8, which this candidate addresses. This round reviewed the difference from bf61f0d3 line by line (`apis/realtime.go`, `apis/realtime_blockers_install_test.go`, `apis/realtime_replay_scope.go`, `docs/contracts/reference.json`) and re-ran the checks on the whole change from the base.

## Findings

### Status of earlier findings

- R1 (high, resume without tenant tables): resolved, verified again on this commit.
- R2 (medium, custom model deletes): resolved.
- R3, R4 (low) and R5 (info): open, unchanged, accepted as non-blocking.
- R6 (medium, stale documentation evidence): resolved on this commit too. All 57 recorded hashes match and the reference input check succeeds.
- R7 (medium, message retention after a plain custom model delete): resolved. A delete without a transaction now runs inside one. No prepared message was left in any probed mode. The strengthened test checks every delete key and stops passing with the previous candidate's code.
- R8 (info, code comment): resolved.
- E1 (info): `pg_dump` is still not installed; backup tests were skipped.

### R9 - low, not mandatory, open: a custom model delete no longer retries transient database errors while clients are connected

Location: `apis/realtime.go`, the `OnModelDeleteExecute` hook; `core/db.go` `delete`; `core/db_retry.go`.

The new transaction surrounds the built-in per statement retry, which cannot work inside an aborted transaction. With at least one realtime client connected, a custom model delete that meets a transient error (serialization failure, deadlock or lock timeout) now returns it instead of retrying. Reproduced: the base commit retries it, with or without clients; the candidate retries it only without clients. The failure is explicit, the row stays and the caller can retry. Record deletes already ran in a transaction on the base commit and are not affected.

By code reading, on the same path: model delete hooks registered to run after the realtime hook now run inside this transaction when the deleting caller had none.

### What held up

- Custom model deletes: plain, inside a transaction, rolled back, inside an auxiliary database transaction, refused by the database, and with a hook returning an error. Rows, delivered events, after-delete success or error hooks and the hook's application instance matched the outcome, and no message stayed on the client.
- Concurrent custom model and record deletes of the same ids delivered one delete per row and left nothing behind.
- Resume with and without tenant tables, delete then recreate, savepoint rollbacks, churn on one and two cluster nodes, and 26 malformed subscription filters showed no lost or duplicated event and no recorded replay gap.
- The replay scope code is unchanged apart from its comment.

## Tests

All runs used the two disposable PostgreSQL servers and this candidate.

| Run | Server | Result |
| --- | --- | --- |
| apis, core, core/cluster, tools/subscriptions, tests/e2e, migrations, `-skip Backup` | PG18 | ok |
| apis, `-race -run TestRealtimeRelease` | PG17 | ok, no data race reported |
| probes from rounds 1 and 2 (resume, custom model, savepoint, churn, filters) | PG17 | ok |
| custom model delete modes and concurrent deletes | PG17 | ok |
| two mutation runs of the custom model test | PG17 | each detected |
| documentation reference input check and hash comparison | n/a | ok |
| go vet on apis and core, golangci-lint on apis | n/a | ok |

## Limitations

- R9: a probe with a one time transient error shows the missing retry described above.
- R3, R4 and R5 are accepted and were not changed.
- Mixed-version and rolling upgrade cluster behaviour was assessed by reading the code only.
- No load, soak or performance measurement was made.
- Tests with "Backup" in their name were skipped (no `pg_dump`); the changed code does not touch backups.
- The SDK suite and the website build were not run. The reference input check ran on Node 26, not the pinned CI version.
- The replication realtime source was not probed beyond the existing tests.

## Verdict

PASS

The mandatory findings of round 1 and the two items left open in round 2 are fixed and verified on this commit, and the change from the base showed no defect that should block a first public release. R9 is a narrow loss of an automatic retry with an explicit error and no data loss; it can be a follow-up. This assessment covers this exact commit only.
