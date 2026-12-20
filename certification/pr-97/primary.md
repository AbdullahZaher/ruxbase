# A11 primary review: PR 97

Candidate commit: dda5236d710ce9dc59df2a406876d07b0789e86b
Candidate tree: a8368567b76fd03a5d7564e0811a65db78732302
Merge-base: a32bb6c494b47f40cb5f8a184d3aa94620c97bb9
Role: primary. Read-only on the repository.

## Scope and method

- Verified the commit and tree against the request. The diff against the merge-base has 15 files; all are listed as inspected.
- Reviewed the delta from the previous candidate f12fbad6 (six files) and the rest of the changed code it touches.
- Observed the file modes during real backups on PostgreSQL 18, on this commit and on the previous candidate as a control.
- Ran the claimed checks and the affected suites on PostgreSQL 18.

## Previous review

The REQUEST_CHANGES for f12fbad6 (F1, plaintext dump and temp directory modes) is resolved on this commit; see F1.

## Tests executed

- PASS: go build ./... (candidate dda5236d)
- PASS: go vet -structtag=false ./core ./tools/filesystem/... (candidate)
- PASS: gofmt -l on the changed Go files (no output)
- PASS: make lint (repository golangci.yml) (0 issues)
- PASS: scripts/check-sql-patterns.sh
- PASS: docs/contracts/reference.json: every pinned blob compared with HEAD (57 of 57 match)
- PASS: real CreateBackup on PostgreSQL 18, temp directory and files sampled during the run (candidate dda5236d) (dir 0700, dump 0600, temp zip 0600, archive 0600)
- PASS: same real-backup sampling on the previous candidate f12fbad6 (control) (dir 0755, dump 0644 (the defect, F1)) (finding F1)
- PASS: go test -count=1 ./core -run 'Backup|NewZipWriterFileMode|TempDumpIsPrivate' (PostgreSQL 18)
- PASS: TestCreateBackupTempDumpIsPrivate on f12fbad6 (control) (fails there with '755 644', as expected) (finding F1)
- PASS: go test -count=1 ./tools/filesystem/... (PostgreSQL 18)
- FAIL: go test -count=1 ./... (full suite, PostgreSQL 18, one run) (tests/e2e: TestClusterRealtime and TestReplicationDirectChanges (connection slots); all other packages ok) (finding F2)
- FAIL: go test -count=1 ./tests/e2e (package alone, PostgreSQL 18) (TestRLSFunctionPolicyConcurrentRevocation/membership_removed failed once (timing)) (finding F2)
- PASS: re-run of TestRLSFunctionPolicyConcurrentRevocation, TestClusterRealtime, TestReplicationDirectChanges, three times (PostgreSQL 18) (3 of 3 ok) (finding F2)
- NOT_RUN: PostgreSQL 17 suites [assigned to the other reviewer; this review ran PostgreSQL 18 only]
- NOT_RUN: SDK suite (scripts/sdk-test.sh) and PocketBase parity (make test-accept) [not run by the implementer and not run by A11 in this pass]
- NOT_RUN: scripts/upgrade_restore.py [not run by A11 in this pass]
- NOT_RUN: scratch restore of post-upgrade backups on this commit [the restore code (restoreDatabaseDump, RestoreBackupArchive) is unchanged by this delta; the earlier run on f12fbad6 passed]

## Findings

- F1 (medium, mandatory=true, resolved): Verified in the fixed candidate. The main and logs dumps go through dumpDatabase, which creates the target as 0600 before pg_dump runs (pg_dump keeps the existing mode); the temp directory is chmod'ed to 0700 on every backup, including one that already existed as 0755. A real CreateBackup on PostgreSQL 18, sampled during the run, shows the temp directory 0700, the dump 0600, the temp zip 0600 and the archive 0600 (logs/real-backup-modes-pg18.txt). The same harness on f12fbad6 shows 0755 and 0644. The new in-repo test TestCreateBackupTempDumpIsPrivate passes on dda5236d and fails on f12fbad6. The logs-database dump goes through the same function but was not exercised, because the test application has no separate logs database.
- F2 (low, mandatory=false, open): Test instability on a shared PostgreSQL server, not in the changed code. In the full run, TestClusterRealtime and TestReplicationDirectChanges failed because the server's connection slots were reserved for superusers. Run alone, the e2e package failed once in TestRLSFunctionPolicyConcurrentRevocation ('the revocation did not commit during the statement'); the three affected tests then passed three of three. On the previous candidate, the bench verifier test TestPostgreSQL_SSEPoolEvidenceIsWithheldOrFailsForEveryUncertainInput failed once in a full run and passed alone. The implementer reports the concurrency test as a timing flake on main as well. Not caused by this PR; flagged for the test owners.
- F3 (low, mandatory=false, open): Carried over from f12fbad6, unchanged by this delta: the OPERATIONS.md restore claim ('verified on PostgreSQL 17 and 18, with backups taken before and after the upgrade') is reproduced by A11 only for post-upgrade backups into migrated and bare empty databases on PostgreSQL 18. The pre-upgrade backup and PostgreSQL 17 were not run. The restore code is unchanged by this delta and was not re-run on this commit.
- F4 (info, mandatory=false, open): docs/OPERATIONS.md describes the archive mode only. Since this delta, the temp directory and the dumps in it are private too. One sentence would keep the operator documentation complete; not a blocker.

## Limitations

- Read-only review: scratch worktrees at the candidate commit and at the previous candidate (control). Scratch test files were added to them for the observations and are not part of any commit; the scratch worktrees were not removed.
- A11 did not read the other reviewer's output and did not use PostgreSQL 17.
- The delta from f12fbad6 (six files) was read in full where it is new (the dump-mode test) and as the changed hunks elsewhere; the functions that contain the hunks (createZip, dumpDatabase, setAttrs, the sidecar writer close) were read in full.
- The real-backup observation covers the main database dump. The logs-database dump goes through the same function; the test application has no separate logs database, so it was not observed.
- Some files were read earlier, for the previous candidate, and are listed as inspected because they are unchanged by this delta: the other changed files of PR 97 were re-read against this commit's diff from the base.
- PR 96 open low items are unchanged by this PR and were not re-assessed.

## Verdict

PASS

Reason: the fix does what the PR says. A real backup on PostgreSQL 18 shows the temp directory at 0700 and the plaintext dump and the archive at 0600 during the run, while the previous candidate shows 0755 and 0644 with the same harness. The archive, zip and copy modes are unchanged and tested. No open mandatory finding remains. Open low items: F2 (test instability on the shared server, not caused by this change) and F3 (the restore claim is only partly reproduced, carried over). F4 is informational. Not run by A11: PostgreSQL 17, SDK and parity suites, and upgrade_restore.py. This verdict covers commit dda5236d and tree a8368567 as reviewed; it does not replace the owner's pipeline.
