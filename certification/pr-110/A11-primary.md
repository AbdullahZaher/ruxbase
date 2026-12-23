# A11 independent certification: pull request 110 (role: primary)

- Commit: 66c4fd5d67bd39d53d7a88461e614208eb70c4ad
- Tree: 6fee92d17b85599a75bab6b8263a4dd8a3233fca
- Base: 447d518faf08d2fbd894cdc2d0ce6181a95a855c
- Reviewer: A11, read-only, not involved in the implementation. All work was done in a separate clone.

## Summary

The change puts every read-modify-write of a subscriber's prepared delete messages under one process-wide lock. I found no missed write path, no lock ordering problem and no delivery that the base would make and the candidate would not. The stability test and the key scan changes behave as described. The findings are informational or low and none blocks merge.

## Review

- Coverage of the lock: the prepared entries are written in five places (create, append, release, move to the transaction key, cleanup). All five now go through the new helpers. The two accesses in the ordered release loop only read the entry and then call the locked release. Their check-then-act gap is unchanged from the base: entries reach a transaction key before the commit that makes the row releasable, and the post-commit cleanup acts only on rows the release position has already passed, which it does after fan-out.
- Lock order: the new lock is taken before a client's own lock and never the other way round. No client method calls back into realtime code, and none blocks while holding its lock (queueing a message is non-blocking). The new lock is released before delivery authorization, replay gate locks and queueing. The broker returns a copy of its client list, so no broker lock is held.
- Delivery semantics: create, append, move, take and cleanup have the same logic as the base; only their atomicity differs. Removing a missing entry is a no-op, so the unconditional removal on release equals the base behaviour. Authorization is still rechecked for each message at release.
- Lost events: at the base, creating an entry could overwrite a message another delete had just appended. That is closed.
- Duplicates: under concurrent deletes of one record id, all appended copies are now kept. Copies released for one journal row carry the same cursor and topic, so the existing per-subscription duplicate filter delivers one. The existing test with eight concurrent deletes of one record, which requires exactly one delete event, passed repeatedly on both database versions.
- Unauthorized events: no new path queues a message; no authorization condition changed.
- Contention: the work under the lock is in memory only. A full create, append, move and take cycle cost about 0.36 microseconds on one thread and 0.9 microseconds with eight threads contending.
- Stability test: guest streams are opened in each cycle and a closed stream is now rejected. A seven minute run, longer than the idle timeout, passed.
- Key scan: under GNU grep 3.11 the new pattern matched synthetic headers followed by a body with LF, CRLF, no separator and escaped line ends, including inside a binary file. It matched nothing in the server and importer binaries built for nine release targets or in the license files.
- Changelog and docs: the changelog line matches the change and the recorded hash of the realtime source file equals the file at the candidate.

## Findings

No critical, high or medium finding.

- A11P-110-01 (low, not mandatory, open): the new unit test exercises only the append path. It fails reliably when that lock is removed, but it stays green when the lock is removed from entry creation or from the move to the transaction key. Additional stress tests of mine detect both and pass on the candidate. Recommended: add tests for those two paths.
- A11P-110-02 (info, open): the lock is shared by all clients, and each release or cleanup now takes each client's write lock even when the client has no entry. The cost measured is small; large fan-out was not benchmarked.
- A11P-110-03 (info, open, predates the change): the lock makes each step atomic, not a whole delete. Concurrent deletes of one record id still share one entry until it is moved to a transaction key.
- A11P-110-04 (info, open): guest streams are now closed right after the check of their cycle, so an event that reached a guest later would no longer be observed.
- A11P-110-05 (info, open, predates the change): the key scan does not match a key with header lines or a blank line between the PEM header and its body.
- A11P-110-06 (info, open, environment): my first test filter also matched backup deletion tests, which need the PostgreSQL dump tools that were not on the search path. Those were the only failing tests of that run.

## Tests

Run on the candidate commit, on disposable PostgreSQL only.

| Check | Result |
| --- | --- |
| Delete, seal and recreate tests of the API package, race detector, 3 repetitions, PostgreSQL 17 and 18 | realtime tests passed, no data race; backup tests did not run for lack of tools (finding 06) |
| Cross-node delete and recreate end to end tests, race detector, 3 repetitions, PostgreSQL 18 | pass |
| New unit test and my stress tests of create, move and take, race detector | pass |
| The same tests with one lock removed at a time | append, create and move removals detected; take removal not detected |
| Stability test, 7 minutes, PostgreSQL 17 | pass: 315 cycles, goroutines 51 to 49, live heap about 10 MB to 9 MB |
| OpenAPI contract tests, PostgreSQL 18 | pass |
| Key scan pattern on synthetic data and on built binaries | pass |
| Release script unit tests (58), documentation status and release evidence checks | pass |
| go vet, gofmt, git diff check, lint of changes since the base | pass |

## Limitations

- I did not run the full test suite; the implementer runs full verification separately and I did not rely on it.
- The release workflow was not dispatched; the changed step was checked locally.
- The stability run used 7 minutes, not the workflow's 12, on PostgreSQL 17 only, without the race detector.
- No benchmark of delete fan-out with many connected clients.
- Local runs were on a different operating system and architecture than the runner and shared the machine with other test runs.
- This review does not certify production readiness.

## Verdict

PASS

Safe to merge at the commit and tree named above. The open items are low or informational.
