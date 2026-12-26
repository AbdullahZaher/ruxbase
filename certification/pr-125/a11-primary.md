# A11 primary certification report, PR 125

- Candidate commit: f2eb10cb1b356b1fb425f854da2a9b82f70cf507
- Candidate tree: 9fb99ce975a0ac9bcb7327781c3a7545370d286f
- Merge base: 0c07d3389c20a7e827f4407b1541710fb8cced54
- Role: primary, read-only. A11 did not author or fix any part of the candidate.

## Scope and inspection

All 7 changed files were read in full as diffs, with the surrounding code: provider lookup in
tools/auth and core, the provider list endpoint, the RPC listing and exposure lookup, the realtime
cursor replay, the qualification observer and the SSE pool reconnect loop. The failed first attempt
of CI run 51946286503 on the merge base was examined from its job logs.

## Assessment by requirement

1. OAuth2 test race. The PostgreSQL 18 job crashed with "concurrent map read and map write"; the
   reading goroutine was in auth.NewProviderByName during collection validation. Tests were the only
   writers after package initialization. Now the map is written only in init functions, and each
   scenario selects its mock by a unique client id held in a sync.Map and removed at test end. No
   production file in the authentication path changed and no parallel marker was removed. An
   unregistered client id reaches the real Apple provider.
2. SSE recovery. The root cause claim holds: this was a fixture defect. In the failed run both first
   connections had identical journal positions at bind and close, one control frame and no cursor.
   The journal had not advanced, so no delivery was lost there. The fixture then deleted the journal while no
   client held a cursor, and the server had nothing to invalidate. Restoring that condition in the
   new quiet-start case gave the same failure message.
   The fixture now deletes the journal when the first request with a cursor arrives, before the
   server handles it, and also checks that the cursor names a retained row. The final assertions are
   unchanged: at least one resync, valid evidence, at least one verified generation, none
   unresolved, and formal recovery completed. With the server's resync message suppressed, all
   three cases were rejected. The 15 s value is an upper bound on an event that fails the test when
   missed; no test is retried, and the fixed pauses keep the earlier nominal schedule.
3. DateTime. Two clock readings could straddle a millisecond. One reading is now used, and the
   same fix is applied to the scan test. Assertions are unchanged.
4. RPC listing. Exposure is read in the listing query itself, so a failed read is returned. The
   registry name is a primary key, so the join adds no rows. Call authorization uses a different
   path and is unchanged. The new test rejects the old code. See A11P-1 for a remaining narrow case.
5. types.d.ts. Four additions: OpsMetrics unavailable, constraint refSchema, function extension and
   the introspection comment. Each matches a Go field or comment on the base.
6. Scope. No workflow, governance, migration, dependency, version or release file changed. The
   changelog line is under the unreleased section. A pattern scan of added lines found no
   credential or private path.

## Tests

- pass: go test -race -count=1 ./apis -run 'OAuth2|AuthMethods|Collection.*Scaffold|OAuth2Providers' (PostgreSQL 17)
- pass: go test -race -count=1 -v ./bench/soak/internal/verifier -run 'TestPostgreSQL_SSEPool(FormalRecovery|RecoveryStays)' (PostgreSQL 17, 5 subtests)
- pass: go test -count=1 -v ./bench/soak/internal/verifier -run 'TestPostgreSQL_SSEPool(FormalRecovery|RecoveryStays)' (PostgreSQL 18, 5 subtests)
- pass: go test -count=1 -v ./tests/e2e -run 'SQLRPC|RPC' (PostgreSQL 17 and 18, 10 top-level tests each)
- pass: go test -count=2000 ./tools/types -run 'TestDateTime(Value|Scan)$'
- pass: Mutation in an exported copy: base core/sql_rpc.go with the new listing test; the test rejected it (PostgreSQL 17)
- pass: Mutation in an exported copy: journal removal after the first planned reconnect, as before, in the new quiet-start case; it failed with the same message as CI (PostgreSQL 17)
- pass: Mutation in an exported copy: server stays silent when replay is unavailable; all three recovery cases rejected it (PostgreSQL 17)
- pass: make jstypes command in an exported copy, then normalized comparison of the core and apis namespaces with the candidate
- pass: go vet -structtag=false, gofmt -l and golangci-lint -c golangci.yml on the affected packages; scripts/check-sql-patterns.sh
- not_run: Full Go suites on PostgreSQL 17 and 18 (Left to mandatory CI, still pending at review time)
- not_run: Local reproduction of the OAuth2 map race (Timing dependent; assessed from the CI crash stack and by reading all access to the map)

Mutations ran only in an exported copy outside the repository. For those entries, pass means that
the test rejected the mutated code as expected.

## Findings

- A11P-1 (low, not mandatory, open): ListRPCFunctions still learns whether the registry exists from HasTable, which turns a query error into false. If only that catalog query fails and the listing succeeds, exposed functions are listed as not exposed. Found by reading, not reproduced. It predates this PR, affects the superuser listing and not call authorization, and makes the changelog line slightly broader than the fix. The count error named in the requirement is gone.
- A11P-2 (info, not mandatory, open): The CI job dev (ubuntu-latest) failed on this candidate because Maven Central answered 429 to the embedded PostgreSQL download. No changed file is involved. The job must pass before merge if it is a required check.
- A11P-3 (info, not mandatory, open): types.d.ts is not raw generator output: a run here gives a 7316-line diff, mostly toolchain, ordering and unexported-type noise. In the core and apis namespaces nothing in the candidate is absent from the generator output, and the committed additions are the intended fields and comments.

No mandatory finding is open.

## Limitations

- Full suites, SDK, platform and release checks were left to CI; test (17) and test (18) were pending when last read.
- The OAuth2 race was not reproduced locally.
- Why no write reached the journal during the first connections of the failed CI run was not established; a slow runner is likely.
- Mutations and the race run used PostgreSQL 17 only.
- The PR's getting-started walkthrough claim was not verified.
- The crash stack came from a CI artifact copy already on this machine; its origin was not checked against GitHub.

## Verdict

PASS

The exact candidate meets the stated requirements. The open findings are low or informational.
