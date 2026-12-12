# A11 Primary Independent Certification - Ruxbase PR #90

## Identity and provenance

- Repository: AbdullahZaher/ruxbase; pull request #90, branch `fix/cumulative-security-realtime`, draft, base `main`.
- Candidate commit: `ff668fa6a33b0118263d79f9104113324859dd22`.
- Candidate tree: `a15b22e2959cf88fbce3f9971d895cd862058cb2`.
- Parent commit: `5b8be7c4515360ea73bf71a7238a251220dc9e4a`; merge-base with `main`: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b` (independently verified as an ancestor).
- Candidate commit time: 2026-12-12T18:03:05Z. Assessment invoked: 2026-12-12T18:07:26Z.
- Role: primary A11 certifier. Session: `ses_d948fd99fffeccR7EITcCTk4yP`, model DeepSeek V4.1 Flash Free (opencode runtime).
- Independence: `participated_in_implementation=false`, `read_only=true`. All inspection used a detached worktree at `/private/tmp/a11-primary-c12`; the repository was never edited, checked out, committed, pushed, reset or cleaned (`git status` remained clean, HEAD and tree unchanged throughout). The two deliverables were written outside the repository.

The candidate changes critical paths (`.github/`, `scripts/`, `migrations/`, authentication, tenant/RLS and realtime security code, generated API declarations and contract references), so `scope.critical=true`.

## What was reviewed

- c12 delta versus c11: exactly two paths - `apis/realtime_snapshot_join_error_test.go` (standard-library import regrouping only, no test-logic change) and `remediation-evidence/cumulative-security-f01-review/candidate-c12/README.md`. No production behavior change.
- c11 delta versus c10 (`6b7388d2`): exactly 23 paths. Production/test changes are the two error-return corrections in `apis/realtime.go` (`realtimeCheckRecordAccess`) and `apis/realtime_cluster.go` (`realtimeSnapshotMatches`), the new joined-snapshot regression and the extended tenant join regression; the remainder are regenerated `plugins/jsvm/internal/types/generated/types.d.ts`, corrected `docs/contracts/reference.json` pins and preserved c10/c11 evidence. Both fixes now return the resolver error instead of folding an authorization lookup failure into a silent `false, nil` denial.
- Cumulative delta versus base: 414 changed paths (303 added, 111 modified), enumerated from the merge-base and reconciled exactly with the PR file list. Seven migrations are new relative to the base; none changed between c10, c11 and c12, and no previously applied migration was edited. No binary or image payload was added; the largest diffs are preserved text logs, generated declarations and evidence JSON.
- Targeted inspection covered the realtime atomic-capture trigger and install path, capture/retention privileges, realtime authorization refresh and delivery checks, tenant scope resolution, RLS compiler/policy paths, SQL gateway rules, collection hooks, bulk/batch and sync mutation paths, the added workflows and scripts, and the contract-reference/documentation changes. Generated declarations and preserved logs were compared and recomputed rather than read line by line.

## Findings

Resolved by this candidate (each independently re-verified):

1. `A11P-C10-01` - high (was a c10 release blocker), resolved. A joined-tenant membership lookup error during snapshot delivery was converted to an ordinary denial, allowing a connected stream to resume past the failed authorization decision. c11 propagates the error from both `realtimeCheckRecordAccess` and `realtimeSnapshotMatches`, and the delivery path records a recovery gap and disconnects the client. I reproduced the failure on an extracted read-only c10 snapshot: both new regressions fail there; both pass on c12. The unresolved-error and no-fault control cases behave as required.
2. `A11P-C10-02` - medium (mandatory in c10), resolved. The frozen candidate's `docs/contracts/reference.json` pins did not match the changed source. The pins were refreshed in c11; I independently recomputed 57 of 57 resolved pins against the candidate tree with zero mismatches, and the documentation status check passes.
3. `A11P-C10-03` - low, resolved. Generated JS declarations omitted `CheckTenantMemberId`. The regenerated file now contains it, no public declaration was removed (differences are internal alias churn), and the declaration set remains consistent with c10.

Open, non-mandatory:

4. `A11P-82-01` - low, open, `mandatory=false`. Historical finding retained unchanged; this candidate neither introduces nor closes it.

No open mandatory, high or critical finding was identified, and no new medium finding was raised.

## Tests and verification executed

All database work used the assigned disposable PostgreSQL 17.12 server (`postgres://ruxbase_app:...@localhost:55417/ruxbase_test`), with `RUXBASE_RLS_STRICT=true` where applicable. No suite was run against the secondary reviewer's port.

