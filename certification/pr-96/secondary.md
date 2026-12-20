# Secondary A11 review: candidate 99ffd627e0a47e5f142b9aede703fd4f350a1630

Candidate commit: 99ffd627e0a47e5f142b9aede703fd4f350a1630
Candidate tree: 40439998f30b11ccce829af68f41fe99f33e7c7b
Base: 8039d91a541a6ab12f137faba121420e360b11b1 (73 changed paths)

## Scope

This review is read-only on the repository. It used git archive exports of the candidate and the base, in scratch space. No commits, pushes or product edits were made. This report covers all 73 changed paths. The verdict is this reviewer's own.

## Delta from 854b655b

The delta is three files: docs/RLS.md, its pin in docs/contracts/reference.json, and one row in docs/performance/extreme-efficiency/CHECKLIST.md. The pin equals the git blob hash of docs/RLS.md at 99ffd627. Product code (core, apis, tools, migrations, tests, bench) is byte-identical to 854b655b, so the product test results recorded for 854b655b are carried forward for this tree and are not claimed as new runs. The corrected RLS.md statement was verified against core/rls_strict.go, core/tenant_scope.go and the deferred-trigger tests, which were rerun on this tree on PG17 and PG18.

## Coverage

All 73 changed paths are unchanged from the base list; the three delta files were read in full at 99ffd627, and the other 70 are byte-identical to 854b655b and were read there.

Every changed path was read in the unified diff against the base. Code and test paths were also checked against the candidate export. core/rls_strict.go and core/tenant_scope.go are identical to the base. The owner's signing-key decision was verified independently at this candidate (F-04).

## Tests executed

On PostgreSQL 17 and 18 (local disposable containers), with 0 failures and 0 skips: the core, e2e RLS, apis, migrations and tools/search subsets; both subtests of the F1 target; and the retention test. make lint (golangci-lint with the repository config) reports 0 issues. scripts/check-sql-patterns.sh passes. Upgrade, binary rollback, backup and restore with real old and new binaries pass 64 of 64 checks on each version. scripts/sdk-test.sh passes 28 of 28 on PostgreSQL 18. -race passes on the hook, router, store, subscriptions and security packages, and on the core RLS subset on PostgreSQL 17. -race on the apis subset fails once on the candidate (F-10); the base passes one run.

Not run: -race on the remaining database packages, the full packages, the full verifier and soak packages, a separate RLS strict-mode run, and remote CI.

## Findings

F-01 (low, resolved): the realtime resync failure came from a test-design race. The candidate adds a write per tenant after the journal delete, and the unmodified test passes on both versions.

F-02 (low, resolved): the earlier docs/RLS.md limitation said a top-level RLS or tenant-scoped transaction does not reset its role and settings before commit. That was wrong. core/rls_strict.go and the tenant write guard reset them before the commit, and the deferred-trigger tests assert the reset state. 99ffd627 corrects the statement; the PG18 role behaviour it describes is asserted by those tests on both versions.

F-03 (info, resolved): the three untracked zz_ files are in the implementer's checkout, not in the candidate commit. They were kept on the owner's instruction.

F-04 (medium, resolved, mandatory): the owner decision accepts including the RLS snapshot signing key in protected backups. The conditions were checked independently at this candidate:

- Backup confidentiality: partly met. docs/OPERATIONS.md and docs/RLS.md require dumps and clones to be protected like a credential. The application does not restrict the archive's file mode (F-09). The baseline already has the same property for token-signing keys, so there is no regression.
- Access restrictions: met. The key table has REVOKE ALL from PUBLIC and the roles, and RLS is enabled. The signing-key privacy test passes on PostgreSQL 17 and 18: anon and authenticated are denied. Backup list, create, upload, restore and delete require superuser authentication. Download also requires a superuser file token and applies SuperuserIPs. No route serves the data directory as static files.
- Restoration integrity: met. A restore keeps the backup's key, verified by the upgrade script and the restore test on both versions. pg_dump receives its password through the environment, not argv.
- Documented handling: met. OPERATIONS.md and RLS.md state that dumps and clones contain the key, that clones should be deleted when no longer needed, and that a restore keeps the same key. Rotation is documented as unsupported.
- No key in logs, public artifacts, certification records or application-accessible paths: met. No non-test code logs, formats or returns the key. The policy SQL references the table and never contains the key value. pg_dump errors carry stderr only. No route exposes the key. This record contains no key value; it cites the owner decision file by hash only.

F-05 (low, open): the verifier cannot verify recovery after an idle real prune with no later write. It fails closed, and no delivery loss was observed.

F-06 (low, open): in tests/e2e/rls_auth_forgery_test.go:358, the "no signing function" count filters on prorettype = 'text'. Neither auth_snapshot nor auth_checked returns text, so the count is always zero and that assertion is vacuous. The other forgery assertions still hold.

F-07 (low, open): no test pins that a relation filter adds a join and so keeps COUNT(DISTINCT) under CountUnique(true). The code path is correct on reading (UpdateQuery adds joins before the count clone, apis/record_crud.go:115). The provider count test covers only explicit joins.

F-08 (info, open): the comment at tests/e2e/rls_auth_snapshot_test.go:217 describes a zero or negative duration fallback; the code passes a positive duration.

F-09 (low, open, pre-existing): core/backup_create.go:323 creates the backup archive with os.Create and no explicit mode, so its permissions follow the process umask. The base has the same code. Archives now contain the snapshot key as well as token keys. Recommended: create the archive with mode 0600, or document a required umask.

F-10 (low, open, pre-existing): under -race, a test in apis/record_auth_with_oauth2_redirect_test.go:151 writes the global ui.DistDirFS in AfterTestFunc while parallel tests read it in NewRouter (apis/extensions.go:20). That file is not in the candidate diff. The candidate run failed on this report; a single base run was clean.

## Limitations

F-04 is resolved only for the residual the owner accepted. Its file reference is recorded by hash, and its text is not reproduced. The implementer session identifiers were supplied by the requester and were not verified. PostgreSQL runs used local containers, not CI. The RLS reasoning rests on code reading and on tests, not a formal proof. The three zz_ files are outside the candidate commit and were not reviewed as candidate content.

## Verdict

PASS

Basis: no open mandatory finding remains. F-04 is resolved under the owner's accepted residual, with the one partial condition recorded as F-09. The build, lint, SQL pattern check, PG17 and PG18 suites, the F1 target, the upgrade and restore check and the SDK suite pass. The race failure on the apis subset (F-10) is pre-existing test code outside the candidate diff. The open low findings do not block. Items not run are listed above and are not claimed as passing.
