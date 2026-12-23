# A11 certification review (primary): pull request 108

- Repository: ruxbase/ruxbase
- Candidate commit: b7fc530c7bdfea0615b2061620a53102125828e0
- Candidate tree: 4ff97f1577819303b9e2c3356cd7d8479ab5c5c4
- Base: a620494ba0d8bce92a026c97d07d568bdac3e084
- Earlier rounds: 3c9a021eab2301d0d5bb276e8ec08765ebbd9e6f (changes requested), bf61f0d3d1790df895f4e3b5872c8bd5e6877db0 (superseded; one part of A11-108-02 was still open)
- Reviewer: A11, primary, model claude-sonnet-5-6. Not the author. Read-only.
- Scope: realtime delivery, delete events, cross-node resume forwarding, tenant scoping of replay, and errors raised by subscriber filters and rules, over the whole diff from the base.

## Findings

No mandatory finding is open. The three mandatory findings of the first round are resolved. The items that remain are low or informational.

### A11-108-01 (high): resume on an install without tenancy. Resolved

A missing tenant relation now means no memberships (`apis/realtime_replay_scope.go`). On an application without tenant tables, signed-in and guest clients each replayed 2 of 2 missed records. Other database errors still answer `replay_unavailable`.

### A11-108-02 (high in round 1): deletes through a plain model. Resolved

Both effects are gone: the lost delete with older data sent in its place, and the entries that stayed on clients. A plain-model delete made outside a transaction now runs in one (`apis/realtime.go`, `OnModelDeleteExecute` and `realtimeDeleteAndSeal`), so the journal row and the sealed messages share a transaction id. No delete entry, sealed or unsealed, remained after record and plain-model deletes, inside and outside `RunInTransaction`, a delete hook that does not call `Next`, a late hook error, a foreign key violation, a delete of a missing row, and 90 concurrent deletes of 30 ids.

### A11-108-03 (medium): multi-valued `tenant_id`. Resolved

Replay excludes a row only when the stored value is a JSON string that is not allowed. The record the client receives live is replayed. A member of one tenant replayed its own record and not another tenant's. Rows with other value types are authorized one by one by the same membership check as live delivery, so access is not widened.

### A11-108-04 (low, not mandatory, already on the base). Open

A client that subscribes between two deletes of one id inside one transaction receives one of them. The base behaves the same.

### A11-108-05 (low, not mandatory). Open

By code reading: value and type errors that do not come from the subscriber's input (for example a stored delete snapshot that no longer fits a changed column type) are now silent non-matches with a rate-limited warning. Access is never widened. A failure metric would help operators.

### A11-108-06 (info). Open

Costs were not measured. Each delete with clients connected adds a query and a pass over all clients. A write made by an enrich hook during delivery can wait up to the write bound.

### A11-108-07 (info, no change required)

- For a `tenant_id` field that is not a string, rows of other tenants count toward the replay window, as on the base.
- A delete hook that returns without calling `Next`, followed later by a real delete of the same record, sends the older data for that delete. The base behaves the same.

### A11-108-08 (low, not mandatory): effects of the new transaction on plain-model deletes

Only plain-model deletes made outside a transaction, while a realtime client is connected, are affected.

- `OnModelDeleteExecute` handlers with a priority above 999 now run inside a transaction and see a transaction app. An error they return after `Next` rolls the delete back. Handlers at lower priority, and the after-success and after-error hooks, behave as before.
- Because behavior depends on whether a client is connected, such a handler can see either form.
- By code reading: a transient deadlock or lock timeout is no longer retried, because a failed statement aborts the transaction. The original error is returned. Record deletes, which always run in a transaction, already behave this way.

A short note in the changelog is suggested.

### Judged sound across the whole diff

- Tenant isolation: the replay condition only selects rows; each row is still authorized as before, and values are bound as parameters.
- Lock split: the only nesting is `batchMu` then `mu`; writers never take `batchMu`; no deadlock was found.
- Delete bookkeeping: the commit callback follows savepoints correctly, so the settle query runs after the journal rows are visible.
- Filter errors: 24,203 generated filters produced no SQL error class that still records a collection-wide replay gap.
- Cross-node forwarding: the longer wait runs in its own goroutine, within the lifetime of the stored request, and the 503 answer is documented.
- Compatibility: the behavior differences found are the ones documented by the change and A11-108-08.

## Tests

All runs listed here were made on commit b7fc530c, on disposable PostgreSQL 17 and 18 servers, from a private copy that was removed afterwards. Another full verification run was using the same servers at the same time.

| Check | Result |
| --- | --- |
| `go build ./...` and `go vet -structtag=false ./...` | pass |
| `golangci-lint run -c ./golangci.yml ./...` | 0 issues |
| `./scripts/check-sql-patterns.sh`, `node scripts/check-documentation-status.mjs` | pass |
| `go test -p 1 ./apis/... ./tests/e2e/... ./core/...` on PG17 | pass, all packages |
| The same on PG18 | pass, all packages |
| `go test -race` on selected realtime, forwarding, replay and delete tests in `apis`, PG18 | pass, no data race reported |
| Probe: signed-in and guest resume without tenant tables, PG17 and PG18 | pass |
| Probe: stored delete entries after record and plain-model deletes, in and outside a transaction, PG17 and PG18 | none left |
| Probe: plain-model deletes with hooks, errors, missing row and concurrent deletes, PG17 and PG18 | pass |
| Probe: id reuse, multi-valued `tenant_id`, tenant isolation of replay with a text field, PG17 and PG18 | pass |
| Probe: 24,203 generated subscription filters, PG17 and PG18 | no unclassified SQL error |
| Probe: subscribe between two deletes in one transaction, PG17 and PG18 | one delete missed (A11-108-04) |

## Limitations

- This is an agent review by the same model family as other agents on this project. It is not a human or external audit.
- The repository SDK suite, the PocketBase parity target (`make test-accept`), the soak verifier, the multi-process cluster scripts, qualification, load and timing runs, and the documentation website build were not run.
- The race detector ran once, on PG18, on selected realtime, forwarding, replay and delete tests.
- The logical replication realtime source was reviewed only where the diff touches it.
- A11-108-05 and the retry remark in A11-108-08 rest on code reading.

## Verdict

PASS

The candidate is safe to ship in the scope reviewed. The open items are low or informational and do not block.
