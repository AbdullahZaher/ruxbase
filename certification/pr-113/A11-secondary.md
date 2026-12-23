# A11 secondary certification review: pull request 113, round 2

- Candidate commit: `daf265fa69f528dd154904fac4b40d4f3630cb41`
- Candidate tree: `e2a9e415ad238efbdbd0cee035137a2743c97cb6`
- Base: `82bb56b297b4bde452805cc7a461c137863b09bb`
- Role: secondary, independent, read-only. Invoked 2026-12-23T17:29:03Z.
- Scope: adversarial review of the backport of the PocketBase v0.43.2 file handling fix with the v0.43.3 correction,
  including the two commits that answer the round 1 finding and the nested rollback finding.

## Summary

The round 1 finding is fixed, the cleanup after a rolled back nested transaction no longer needs a second
connection, and removing the two database checks does not reopen the file handling weakness in the cases tried.
The targeted repository test run could not be completed because the local database server became unavailable.

## Findings

- F1 (medium, resolved): a failed create inside a transaction removes its uploaded files again and returns only the
  original error. Confirmed on PostgreSQL 17 and 18 for batch requests, a unique index, a database trigger and an
  application transaction.
- F2 (info, open): the commit ledger that the release notes point to has no entry for the backport.
- F3 (info, open): the CHANGELOG and release note say file operations of a new record require a valid and unused id.
  Upload and removal of older files do; removal of the files uploaded by the same operation and of an empty record
  directory no longer query for an unused id. The difference has no effect on existing files.

## Assessment of the removed checks

- Removal of the uploads of the failing operation is only reached after the upload step, which still requires a
  valid and unused id. It acts only on the names that this operation uploaded.
- Removal of the record directory still requires a well formed id and only removes an empty directory, so it cannot
  remove stored files. A custom server hook that changes the record id in the middle of a save is outside what was
  tried; it is server code, not client input.

## Tests

Independent probes on private clones of base and candidate, run before the database server became unavailable:

- With validation skipped, ids of an existing record, ids with path characters and a deliberately identical file
  name: the candidate left existing files intact on PostgreSQL 17 and 18; the base did not.
- HTTP API attack cases, concurrent creates with the same custom id, several file fields, a hook saving the same new
  record twice, rollback after a successful create, and a nested rollback with one connection per pool: passed on
  PostgreSQL 17 and 18. One probe first failed on 17 while creating its test database and passed three repeats.
- `tools/filesystem` package tests and `python3 scripts/version_alignment_gate.py --verify-upstream`: passed.
- The targeted `core` and `apis` repository tests: not completed. The local disk was nearly full and both database
  servers stopped accepting connections.
- Running the two new regression tests against the round 1 code: not completed for the same reason.

## Limitations

- The new repository tests and the targeted `core` and `apis` tests were not run successfully in this round; their
  behavior was checked through equivalent independent probes. Full suites, lint and SDK tests were not run.
- Only local file storage was exercised, not S3, and only on a case-insensitive macOS file system.
- Strict row level security mode and tenant scoped requests were not probed.

## Verdict

PASS

The round 1 blocker is resolved and no new defect was found. The two open items are informational.
