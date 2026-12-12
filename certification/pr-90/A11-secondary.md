# A11 secondary certification report - PR #90 cumulative security and realtime remediation

**Verdict: PASS**

Role: independent A11 secondary reviewer for `AbdullahZaher/ruxbase` PR #90. This review was read-only. I did not participate in the implementation, did not modify the worktree, PR, branches, tags or workflows, and did not read the primary reviewer output. Session: `ses_d948fd99fffdgxQkIMcxlIXO0F`. Model: DeepSeek V4.1 Flash Free (`opencode/deepseek-v4.1-flash-free`). Invocation time: `2026-12-12T18:07:26Z`. All inspection and testing used a detached pristine checkout of the frozen candidate; only Go build cache and disposable test databases were written.

## Identity and delta

- Candidate commit: `ff668fa6a33b0118263d79f9104113324859dd22` (subject `style: format joined snapshot regression test (c12)`).
- Candidate tree: `a15b22e2959cf88fbce3f9971d895cd862058cb2`.
- Merge-base / PR base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b` (current `origin/main`).
- Parent: c11 `5b8be7c4515360ea73bf71a7238a251220dc9e4a`, tree `c2f001a6aa1265fc92e34fe7b19000a2b288aa80`.
- Candidate commit time: `2026-12-12T18:03:05Z`.
- Cumulative delta vs base: 414 files, 303 added and 111 modified, no deletions or renames. The 414-path list matched `/private/tmp/a11-context/changed-files.txt` exactly.
- c12 delta vs c11: only `apis/realtime_snapshot_join_error_test.go` (import grouping reformat, no logic change) and `remediation-evidence/cumulative-security-f01-review/candidate-c12/README.md`. I confirm the c12 commit changes no production code, migration, contract or test behavior.
- c11 delta vs c10: two production one-line F02 error-propagation corrections in `apis/realtime.go` and `apis/realtime_cluster.go`, the two matching regression tests, regenerated `plugins/jsvm/internal/types/generated/types.d.ts` (generator churn only), corrected `docs/contracts/reference.json` source pins, and preserved evidence.
- `git status --short --branch` in the frozen checkout remained clean detached HEAD for the whole review, with an empty diff.

## Scope and method

I classified and checked all 414 paths as follows: 112 Go production files (full diff review of authorization, tenant, RLS, SQL gateway, realtime, capture, migration and service-account changes), 139 Go test files (diff review plus targeted execution), 98 remediation evidence files (manifest/hash revalidation and raw-log cross-checks), 11 docs (contract and reference review), 37 scripts, 8 workflows, 5 soak/bench files and 4 client/plugin/website files (diff review of security-relevant changes).

Authorization and data-integrity focus:

- F01 atomic capture: the capture trigger is attached to supported base/auth collection tables and writes to the logged `_realtime_events` journal inside the source transaction; capture failure raises and rolls back the mutation. The migration is explicitly irreversible on rollback to avoid silent durability downgrade or receipt loss.
- F02 joined authorization: `apis/realtime.go:1393` and `:1398` now return `false, err` for resolver/query failures on the current-record client-filter path, and `apis/realtime_cluster.go:526` propagates the joined snapshot error. The connected delivery callers at `apis/realtime.go:1013` and `:1829` route through `realtimeAccessFailure` and `client.Discard()` before cursor delivery. Denials still return `false, nil`; only database/authority uncertainty stops the stream. `resolver.UpdateQuery` errors are surfaced.
- F03 SQL gateway and cascade guards: non-superuser table reads require an exposed table, the matching rule and only public columns; filters are rejected rather than ignored. Bulk insert requires `CreateRule`, a base collection and public columns, rejects submitted `tenant_id` that differs from the verified principal tenant, and fills the principal tenant when absent. Bulk delete is protected by the restrictive tenant policy and the delete rule. Relation cleanup stays tenant guarded.
- F04 tenant authority: `ruxbase.tenant()` verifies that the auth record is an active member of the active tenant before returning the setting, so a caller-controlled `ruxbase.tenant_id` setting alone cannot establish SQL tenant authority. Service principals are rechecked against persisted authority and allowed tenants in the gateway.
- File tokens and protected-file downloads apply tenant membership checks; batch internal requests inherit the enclosing request cancellation and deadline; mailer SMTP context paths bound buffered input and preserve cancellation.

Static verification I ran independently:

- `go build -buildvcs=false ./...` passed.
- `go vet -structtag=false ./...` passed.
- `./scripts/check-sql-patterns.sh` passed (`no SQLite only SQL found`).
- `node scripts/check-documentation-status.mjs` passed (153 Markdown files, canonical evidence present).
- All 57 `docs/contracts/reference.json` source pins match the current Git blobs (`git hash-object`, 57/57). The earlier stale pins are corrected.
- Secret-pattern scan over the cumulative diff found no private keys, GitHub tokens, AWS keys or API-key patterns.

Evidence revalidation:

- `remediation-evidence/cumulative-security-f01-review/candidate-c10/SHA256SUMS`: 38/38 entries verified and 0 missing.
- `remediation-evidence/cumulative-security-f01-review/candidate-c11/SHA256SUMS`: 9/9 entries verified.
- F01 `manifest.json` raw copies: 20/20 match the recorded SHA-256 values; the c9 RED source `.go.txt` hash is exactly `e61ddea6fe6258c6bccf02e76f1344aa6ab0af804fd0a5fb9751c28c7f74c751`; all 10 c9 README hashes match.
- `performance.json` medians reproduce from the recorded runs. PG17: statement calls 76256 -> 80515 (+5.59%), allocations +0.36%, p95 +11.3%, throughput -6.2%. PG18: statement calls 76256 -> 80481 (+5.54%), allocations +0.33%, p95 +15.0%, throughput -10.6%. This remains diagnostic only.
- Linux/arm64 binaries rebuilt independently with `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 -trimpath -buildvcs=false`: server `60d91fa8e54dc2bf2583734828167c57654c9d8f560ff0e24fa1ce7b15ae05e3`, importer `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff`. Both match the c12 README and confirm the c11 digest correction.

F02 independent RED/GREEN:

- RED: I compiled the c10 production realtime files over the frozen c12 tree with `go test -overlay` (scratch directory outside the repository, since deleted) and ran the c12 regression tests. Both positive tests failed with `received=[second-cursor]; discarded=false` and `snapshot authority uncertainty must stop the stream before cursor delivery: injected=true discarded=false`, while the no-fault control passed.
- GREEN: the six focused realtime authorization tests all pass on the exact candidate over PostgreSQL 18.7 strict RLS: `TestRealtimeAuthorizationShortCircuitsForeignTenants`, `TestRealtimeSnapshotAuthorizationFailureStopsLiveAndReplay`, `TestRealtimeCurrentRecordAuthorizationFailureStopsReplay`, `TestRealtimeTenantAuthorityFailureStopsLiveAndReplay`, `TestRealtimeTenantAuthorityTypedFailureAndRequestCache`, `TestRealtimeTenantJoinAuthorityFailureStopsConnectedStream`. The same suite also passes under `-race`.

## Findings

1. **A11S-F02-SNAP (high, mandatory, resolved).** The c10 joined snapshot authorization path discarded the resolver error and could deliver the cursor from a query that did not complete correctly. c11 returns the error and discards the client before delivery; the c12 tests demonstrate the former behavior on c10 code and the corrected behavior on the candidate.
2. **A11S-F02-TENANT (high, mandatory, resolved).** The c10 connected delivery path swallowed tenant-authority join failures on the `probe=true` path. c11 propagates the typed failure, and live and replay delivery stop before advancing the cursor. Denials are still handled as ordinary non-fatal rejections.
3. **A11S-ENV-PGDUMP (low, non-mandatory, open).** Local backup subtests cannot run in this environment because the installed `pg_dump` 17.5 refuses to dump the PostgreSQL 18.7 test server. This is a tooling-version limitation, not a candidate defect; hosted `test (17)` and `test (18)` passed at the exact head.

No new blocking defect was found. No open critical, high or mandatory finding remains.

## Limitations

- Strict S7 and R05-A/B/C, A11P-82-01, historical S4 and the memory findings remain open and are not certified closed by this review.
- Performance is diagnostic only: three sequential pairs per major, unapproved budget, no B01-B13 or memory acceptance. The measured statement-call and allocation increases are disclosed above.
- `qualificationPass=false`; production remains NO-GO. No VPS validation, merge, deployment, 168-hour qualification or retrospective qualification occurred.
- The two crash-runner tests `TestRealtimeAtomicCapturePostgreSQLImmediateCrash` and `TestRealtimeAtomicCapturePruneFenceSurvivesCrash` skip locally because they hardcode `/scratch/pgdata`. Preserved F01 raw logs for those runs were hash-revalidated instead.
- I did not rerun focused F02 tests on PostgreSQL 17 in this session (assigned server is PG18). The preserved c11 PG17 snapshot logs and checksums verify.
- The full local `./apis` run was blocked only by the backup subtests described in finding 3. The hosted PG17 and PG18 jobs passed at the exact head, so this is recorded as an environment limitation rather than a candidate regression.
- Hosted `agent-certification` is red only because no evidence commit exists on top of the candidate yet; this is the expected pre-evidence state, not a code failure. `fault-lab` is skipped by workflow condition.
- Historical evidence logs were produced on disposable PostgreSQL 17.12 and 18.7 containers; they are preserved artifacts, not production telemetry.

## Tests

| Command | Outcome |
| --- | --- |
| `RUXBASE_TEST_URL=<PG18> RUXBASE_RLS_STRICT=true go test ./apis -run '^(TestRealtimeAuthorizationShortCircuitsForeignTenants|TestRealtimeSnapshotAuthorizationFailureStopsLiveAndReplay|TestRealtimeCurrentRecordAuthorizationFailureStopsReplay|TestRealtimeTenantAuthorityFailureStopsLiveAndReplay|TestRealtimeTenantAuthorityTypedFailureAndRequestCache|TestRealtimeTenantJoinAuthorityFailureStopsConnectedStream)$' -count=1 -v` | PASS, 6/6 |
| Same six tests with `-race` | PASS |
| `RUXBASE_TEST_URL=<PG18> RUXBASE_RLS_STRICT=true go test ./apis -run 'TestRealtimeAtomicCapture' -count=1 -v` | PASS overall; 17 pass, 2 crash-runner skips |
| `go test ./tests/e2e -run '^(TestRealtimeCapture_MigrationFailureRollsBackAndRecovers|TestCumulativeTenant_PolicyMigrationFailureRollsBackAndRecovers)$' -count=1 -v` | PASS, 3 subtests |
| `go test ./tests/e2e -run '^TestCumulativeTenant_' -count=1 -v` | PASS, 4/4 |
| `go test ./tests/e2e -run '^(TestRealtime_BroadcastTenantIsolation|TestRealtime_EphemeralTenantSuspensionAndCredentialDeletion)$' -count=1 -v` | PASS |
| `RUXBASE_TEST_URL=<PG18> go test ./core -run '^TestPostgreSQL_SyncJournal(TransactionalCapture|CapturePrivileges|ConsistentBaseline|TenantVisibility|ProvisionRollback|ManifestAcknowledgment|BackendTermination|BoundedLoad)$' -count=1 -v` | PASS, 8/8 |
| `go test ./tools/mailer ./tools/subscriptions -count=1` | PASS |
| `go build -buildvcs=false ./...`; `go vet -structtag=false ./...` | PASS |
| `./scripts/check-sql-patterns.sh`; `node scripts/check-documentation-status.mjs`; 57/57 reference pins | PASS |
| `sha256sum -c` for c10 and c11 `SHA256SUMS` | PASS, 38/38 and 9/9 |
| Rebuild linux/arm64 server and importer; compare with c12 README | PASS, exact digests |
| `gh pr checks 90` at `ff668fa6` | All code jobs pass; `agent-certification` expected pre-evidence failure; `fault-lab` skipped |

Hosted CI at the exact head (`run 49007561311`, head `ff668fa6a33b0118263d79f9104113324859dd22`) completed successfully: `lint`, `dev (ubuntu-latest)`, `test (17)` (12m50s) and `test (18)` (13m30s) all pass, along with the remaining build, SDK, UI, compose, quickstart, release-snapshot and integration jobs. The only non-passing status is the expected `agent-certification` evidence gate from run `49007559153`.

## Verdict

PASS

The frozen candidate satisfies the certification scope of this secondary review. The two previously demonstrated F02 joined-authorization defects are resolved and were independently reproduced as RED on the c10 code and GREEN on the candidate, including strict RLS and race runs. F01 capture, F03 SQL/tenant write guards and F04 tenant authority are consistent with the claimed closed-on-error behavior, evidence hashes and binaries reproduce, and hosted CI is green at the exact head apart from the expected pre-evidence certification gate.

qualificationPass remains false and production remains NO-GO. The open limitations listed above, including strict S7, R05, performance budgets, memory findings and the absence of VPS/deployment/168-hour qualification, are outside this review's certification and are carried forward unchanged.
