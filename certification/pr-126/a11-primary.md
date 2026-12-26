# A11 primary certification report, PR 126

- Candidate commit: e43869d3779beb72ad8e13705152235ca032470c
- Candidate tree: 8571bf150f3f79761a6727ce31a22a4882b05d94
- Merge base: 5af21e8c12bc06af7c3f006833daa3dc8cb63fab
- Role: primary, read-only, no part in the implementation

This is a fresh assessment. An earlier one of commit 65c7a1c2c7feaef487bf2d0b6e1cee17b213913a asked for a correction (P-1 below).

## Scope

All 42 changed files were read as a diff, and the main functions in full: createZip and the zip writer,
replaceRestoredFiles, the FileField interceptors, runInTransactionWithContext, the error classification in
core/db_errors.go, the token middlewares, the record write handlers and the batch processor.

Change since 65c7a1c2: six refreshed hashes in docs/contracts/reference.json, wider log redaction with a test, and one
changelog line. Nothing else changed.

## Security review

- 503 instead of 401: a failed lookup never sets the auth record or the principal. Every path that returns 503 is a path
  that returned 401 before. Missing records and values rejected by the database keep 401, and so do malformed and expired
  tokens. No access is granted.
- 503 instead of 400 or 404: the rule result is still required. A create rule without a match and no error stays 400.
  The response has a fixed message and only validation data, not the database error.
- Realtime: the changed reads now return "not allowed" together with the error, never "allowed" with an error.
- Log fallback: only error entries, only the message and the error text, bounded in count and length. Common credential
  formats are redacted, now including basic authorization, cookie and signature values. The changelog wording matches.
- Backup work files keep their private modes, and unfinished restore folders are not archived.

## Data safety review

- Backup: a file is copied under the archive lock before the app deletes or replaces it, and the copy loop checks the
  same lock, so a listed file cannot be lost. A failed save fails the backup.
- Restore: old entries are renamed aside and deleted only after every new entry is in place. The rollback uses renames
  only. If it cannot finish, the old files stay in their folder. A repeated restore uses a new folder and does not touch
  the earlier one.
- Unknown commit: new files are kept, and the old files are not deleted. Definite failures still clean up.
- Batch: the wait starts after the rollback, so the worker cannot be blocked by locks of its own transaction.

## Tests

- [pass] go test -race -count=1 -v ./core -run 'Backup|Restore|FileField|FailedLogBatch|IsDBUnavailable|ClosedConnection|Ops|ServiceAccount|FindAuthRecordByToken|Transaction' (PostgreSQL 17, 73 top-level tests)
- [pass] go test -count=1 -v ./core -run 'Backup|Restore|FileField|FailedLogBatch|Ops|ServiceAccount' (PostgreSQL 18, 42 top-level tests)
- [pass] go test -race -count=1 -v ./apis -run 'Batch|AuthLookup|RecordWriteOutage|ServeHTTPRedirect|RealtimeSentContent|RequireAuth|RequireSuperuser|RejectUnknown|LoadAuth|RecordCrud(Create|Update|Delete)' (PostgreSQL 17, 18 top-level tests)
- [pass] go test -count=1 -v ./apis -run 'Batch|AuthLookup|RecordWriteOutage|RealtimeSentContent' (PostgreSQL 18, 8 top-level tests)
- [pass] go test -race -count=1 ./tools/filesystem/...
- [pass] go test -count=1 -v ./tests/e2e -run 'Backup|Restore' (PostgreSQL 18, 4 passed; TestAudit10ScopeABackupRestore skipped itself)
- [pass] verifyReferenceInputs of website/scripts/export-references.mjs in an exported copy (57 hashes and the reference checks)
- [pass] go vet -structtag=false on ./core ./apis ./tools/filesystem/... ./internal/dbproxy ./cmd/...; gofmt -l; scripts/check-sql-patterns.sh
- [pass] go test -count=1 -v ./tests/e2e -run 'Backup|Restore' (PostgreSQL 17) (run on 65c7a1c2; the Go code it exercises is identical in this candidate)
- [pass] Own churn test, race detector, PostgreSQL 17: 4 writers delete, replace and create file records during 6 backups; every file named by the archived dump was in the archive (run on 65c7a1c2; the Go code it exercises is identical in this candidate)
- [pass] Own test: restore file swap repeated after a simulated kill between the two renames; new files in place, old files kept (run on 65c7a1c2; the Go code it exercises is identical in this candidate)
- [pass] Four mutations (batch wait, unknown commit, backup file preservation, token lookup marking); pass means each new test failed as expected (run on 65c7a1c2; the Go code it exercises is identical in this candidate)
- [not_run] Full PostgreSQL suites, SDK, lint and platform jobs (Left to CI; test (17), test (18) and some other jobs were pending when last read)
- [not_run] S3 storage, a separate logs database, power loss, Linux and Windows file sync (No such environment in this review)

## Findings

- P-1 (medium, mandatory, resolved): The previous candidate 65c7a1c2 left six stale source hashes in docs/contracts/reference.json, which broke the documentation build. All 57 hashes now match, the public pages on status codes and retries do not contradict the new behavior, and the CI documentation jobs build and lighthouse pass on this candidate.
- P-2 (low, not mandatory, open): After a batch timeout or a client disconnect the response waits for the running request, so Batch.Timeout no longer bounds the response time when a hook blocks for long. When the batch owns the transaction it is rolled back first, so its locks and connection are not held. The changelog mentions the wait but not this effect.
- P-3 (low, not mandatory, open): While a backup compresses the database dump or a large file, a delete or overwrite of an existing local file waits for the archive lock. No deadlock: the holder only does file I/O and needs no database connection. On a large database such requests can stall for the whole compression.
- P-4 (info, not mandatory, open): If a restore is killed during the file swap, the next restore succeeds and the old files stay in a .ruxbase_replaced_ folder that nothing reports or removes later.
- P-5 (info, not mandatory, open): The recent pool wait counters are shared by all callers of the metrics collection, so a second consumer can take the sample that would have raised the alert for the first.
- P-6 (info, not mandatory, open): The doc comment of firstApiError in apis/record_helpers.go is now attached to writeError, which was inserted between the comment and its function.

## Limitations

- Full suites were not run locally; CI jobs test (17), test (18), release-snapshot, compose, containment, starter-integration and one build job were pending when last read and must pass before merge.
- The churn test, the swap test, the mutations and the PostgreSQL 17 e2e run were done on 65c7a1c2. Since then only core/log_fallback.go, its test, the changelog and the reference hashes changed.
- S3 storage, a separate logs database and multi-node shared storage were reviewed by reading only.
- Durability after a real power loss was not tested; only the sync calls were checked.
- The restore was tested with a simulated interruption of the file swap, not by killing the real process.
- The full documentation build was checked from the CI logs, not run locally.
- The gate path patterns classify no changed file as critical, so scope.critical is false, although the change affects data integrity. A second assessment is still advisable under the policy text.
- Security-sensitive observations, if any, are reported privately and are not listed here.

## Verdict

PASS

No open mandatory finding. The review and the focused runtime tests found no defect that loses data or grants access.
This is an assessment of the exact commit above. It does not replace the pending CI jobs or the owner's decision to merge.
