# Secondary A11 review: PR 97 candidate dda5236d710ce9dc59df2a406876d07b0789e86b

Candidate commit: dda5236d710ce9dc59df2a406876d07b0789e86b
Candidate tree: a8368567b76fd03a5d7564e0811a65db78732302
Base: a32bb6c494b47f40cb5f8a184d3aa94620c97bb9 (15 changed files)

## Scope

Read-only review of a git archive export of the candidate. Nothing was committed, pushed or changed in the repository. The delta from f12fbad6 (the commit reviewed earlier, which received REQUEST_CHANGES on F-11) is six files. The verdict is this reviewer's own.

## Delta from f12fbad6

- core/backup_create.go: the temp directory is created with mode 0700 and explicitly chmod-ed to 0700, so an existing wider directory is tightened.
- core/backup_pg.go: dumpDatabase creates the target file with mode 0600 and chmod-s it before pg_dump runs. pg_dump keeps the mode of an existing file; this was measured on pg_dump 17.5.
- core/backup_create_dump_mode_test.go (new): a fake pg_dump checks the modes of the temp directory and dump file during backup creation.
- core/backup_create_mode_test.go: also checks the .attrs sidecar mode.
- tools/filesystem/internal/fileblob/attrs.go and fileblob.go: the .attrs sidecar is created with the blob file mode. Other local uploads keep the previous 0666 default, since NewLocal passes a zero mode.

## Verification of the fix

A real backup on PostgreSQL 17 was run with the actual pg_dump 17.5, through a wrapper that recorded modes while the dump was on disk. The temp directory existed beforehand with mode 0755. During the dump the directory was 0700 and data.dump was 0600. The stored archive and its .attrs sidecar were 0600, and the temp directory stayed 0700 afterwards.

## Claims checked

- The temp directory and the dump files are private during backup creation: verified by the real backup above.
- Stored archives and their sidecars are 0600: verified by the mode tests and the real backup.
- Other local uploads keep the previous mode: verified by reading NewLocal and fileblob defaults.
- Restore into an empty database with vector and pgcrypto: not verified (F-13).

## Findings

F-11 (medium, resolved, mandatory): the plaintext dump containing the signing key is now written into a 0700 directory with a 0600 file, verified in a real backup on PG17.

F-12 (low, resolved): the .attrs sidecar now follows the archive mode, verified in the real backup and by the mode tests.

F-13 (info, open): the documented restore into an empty database with only vector and pgcrypto was not reproduced. The review role cannot create the vector extension. The restore fails with a clear message when it is missing, which I observed earlier.

## Limitations

The auxiliary dump was not run separately, though it uses the same function. Not run: scripts/ci-test.sh and the parity suites, the upgrade and restore script, -race on the apis subset, and PG18.

## Tests

On PostgreSQL 17: the three mode tests pass, including the real backup probe. The filesystem package passes. The full core package passes (168 s), the full apis package passes (185 s), and the SDK suite passes 28 of 28, with the database dropped afterwards. Build, vet and golangci-lint are clean, and the hook package passes under -race.

## Verdict

PASS

Basis: F-11 and F-12 are resolved and verified in a real PG17 backup, and the affected packages pass. No open mandatory finding remains. F-13 is informational and concerns a documented prerequisite that the review role could not set up. The items not run are listed above.
