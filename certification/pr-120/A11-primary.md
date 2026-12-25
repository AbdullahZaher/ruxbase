# A11 primary certification review, pull request 120

Candidate commit: a356ea13f7550333548a52ebb87d4870557a3055
Candidate tree: b401148ac9ab297e52675d295ca23c63923047c0
Base: e078f8be342dfa9e5bdd83b9374a228464b9d6cd

## Scope

Security patch release v0.43.4 on the unchanged PocketBase baseline v0.43.3. The review covers the delivery of realtime delete, create and update events (live, journal release, replay, replication), delta sync, the capture trigger migration, the publication setup for generated columns, the changed tests, the documentation, the release metadata and the rebuilt dashboard bundle. The base comparison was made with rename detection off.

The full change was reviewed on an earlier candidate, 896eabe8. The difference from it to this commit was then reviewed separately, and the affected tests were run on this commit. The reviewer did not take part in the implementation and did not modify the candidate. Experiments ran in a separate copy with disposable databases.

## What was checked

- Deletes: the origin server judges the committed state outside of the deleting transaction. Other paths judge the captured row. A condition over related data is bounded by what holds whatever that data was and by what could hold. Between the two, the subscriber gets a resynchronization request without record data.
- Rows changed by the deleting transaction are marked by the capture trigger and by the replication decoder, and are not judged on their changed values.
- Create and update events: the content that is sent is judged, together with the current row. The row version shortcut accepts only the version that holds the sent content. Collections with enrich hooks and auth collections send only the stored version, which is authorized again when it is rebuilt.
- Tenant boundary: checked before the rule in live delivery, replay and delta sync. A capture without a tenant column cannot be attributed and requires a resynchronization.
- Delta sync: checks and lists deleted identifiers in one read only, repeatable read transaction. Values are bound and identifiers use the existing quoting helpers.
- Migration: replaces the function body only. The security definer setting, search path, lock timeout and privileges are kept. Older instances ignore the mark, and the release notes require all instances to be upgraded together.
- Connection use: the reads of a delete use the reserved pool with a time limit, and after it ends the remaining reads fail at once.
- Changes since 896eabe8: the read of the stored row is retried briefly, a renamed collection is not treated as a deleted row, and failed reads are reported as errors and no longer as a denial.
- Changed existing tests: the new expectations follow the documented fail closed behavior. Several tests remove the counting enrich hook of the test application, because collections with hooks behave differently now. New tests cover collections with hooks. No hidden regression was found.
- Dashboard bundle: apart from the version label and asset names the renamed files are the same as in the base.
- Metadata: the version gate accepts the release with upstream verification, and all 57 file hashes in the reference document match.
- No secret or private path was found in the change by a pattern search.

## Findings

A11P-120-01, medium, resolved. On 896eabe8 a dropped database connection during the read of the stored row closed the stream. It was found by a test run outside of this review. The read is now retried, and the related test passes on this commit.

A11P-120-02, low, resolved. A failed read while judging superseded content was treated as a denial. It is now an error.

A11P-120-03, low, resolved. The documentation described the delay from slow enrich hooks as limited for each record. The limit applies to each check for each subscriber in turn, and the text now says so.

A11P-120-04, low, open, not mandatory. The mark of changed rows in the replication decoder has no test in the repository. A reviewer test of it passed on both database versions.

A11P-120-05, low, open, not mandatory. Availability. One delete that cannot be verified makes delta sync ask all clients of the collection, or of the tenant, for a full reload for up to about five minutes. This is now documented. For a record whose tenant was cleared before the delete, it applies to all tenants, which the text does not mention. This comes from reading the code.

A11P-120-06, info, open, not mandatory. A concurrent update that commits between the preparation of a delete event and the removal of the row can leave the event with the earlier content, which the subscriber was allowed to read when it was prepared. This comes from reading the code.

A11P-120-07, info, open, not mandatory. AGENTS.md still describes the earlier maintenance suffix, which the accepted version decision replaced. The file is not part of this change.

## Tests

On this commit, with PostgreSQL 17 and 18:

- Realtime tests of the apis package for delete, content, snapshot, sync, release and read failures: passed.
- TestRealtime_DatabaseInterruptionLosesNoCommittedRow, four runs on each version: passed.
- Migration package tests: passed.
- End to end delivery in both realtime sources with two instances, and updates and deletes of a replicated table with a search field: passed.
- Reviewer property test: 250 generated rules on 6 records, 1500 decisions for deleted records compared with live access before the delete. No permitted result without live access and no silent loss.
- Reviewer tests of the changed row mark (plain, locked, updated, savepoints, frozen rows), of the migration down, up and repeated up, and of the mark with the replication source: passed.

Also on this commit: version gate with upstream verification, SQL pattern check, formatting, and go vet of the apis, core and end to end test packages: passed.

On 896eabe8 only: gate, frontier, replay and resume tests and the cluster package on PostgreSQL 17, and selected publication, capture and record access tests of the core package on both versions: passed. With 8 subscribers and a hook of 1.5 seconds, one delete took 12 seconds.

## Limitations

- Required CI had not run when this review was made.
- The complete apis, end to end and race detector runs, the parity comparison, the JavaScript SDK suite and the strict row level security runs were not executed by this review.
- The recovered throughput and the slowdown of cascading deletes stated in the release notes were not measured.
- An upgrade was checked by running the migration down and up on a test database, not from a database of the previous release.
- The dashboard was not rebuilt; the committed files were compared with the base.
- Instances ran in one test process, not as separate servers.

## Verdict

PASS

No mandatory finding remains open in what this review checked.
