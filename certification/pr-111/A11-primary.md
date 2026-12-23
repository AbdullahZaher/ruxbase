# A11 primary certification of pull request 111

- Candidate commit: dc3a561f9bef720d72b6c1b3aae803cfadd27b13
- Candidate tree: 8c95e6094a70c55558b89364b55e9ba347b17de9
- Base: cbd900a8369b58e58437c8bf6b72c8b14c9d8ce8
- Reviewer: A11, role primary, model claude-sonnet-5-6. Did not take part in the implementation. Read-only; probes ran in a private copy that was removed afterwards.

## Scope

A transaction that deletes one record id more than once now serves those delete journal rows from their stored snapshots. The rows are found by one query per released batch that contains deletes. Changed files: CHANGELOG.md, apis/realtime_frontier.go, apis/realtime_repeated_delete.go, apis/realtime_blockers_test.go, apis/realtime_collection_lookup_test.go.

## Assessment

- Detection: it reads the journal, not the in-memory subscriber state. In capture mode each real delete writes one trigger row and the post-commit hook only updates that row, so one delete is not counted twice. The count includes rows outside the current batch.
- Batch splits: confirmed by a probe with the two deletes more than one release batch apart. Each subscriber received the exact expected sequence with no duplicate.
- Query failure: the batch is held, the node-local context is restored and the same rows are retried. Confirmed by forcing the new query to fail six times; both new tests still passed. When the existing retry budget expires, streams are closed and clients resume from the journal.
- Two nodes: a subscriber on the node that did not write received the expected sequence in cluster mode.
- Authorization: the repeated path uses the same snapshot delivery that other nodes already use, including the tenant check, the collection rule, the client filter and the final recheck of the session before queueing. Prepared messages of the client are removed after the snapshot is queued, so nothing is delivered twice.
- Replay: not changed. Replay already reads delete rows from the journal.
- SQL: at most one query per batch of up to 100 rows. All values are bound. On PostgreSQL 17 and 18, with 200,000 delete rows of one transaction, both before and after ANALYZE, the plan used an index-only scan of the existing hooks lookup index with four equality conditions, one probe per key, under 1 ms per full batch of 100 keys.

## Findings

No mandatory finding. No critical, high or medium finding in the change.

- A11P-111-01 (low, not mandatory, open): the added tests cover one node, one batch and a public base collection. They do not cover a batch split, a second node, an auth collection or a failure of the new query. The batch split, second node and query failure cases were checked by temporary probes and passed.
- A11P-111-02 (info, open): for the affected deletes, access is decided at release time against the snapshot and not when the delete ran. A rule that depends on data changed by the same transaction can give a different result than before. This matches how nodes without prepared messages and replay already decide.
- A11P-111-03 (low, not mandatory, open): if the snapshot delivery of such a row cannot be prepared, the code falls back to the prepared messages without recording a replay gap, and an event can be missed without a resynchronization signal. The fallback exists on the base commit; this change does not introduce it.
- A11P-111-04 (info, open): a failure of the new query has no quick retry inside one release step, unlike the record load. It is retried by the release loop within the same bounded budget.

## Tests

- New regression tests with the new branch disabled: both failed, as did the probe. They pass with the branch, so they test the fix.
- Probes on PostgreSQL 17 and 18: batch split with two nodes, and query plan and timing: passed.
- Forced failure of the new query, PostgreSQL 17: passed.
- go test -race -count=3 -run 'Delete|DryCache|Seal|Recreat|Tombstone|ReleaseNeedsNoCollectionLookup' ./apis on PostgreSQL 17 and on PostgreSQL 18: passed.
- go vet -structtag=false ./apis, gofmt -l apis, and golangci-lint run --new-from-rev of the base: clean.

## Limitations

- The full test suite, the SDK suite and long stability runs were not run by this reviewer.
- Auth collections and tenant-scoped collections were reviewed by reading the code, not by a new probe for this change.
- The query plan was measured with one collection and one transaction of synthetic rows. End-to-end delivery of a very large cascade delete was not benchmarked.
- Other test runs shared the machine.
- This review does not certify production readiness.

## Verdict

PASS

The change is correct for the cases examined, its added cost is one bounded indexed query per batch with deletes, and the added tests fail without it. The open findings are low or informational.
