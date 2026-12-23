# A11 primary certification of pull request 112 (round 3)

- Candidate commit: 5979a89ec1057af91ad33d08c61ff01dcdf176d9
- Candidate tree: b92552e60610ac771c971aeb94306b92a2061df5
- Base: 00286a5c1ccbd13d95f6d77ee34e5a5cb1e54820
- Reviewer: A11, role primary, model claude-sonnet-5-6. Did not take part in the implementation. Read-only; probes ran in a private copy that was removed afterwards.

## Scope

Access checks of a delete that runs in a transaction use a small separate connection pool with a time limit per check, and the delivery preparation of such a delete runs for one client at a time. Changed files: CHANGELOG.md, apis/realtime.go, apis/realtime_blockers_test.go, apis/realtime_delete_pool_test.go, core/base.go, core/db_reserved.go, core/db_reserved_test.go, core/pool.go, core/prepared_bootstrap.go, docs/OPERATIONS.md, docs/contracts/reference.json.

## Findings

No open mandatory finding.

Resolved:

- A11P-112-01 to 04: resolved in round 2 and unchanged.
- A11P-112-06 (high): resolved. A transaction no longer has several delivery workers querying on its connection. The round 2 reproduction now completes and every subscribed client receives the event. The other users of the shared delivery function run outside a transaction, so their behavior is unchanged.
- A11P-112-07 (medium): addressed. The time limit now applies to each check, and after the first expiry the remaining checks of that delete end at once. Verified by a probe: the delete completed and the affected clients were disconnected. The remainder is A11P-112-10.

Open, not mandatory:

- A11P-112-05 (low): the size of the reserved pool is fixed. The documented connection budget includes it.
- A11P-112-08 (info): settings that a custom connector puts on its database wrapper are not carried to the reserved pool, and a delete that races the pool close could open it again. Judged from the code.
- A11P-112-09 (low): delivery preparation of a transaction delete is now serial, so its duration inside the transaction grows with the number of subscribed clients. A reviewer probe on a local database measured about one millisecond for each signed-in client, with all events delivered. Before this pull request this path could not safely run in parallel for signed-in clients. Guest clients, whose checks are mostly shared, lose some parallelism. A slower database increases the time; that was not measured. A later change could prepare these clients outside the transaction connection.
- A11P-112-10 (low): one slow check ends the remaining checks of that delete, so healthy clients behind it are disconnected too and resume from their last event. Each further record deleted in the same transaction has its own time limit.

Other use of a transaction connection on the delete paths was examined: client auth refresh, record enrich and expand, cascade deletes, the sealing and cleanup of prepared messages, and the client auth state updates. No other concurrent use was found.

## Tests

- New delete pool, queued schema change, many subscriber and pool lifecycle tests, PostgreSQL 17 with the race detector and PostgreSQL 18: passed.
- Realtime delete tests, PostgreSQL 17: 24 passed.
- Reviewer probes on PostgreSQL 17: the round 2 reproduction, a larger subscriber count, and expiry of the check time limit: behaved as described above.
- go vet -structtag=false ./apis ./core and gofmt -l apis core: passed.

## Limitations

- The full test suite, the SDK suite, lint and long stability runs were not run by this reviewer.
- Delete throughput under many simultaneous transactions and on a remote database was not measured.
- The prepared profile was assessed by reading the code only.
- Other test runs shared the machine.
- This review does not certify production readiness.

## Verdict

PASS

The defects found in the earlier rounds are resolved and were checked by tests and probes. The open findings are low or informational.
