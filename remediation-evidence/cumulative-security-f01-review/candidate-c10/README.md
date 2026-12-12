# c10 candidate evidence

This evidence supplements `../candidate-c9/`, which preserves the two unchanged c9 REQUEST_CHANGES assessments and deterministic RED artifacts. The preserved joined-authority source artifact is now named `a01-joined-authority-red-test.go.txt`; its bytes remain SHA-256 `e61ddea6fe6258c6bccf02e76f1344aa6ab0af804fd0a5fb9751c28c7f74c751`.

## Results

- F01: prior deterministic c9 RED remains preserved. Atomic-capture GREEN evidence is in `../../cumulative-security-f01/REPORT.md` and its raw tests; c10 full API/core/e2e suites and race suite also pass. Capture triggers commit journal snapshots with collection mutations; failed captures roll back mutations; bounded frontier discovery is recoverable after writer loss. No success relies on pending node memory.
- F02: c10 adds error-preserving tenant authority lookup and propagates joined-relation lookup failures to realtime stream discard before cursor delivery. New tests cover reserved identity, endpoint failure/no creation, active-member positive control, joined rule error, connected stream discard and retry/no negative cache.
- F03/F04: unchanged from the integrated c9 candidate; full PostgreSQL 17/18 API and e2e suites re-pass, including tenant cascade/RLS and SQL authority cases.
- Full API, core and e2e suites passed on PostgreSQL 17/18; API and e2e were run with ordinary and strict RLS. The first container core/e2e runs failed on read-only/missing-tool harness constraints; those failures are retained, and writable/host reruns passed.
- Focused CI race set: 144 tests passed, 2 opt-in skips, 0 failures on each major; recovered-panic checks passed. Three new F02 tests passed under `-race` and strict RLS on each major.
- Atomic capture and tenant policy injected migration failure/retry tests passed on both majors.
- `go build -buildvcs=false ./...`, `go vet -structtag=false ./...`, SQL-pattern and documentation-status checks passed. The first build/vet attempt treated the preserved `.go` artifact as source; it was renamed `.go.txt` without changing bytes and reruns passed.
- Linux arm64 server binary SHA-256: `3796ddb9ffd0a7719f95222feca4f671c4e00ebffea0cea83b6e12c3a586fc45`. Importer SHA-256: `4e88ce79faef54e3fb95495e8915bf90ca8b4fc438296b442ef7c2f1217392ff` (Go 1.27.0, `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`).
- Existing matched performance evidence remains diagnostic: three sequential pairs per major, median statement calls +5.6%, allocation +0.3–0.4%, throughput/p95 varied by major, goroutines 2→3; cgroup metrics include PostgreSQL/bootstrap. Approved B01–B13 budget acceptance and historical memory findings remain open; no threshold changed.

Raw c10 logs are in `local-runs/`; `SHA256SUMS` binds every copied run. This evidence is not independent A11 certification, hosted CI, VPS validation, production approval or qualification.
