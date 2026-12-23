# A11 secondary certification - pull request 112

- Candidate commit: 5979a89ec1057af91ad33d08c61ff01dcdf176d9
- Candidate tree: b92552e60610ac771c971aeb94306b92a2061df5
- Base: 00286a5c1ccbd13d95f6d77ee34e5a5cb1e54820
- Reviewer: A11 (secondary), independent, read-only. The reviewer did not take part in the implementation.
- Round 3. It reviews the change since the previously reviewed candidate 3c02c896 and its effects, and replaces
  the earlier reviews.

## Findings

Resolved in this candidate:

- G1 (high, resolved): a delete inside a transaction could run queries for several subscribers at once on the
  single connection of that transaction, losing events. The earlier review by this reviewer did not detect it.
  It was reproduced here on 3c02c896; on the candidate every subscriber received every event.
- The items of the first review about the shipped application type, the pool life cycle, the guarded connector,
  test coverage and lookups remain resolved.

Remaining, none of them blocking:

- N1 (low): a delete inside a transaction now serves subscribers one after another, so its duration grows with
  their number (about two seconds for two thousand subscribers on the test machine).
- R1 (low): the time limit protects each delete, not a whole transaction with several deletes.
- R2 (low, by code reading): one access check that exceeds its limit, including the wait for a connection of the
  small shared pool, ends the remaining checks of that delete; the affected clients are disconnected and have to
  resume from their last event.
- R3 (information, by code reading): one collection lookup carries no time limit of its own.
- R4 (information, by code reading): if the new pool cannot be opened, the previous pool is used and a warning
  is logged.
- R5 (information, by code reading): embedders with a custom connector should return a separate handle for each
  call.
- F5 (information): behaviour when the database has no free connection slot is untested.

A cancelled access check is reported as a database failure, so the client is disconnected; it is not treated as
a non-matching rule or filter.

## Tests

Independent probes on disposable databases, in a private copy that was removed afterwards. All completed on the
candidate.

- Many subscribers with single and concurrent transaction deletes on PostgreSQL 17, including concurrent schema
  changes, with and without a subscriber filter.
- Shipped application type on PostgreSQL 18: API deletes, cascades, smallest pool, expand and filter, relation
  rules, single-node cluster mode, transactions with several deletes, concurrent schema changes, subscriber load.
- `go test ./apis -run TestRealtimeRelease_` on PostgreSQL 17: passed.
- A selection of those tests, including the new one, with the race detector: passed.
- `go build ./...`, `go vet -structtag=false ./apis/ ./core/` and `gofmt -l apis core`: passed.

## Limitations

- The full suite and lint were not run by this reviewer.
- The core package is unchanged since the previous round and its tests were not repeated.
- Strict RLS mode, tenant-scoped rules, the batch API under concurrency and shutdown during deletes were not
  probed for this delta beyond the existing tests and code reading.
- R2 to R5 rest on code reading.

## Verdict

PASS

The change since the previous round fixes a real defect, introduces no hang in the probed scenarios, and the
remaining items are low or informational.
