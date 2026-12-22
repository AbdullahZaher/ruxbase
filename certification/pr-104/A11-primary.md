# A11 primary assessment: ruxbase/ruxbase PR #104

- Candidate commit: `596e06f069a9f7e8375ec1eae8c5b298bc41ce8c`
- Candidate tree: `7292becefdead3586d53cc991506b96a8548e4a8`
- Base (merge-base): `1b862c353369cda5dbdaf19a4bb8eb39884bfeb7`
- Agent: A11, model claude-sonnet-5-6, session `local_71269d71-9142-4840-8fda-7f6fde087dde`
- Implementer sessions: `local_064e3c63-fb1d-4954-9538-ef4202eea37e`, `local_5f0f295e-f919-4009-bf80-93e38d8d0bc0`
- Separation: this session did not author or edit the candidate. It was started by one of the listed sessions to review changes. It reviewed earlier local revisions of this change, and its reports were used by the implementers. It made no change to the candidate or the implementer's worktree, and did not read the other reviewer's working folder.

## Scope

Two commits, 16 files, about collection cache consistency, authorization correctness and realtime reliability. Critical scope: yes. The second commit (596e06f0) updates three source checksums in `docs/contracts/reference.json` that the first commit (4394e250) left out of date.

- Cached collection definitions are published in load order, and a failed load leaves readers querying the database.
- A main database transaction that changes collections reads its own definitions; the shared cache is reloaded when it ends, before its completion callbacks.
- Realtime delivery uses the current collection definition, omits fields that have no loaded value, and closes affected streams when the definition cannot be loaded.

## What was checked

All 16 changed files were inspected: the 15 of the first commit in full review, and the second commit as a diff. The three new checksums equal the Git blob IDs of `apis/realtime.go`, `core/base.go` and `docs/COMPATIBILITY.md` at this commit, and no other line changed. Reviewer-written checks covered transaction nesting and savepoint rollback, completion callback ordering and failure, realtime delivery after collection changes, and equality of messages between writers holding the cached collection object and their own object across common field types. They behaved as the change describes, within the limits below.

## Findings

No critical, high, medium or mandatory finding is open.

- **F1** (info, not mandatory, open): A record written with a collection object other than the cached one is rebuilt for each realtime event. The cost was not measured.
- **F2** (info, not mandatory, open): From code reading, not run: an enrich hook that unhides an omitted field by name would export its zero value.
- **F3** (info, not mandatory, open): From code reading, not run: events from a writer object older than the collection's tenant field carry no tenant value and reach superusers only.
- **F4** (info, not mandatory, open): Existing on the base: a panic in a transaction completion callback skips the later callbacks. The cache reload no longer depends on them.
- **F5** (low, not mandatory, open): Existing on the base: an unusual lock ordering between an outer transaction and a nested collection save that rolls back can block.
- **F6** (info, not mandatory, open): A cached collection object modified in place is outside the guarantee; the compatibility document says not to do it.
- **F7** (info, not mandatory, open): Race reports in tests/e2e (10 tests on each PostgreSQL version) have the same signatures as on the base.
- **F8** (low, not mandatory, open): A race in a test's own query log (TestRecordsListSkipTotalSkipsCountAndPrimaryKeyLookup) also reproduces on the base.
- **F9** (info, not mandatory, open): TestCollectionDelete failed once on PostgreSQL 17: background file cleanup had not finished when the test checked. 30 repeats and a package rerun passed, as did 30 repeats on the base; not reproduced.

## Tests

All run by this session. Database tests used disposable PostgreSQL 17 and 18 databases, `bench/` excluded. Rows marked as run on the parent were not repeated on this commit.

