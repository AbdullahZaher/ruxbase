# A11 secondary assessment, PR 104

- Candidate commit: 596e06f069a9f7e8375ec1eae8c5b298bc41ce8c
- Candidate tree: 7292becefdead3586d53cc991506b96a8548e4a8
- Merge-base: 1b862c353369cda5dbdaf19a4bb8eb39884bfeb7
- Role: secondary. Scope: critical (collection cache consistency, authorization correctness, realtime reliability).
- Agent: A11, claude-sonnet-5-6, session local_181b4679-86a9-4bd4-bab4-a463f9ffb8ee. Independent of the implementation; the primary assessment's files were not read. The candidate was not modified.

## Scope and method

All 16 changed files were inspected. The candidate is commit 4394e2501c4bd5f1e7734382a944241e2c84ee9f plus one commit that changes only three source checksums in docs/contracts/reference.json. That delta was checked in a detached checkout of the exact candidate. The suites ran on disposable PostgreSQL 17 and 18 servers started for this review. Additional reviewer checks covered transaction completion callbacks (order, returned errors, rollback and savepoints, collection saves from success hooks), realtime message content through cached and separately loaded collection definitions, and schema changes made in the same transaction as a record change.

The suites, race runs, parity check, static checks and reviewer checks listed below were run on commit 4394e2501c4bd5f1e7734382a944241e2c84ee9f, not on this candidate. Its Go content is identical to this candidate, so they are cited as applying to it. Only the reference and documentation checks and the e2e contract test that reads docs/contracts/reference.json were run on this candidate.

## Observed behaviour

- Cache reloads are applied in load order. A main database transaction that changes collections reads them from the database, and the shared cache is reloaded when it ends, before completion callbacks run.
- In the callback checks, order and returned errors matched the merge-base, no deadlock occurred, and the cache matched the database afterwards.
- For an unchanged definition, create, update and delete messages matched the merge-base in the field types, expand and auth collection cases checked.
- Fields with no loaded value are omitted from messages. A renamed or removed field follows the current definition.
- When a transaction renames a collection, create and update events use the new name and the ID.

## Findings

No mandatory, critical or high finding is open. Open non-mandatory findings:

- L1 (low): for a record loaded through an older definition after a field was renamed, the message carries the new field name with an empty default value.
- I1 (info): a delete event is authorized at the time of the delete; a permission change later in the same transaction does not alter that decision. This matches the merge-base.
- I2 (info, by reading, not exercised): if a collection is made tenant scoped after a writer loaded its definition, messages for that writer's saves are withheld from non-superuser subscribers and the stream stays open.
- I3 (info): the compatibility note states the behaviour briefly and can be extended with more detail in a later change.

## Tests

On this candidate: the three changed checksums equal the Git blob hashes of core/base.go, docs/COMPATIBILITY.md and apis/realtime.go; verifyReferenceInputs passed over 57 evidence blobs (on 4394e2501c4bd5f1e7734382a944241e2c84ee9f it reported changed reference evidence, which this commit corrects); the documentation status check passed; TestOpenAPIContract_RouteCoverageAndInventory, which reads that file, passed on PostgreSQL 18. CI results for this candidate were not assessed.

On 4394e2501c4bd5f1e7734382a944241e2c84ee9f (identical Go content):

| Check | PostgreSQL 17 | PostgreSQL 18 |
|---|---|---|
| Full suite, bench excluded | 6273 passed, 0 failed, 13 skipped | 6273 passed, 0 failed, 13 skipped |
| Strict RLS, apis and tests | 1542 passed, 0 failed, 9 skipped | 1542 passed, 0 failed, 9 skipped |
| CI focused race regression | 144 passed, 0 failed, 2 skipped | 144 passed, 0 failed, 2 skipped |
| Realtime observer tests, race | 5 passed, 0 failed | 5 passed, 0 failed |
| Cache and delivery tests, race, count=5 | 155 passed, 0 failed | 155 passed, 0 failed |
| Parity check (tests/cmd/parity) | 0 missing | 0 missing |

No data race was reported in the race runs. The parity check counted 5141 reference tests, 5126 passed and 15 skipped, renamed or removed. The three measurement tests were excluded by name. go vet (bench excluded), the SQL pattern check, gofmt on changed files and git diff --check passed.

Control run: the new tests that compile against the merge-base production code were run there. Several of them failed there, as expected for regression tests; the others passed. The internal record binding tests do not compile there.

## Limitations

- Not run: race detector over the whole repository, SDK suite, lint, dashboard, anything under bench, performance measurements, opt-in diagnostic tests, repeated parallel-load runs of the multi-instance interruption test.
- The cost of binding records to the cached definition was not measured.
- There is a short window between commit and cache reload, and another instance that misses a notification depends on the existing periodic resync. Neither was measured.

## Verdict

PASS

The exact candidate is acceptable for merge from this secondary assessment. The open items are non-mandatory. This assessment is not owner approval.
