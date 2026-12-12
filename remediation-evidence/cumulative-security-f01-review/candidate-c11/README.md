# c11 bounded follow-up evidence

c11 is c10 plus the two F02 propagation corrections found by fresh c10 A11 reviews, regenerated JS declarations, and corrected documentation reference pins. The c10 A11 REQUEST_CHANGES reports, records and deterministic failure logs are preserved under `../candidate-c10/a11-c10-failed/` with their original SHA-256 values.

`realtimeCheckRecordAccess` and `realtimeSnapshotMatches` now return `RecordFieldResolver.UpdateQuery` errors. The existing realtime delivery path treats these as authorization uncertainty, records the recovery gap and closes the stream before a later cursor. `realtime_snapshot_join_error_test.go` carries the independent two-snapshot reproduction and no-fault control.

Focused strict-RLS regression and `-race` runs passed on PostgreSQL 17 and 18. Injected joined-membership lookup failure delivered no cursor and discarded the client; the no-fault control delivered both ordered cursors. Package build, vet, SQL-pattern, documentation-status and reference-input checks passed. The newly exported `CheckTenantMemberId` declaration is present in regenerated `types.d.ts`; `reference.json` pins for changed source documents are refreshed.

Linux arm64 binary SHA-256 (Go 1.27.0, `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`): server `f45f9b604b92dc36af3edaea08e6fa18a280435ea14314429098519018d35981`; importer `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff`.

Full c10 PostgreSQL 17/18 local matrix and the three-pair diagnostic performance comparison are preserved under `../candidate-c10/`. c11 changes only the two error returns, their regression fixture, generated JS declarations and reference hashes. No migration changed. Historical performance budgets and Strict S7/R05 findings remain open. Raw c11 logs and checksums are in `local-runs/` and `SHA256SUMS`.