| Check | Outcome |
| --- | --- |
| go test -count=1 -p 2 $(go list ./... \| grep -v /bench), PostgreSQL 17: 6273 passed, 1 failed, 15 skipped [run on parent 4394e250, same Go sources] | fail (F9) |
| go test -count=1 -p 2 $(go list ./... \| grep -v /bench), PostgreSQL 18: 6274 passed, 0 failed, 15 skipped [run on parent 4394e250, same Go sources] | pass |
| go test -count=1 ./apis, PostgreSQL 17 (rerun): 1229 passed [run on parent 4394e250, same Go sources] | pass |
| go test -count=30 -run '^TestCollectionDelete$' ./apis, PostgreSQL 17, candidate and base [run on parent 4394e250, same Go sources] | pass |
| RUXBASE_RLS_STRICT=true go test -count=1 -p 2 ./apis/... ./tests/... ./core/..., PostgreSQL 17: 4457 passed, 0 failed, 14 skipped [run on parent 4394e250, same Go sources] | pass |
| RUXBASE_RLS_STRICT=true go test -count=1 -p 2 ./apis/... ./tests/... ./core/..., PostgreSQL 18: 4457 passed, 0 failed, 14 skipped [run on parent 4394e250, same Go sources] | pass |
| go test -race -count=1 -p 2 (all packages except bench), PostgreSQL 17, tests/e2e: part of 6263 passed, 11 failed [run on parent 4394e250, same Go sources] | fail (F7) |
| go test -race -count=1 -p 2 (all packages except bench), PostgreSQL 17, apis test query log: 1 of the 11 failures [run on parent 4394e250, same Go sources] | fail (F8) |
| go test -race -count=1 -p 2 (all packages except bench), PostgreSQL 18: 6264 passed, 10 failed (all tests/e2e) [run on parent 4394e250, same Go sources] | fail (F7) |
| reviewer-written consistency and delivery checks on apis and core, PostgreSQL 18 [run on parent 4394e250, same Go sources] | pass |
| go run ./tests/cmd/parity on the full-suite output, PostgreSQL 17: 1 test missing (the one in F9) [run on parent 4394e250, same Go sources] | fail (F9) |
| go run ./tests/cmd/parity on the full-suite output, PostgreSQL 18: nothing missing [run on parent 4394e250, same Go sources] | pass |
| scripts/check-recovered-panics.sh on the full-suite output, PostgreSQL 17 and 18 [run on parent 4394e250, same Go sources] | pass |
| go vet -structtag=false ./core ./apis [run on parent 4394e250, same Go sources] | pass |
| golangci-lint run --new-from-rev=1b862c353369cda5dbdaf19a4bb8eb39884bfeb7 -c ./golangci.yml ./... [run on parent 4394e250, same Go sources] | pass |
| gofmt -l on changed Go files; git diff --check [run on parent 4394e250, same Go sources] | pass |
| ./scripts/check-sql-patterns.sh [run on parent 4394e250, same Go sources] | pass |
| node: verifyReferenceInputs() from website/scripts/export-references.mjs | pass |
| git hash-object of all 57 evidence entries in docs/contracts/reference.json | pass |
| node scripts/check-documentation-status.mjs | pass |
| go test -count=1 -run '^TestOpenAPIContract_(SchemaValidation\|RouteCoverageAndInventory)$' ./tests/e2e (reads reference.json) | pass |
| git diff --check 4394e250 596e06f0 | pass |

Not run: the SDK suite, the dashboard build, benchmarks and anything under `bench/`.

## Limitations

- The full, strict and race suites, parity, static and reviewer-written checks were run on the parent commit 4394e2501c4bd5f1e7734382a944241e2c84ee9f, not on this commit. The only difference is three checksums in docs/contracts/reference.json, so the Go sources are identical; the tests that read that file were run on this commit.
- The reviewer-written checks ran on PostgreSQL 18 only; the suites ran on PostgreSQL 17 and 18.
- CI results on this commit were not assessed; mandatory CI must be green before merge.
- The base comparisons for the tests/e2e and test query log races use base runs made earlier on the same base commit and machine.
- A short window remains between a commit and the cache reload; another instance that misses a notification relies on the existing resync interval.
- Performance, the SDK suite and the dashboard were not assessed.
- Test logs and working reports are kept outside the repository and cited by SHA-256.
- Agent assessment only; it grants no merge, release or deployment authority.

## Verdict

PASS

The change does what it describes on the exact commit and tree named above. The recorded test failures are linked to low or info findings, are not mandatory, and none is attributed to this change.
