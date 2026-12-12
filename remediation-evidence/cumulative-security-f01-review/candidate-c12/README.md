# c12 final application candidate

c12 is the c11 candidate `5b8be7c4515360ea73bf71a7238a251220dc9e4a` (tree `c2f001a6aa1265fc92e34fe7b19000a2b288aa80`) plus the import-grouping correction required by the exact-head hosted `lint` job in `apis/realtime_snapshot_join_error_test.go`. The frozen application candidate is the commit containing this file; PR #90 and the A11 records record its SHA and tree.

The delta is formatting-only: standard-library imports moved to the first goimports group. No production source, test logic, migration, generated declaration, reference pin or API contract changed. c10 (`6b7388d2`, tree `903f33cb0cfa06823f132253f3efe0d8cc4f5dce`) and c11 (`5b8be7c4`) remain preserved historical candidates.

## Hosted result at c11

The c11 exact-head run `49004232910` passed `test (17)`, `test (18)`, `capacity (17/18)`, `containment`, `network-sse (17/18)`, `visibility-http` (ordinary and strict, 17/18), `backup-restore (17/18)`, `preflight (17/18)`, `sdk`, `ui`, `compose`, `quickstart`, `release-snapshot`, `ruxbase-smoke`, `starter-integration`, `synthetic-evidence`, `foundation`, `trace`, `lighthouse`, and `dev` on macOS/Windows. `lint` failed only on goimports grouping in the new snapshot regression; `dev (ubuntu-latest)` failed on an external Maven HTTP 429 while downloading the embedded PostgreSQL jar. The agent-certification gate failed as expected because no `certification/pr-90/` evidence existed yet.

## Reproducible binaries

Go 1.27.0, `CGO_ENABLED=0`, `GOOS=linux`, `GOARCH=arm64`, `-trimpath`, `-buildvcs=false`:

| Candidate | Server SHA-256 | Importer SHA-256 |
| --- | --- | --- |
| c10 `6b7388d2` (recorded `3796ddb9…` reproduces exactly) | `3796ddb9ffd0a7719f95222feca4f671c4e00ebffea0cea83b6e12c3a586fc45` | `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff` |
| c11 `5b8be7c4` clean rebuild | `60d91fa8e54dc2bf2583734828167c57654c9d8f560ff0e24fa1ce7b15ae05e3` | `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff` |
| c12 (this commit) clean build | `60d91fa8e54dc2bf2583734828167c57654c9d8f560ff0e24fa1ce7b15ae05e3` | `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff` |

The c11 README records server `f45f9b604b92dc36af3edaea08e6fa18a280435ea14314429098519018d35981`. That digest does not reproduce from the exact c11 commit: clean `-trimpath -buildvcs=false`, default-VCS, and stripped variants all produce different hashes. The c10 recorded digest does reproduce, and the c11/c12 importer digest matches. The c11 server digest is therefore treated as a stale historical evidence record, not a candidate artifact; the c12 table above is authoritative. No binary is distributed from this evidence.

## Verification retained and added

- F01: deterministic c9 RED (`f01-red-pg17-rerun-02.log`, `f01-legacy-late-commit-red-pg17-03.log`) and GREEN atomic crash/lost-ack/rollback/retention suites on PostgreSQL 17 and 18 remain preserved and checksum-verified. The c9 RED source `candidate-c9/a01-joined-authority-red-test.go.txt` still hashes to `e61ddea6fe6258c6bccf02e76f1344aa6ab0af804fd0a5fb9751c28c7f74c751` and contains the test reproduced red in the preserved logs.
- F02: c11 snapshot error and no-fault control pass on PostgreSQL 17/18 under strict RLS; the c11 race logs pass. A fresh strict-RLS rerun at c12 passed the six F02 focused tests on PG17, and the two snapshot tests passed under `-race` on PG18.
- F03/F04: unchanged from c10; the full PostgreSQL 17/18 API, core and e2e ordinary/strict results remain the c10 evidence.
- `go build -buildvcs=false ./...`, `go vet -structtag=false ./...`, `scripts/check-sql-patterns.sh` and `scripts/check-documentation-status.mjs` pass at c12.
- c10 SHA256SUMS verifies 38/38 copied runs; c11 verifies 9/9; c9 report/record/log hashes match their README.

## Limits

The c10/c11 evidence remains engineering evidence, not independent certification. Performance remains diagnostic (median statement calls +5.6%, allocations +0.3–0.4%, goroutines 2→3; throughput/p95 varied). Approved B01–B13 and memory budgets are open. Strict S7, R05-A/B/C, A11P-82-01, historical S4 and memory findings remain open. `qualificationPass=false`; production remains **NO-GO**. No VPS validation, merge, deployment or 168-hour campaign occurred.