- `git rev-parse HEAD HEAD^{tree}`, parent, merge-base and `git status --short --branch`: exact identity match, clean detached worktree - pass.
- `go build -buildvcs=false ./...`: exit 0 - pass.
- `go vet -structtag=false ./...`: exit 0 - pass.
- `./scripts/check-sql-patterns.sh` and `node scripts/check-documentation-status.mjs`: pass (no SQLite-only SQL; 153 Markdown files and canonical evidence present).
- Focused F02 suite, strict RLS, PostgreSQL 17: `TestA11SnapshotJoinedAuthorityErrorStopsCursor`, `TestA11SnapshotJoinedAuthorityNoFaultControl`, `TestRealtimeTenantJoinAuthorityFailureStopsConnectedStream`, `TestRealtimeSnapshotJoinedAuthorityFailureStopsLaterCursor`, `TestAuthRecordCreatePreservesTenantMembershipLookupFailure`, `TestTenantMemberIDLookupPreservesMembershipTableErrors` - all pass, and pass again under `-race`.
- c10 fail-on-fix check against an extracted c10 snapshot: both snapshot joined-authority regressions reproduce the defect there (expected failure) and pass on c12 - pass.
- F01 atomic-capture suite, strict RLS, PostgreSQL 17: 15 pass, 2 skipped (`TestRealtimeAtomicCapturePostgreSQLImmediateCrash`, `TestRealtimeAtomicCapturePruneFenceSurvivesCrash` require a runner with `/scratch/pgdata`); preserved PostgreSQL 17/18 GREEN crash logs and receipts were inspected.
- Migration fault injection on PostgreSQL 17: `TestRealtimeCapture_MigrationFailureRollsBackAndRecovers` (both populated states) and `TestCumulativeTenant_PolicyMigrationFailureRollsBackAndRecovers` - pass.
- F03/F04 focused suite, strict RLS: the four `TestCumulativeTenant_*` tests plus `TestSQLGateway_SignedInUserIsLimitedToOwnTenant`, `TestSQLGateway_UpgradeReplacesThePermissiveTenantPolicy`, `TestSQLGateway_BulkMutationsFollowTheirOwnRules`, `TestSQLGateway_ExposesOnlyThePublicColumns` - pass.
- Evidence integrity: c10 `SHA256SUMS` 38/38 OK; c11 `SHA256SUMS` 9/9 OK; c9 RED source and log hashes match; F01 manifest (274 entries) and 20/20 raw F01 copies match; RED logs show genuine pre-fix failures and GREEN logs show post-fix passes for the atomic capture.
- Deterministic rebuild: `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false` for `./examples/base` and `./cmd/ruxbase-import` reproduced server `60d91fa8e54dc2bf2583734828167c57654c9d8f560ff0e24fa1ce7b15ae05e3` and importer `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff`, matching the c12 README and correcting the stale c11 server digest.
- Performance data: recomputed all arm medians (3 pairs per major, 32,768 events delivered per arm, zero missing/unexpected); values are internally consistent. Statement calls rose about 5.6%, allocations 0.3-0.4%, goroutines 2 to 3; throughput and p95 varied by pair. Diagnostic only.
- Hosted checks at the exact candidate: Actions run 49007561311 completed successfully at 2026-12-12T18:17:09Z, including `test (17)`, `test (18)`, `lint`, `build`, `sdk`, `ui`, `dev` on ubuntu/macos/windows and `release-snapshot`; the backup-restore, capacity, containment, network-sse, preflight, visibility-http, compose, quickstart, smoke, starter, foundation, trace and lighthouse workflows also pass. The `agent-certification` workflow (run 49007559153) reports `GateError: no evidence commits under certification/pr-90/ on top of the candidate`; that is the expected pre-evidence state, not a code defect.

Not run locally: the two physical PostgreSQL crash tests (reason: they require a dedicated `/scratch/pgdata` runner; preserved PostgreSQL 17/18 evidence was reviewed instead).

## Limitations

- This assessment is bound to the named candidate commit and tree only; any later application change requires renewed exact-candidate inspection.
- `qualificationPass=false` and production remains NO-GO. Strict S7, formal R05-A/B/C, `A11P-82-01`, historical S4, and memory/capacity/performance budgets remain open; nothing here approves budgets or relabels historical campaigns.
- The performance comparison is diagnostic, not approved B01-B13 acceptance; host variance is material and cgroup metrics include PostgreSQL and bootstrap.
- I did not perform a full local race run of every package, a complete platform soak, all deployment variants, a physical crash rehearsal, standby promotion, or a 168-hour campaign. Hosted job status was observed, not independently re-executed command by command.
- The full 414-path delta was enumerated and reconciled; inspection was targeted to the changed high-risk code, tests, workflows, migrations and contracts, with generated declarations and large preserved logs sampled or recomputed rather than proven line by line.
- The certification gate at the candidate cannot be satisfied until this report and its JSON record are committed under `certification/pr-90/` on top of the exact candidate; that is expected process state.
- No VPS validation, merge, deployment, release publication or qualification action was performed or is authorized by this report.

## Verdict

PASS

This independent primary A11 assessment certifies candidate commit `ff668fa6a33b0118263d79f9104113324859dd22` at tree `a15b22e2959cf88fbce3f9971d895cd862058cb2` for the reviewed scope only. The c10 mandatory findings are resolved and re-verified, the c12 delta is inert, exact-head required code checks pass, and no open mandatory, high or critical finding remains. qualificationPass=false and production remains NO-GO. No VPS validation, merge, deployment, release publication or qualification campaign was performed or authorized.
