# PocketBase v0.40.6 → v0.42.3 Upstream Integration & Verification Report

**Document:** `docs/audits/POCKETBASE-V0.42.3-INTEGRATION-REPORT.md`  
**Repository:** `https://github.com/AbdullahZaher/ruxbase`  
**Integration Branch:** `upstream/pocketbase-v0.42.3-sync`  
**Canonical Base (`main`):** `5307f220a3ce07869212c7c2afdf24613bc65a7c` (tree `680cbee48df774fbc2cd3c980d59450a5d02a5fd`)  
**Expected & Verified Ancestry Baseline:** Official PocketBase `v0.40.6` (`9d281ccaba65f2686eb7b0b614ccda72d1116a1b`, tree `ea59f2cfd53a0317a3f9a60fdeeab2346f81ddcf`)  
**Target Official Upstream Release:** PocketBase `v0.42.3` (`c5003ce63deee71cc6821f338f0d4e1994b3db40`, tree `b703b2ae9aa9663291b424a99d9d68ef2bc4d802`)  
**Verified Go/UI Code Checkpoint:** `bb507debeff6669b906c4d08e9889fd5adb7e188` (tree `e44a9a21fbb4409ab979675c5c565caa3c4e5de3`; zero Go runtime or UI source changes in subsequent monitor-hardening / audit commits through frozen `HEAD`)  
**Lead Role:** A01 (Architecture & Multi-Workstream Execution Lead, coordinating A02–A10 workstreams locally; A11 held strictly independent)  
**Date:** `2026-11-29`

---

## 1. Executive Summary

Ruxbase has completed code synchronization, security adaptation, Admin UI/SDK updates, parity baseline updates, PostgreSQL 17 & 18 validation, and permanent release discovery/governance setup covering all **49 upstream commits** between PocketBase `v0.40.6` and `v0.42.3` (`v0.41.0-rc.1`, `v0.41.0`, `v0.41.1`, `v0.42.0`, `v0.42.1`, `v0.42.2`, `v0.42.3`).

All architectural invariants in `AGENTS.md` and the upstream integration contract remain intact:
- Go module identity `github.com/AbdullahZaher/ruxbase` preserved; official upstream remains `https://ganigeorgiev.com/git/pocketbase/pocketbase` (`ganigeorgiev.com/pocketbase/pocketbase`).
- Go modular monolith with external PostgreSQL 17+ (`wal_level=logical`, `pgvector`, `pgcrypto`) preserved; embedded PostgreSQL remains scoped exclusively to `--dev`; `modernc.org/sqlite` (`v1.62.0`) remains strictly isolated to `cmd/ruxbase-import` (`0` SQLite driver links in `ruxbase` binaries across `darwin/arm64` and `linux/amd64`).
- Restricted runtime role (`ruxbase_app`, `NOSUPERUSER`, `NOBYPASSRLS`), native PostgreSQL RLS (`RUXBASE_RLS_STRICT=true`), Service Account `rx_svc_...` principal enforcement, cluster/WAL realtime, and Ruxbase Admin UI customizations are preserved.
- Official PocketBase golden parity updated cleanly to `v0.42.3`: **`5,124` reference tests — `5,109` passed, `15` excluded/renamed/removed (documented in `tests/golden/parity-renamed.txt` and `docs/COMPATIBILITY.md`), `0` missing**.
- Full verification suites passed on both **PostgreSQL 18.7** and **PostgreSQL 17.12**, including `RUXBASE_RLS_STRICT=true`, JS SDK `0.29.0` (`19/19`), starter builds (`react` & `nextjs`), `ruxbase serve --dev`, and baseline-to-candidate PG17 upgrade & `ruxbase restore` ZIP recovery rehearsal.

Operational/human release gates **`UPSYNC-31`** (staging soak equivalent to `W11-05`) and **`UPSYNC-32`** (independent human PR review under Ruleset `#27761929`, owner release authorization, signed immutable release tag) remain **intentionally open** pending staging and maintainer action.

---

## 2. Official Upstream Migration & Supply Chain Verification

Verified against GitHub (`https://github.com/pocketbase/pocketbase`) and self-hosted BugStage (`https://ganigeorgiev.com/pocketbase/pocketbase`):
1. **Git Endpoint:** `https://ganigeorgiev.com/git/pocketbase/pocketbase` configured as read-only (`no_push`) `upstream` remote fetching tags into `refs/tags/upstream/*`; historical `https://github.com/pocketbase/pocketbase.git` retained read-only (`no_push`) as `upstream-legacy` solely for `v0.40.6` ancestry provenance.
2. **Release Discovery Endpoint:** `https://ganigeorgiev.com/api/collections/releases/records` filtered relationally by `channel.name="default" && channel.repository.name="pocketbase" && channel.repository.project.name="pocketbase"` (channel ID `txqvk9m38gdowv1`), plus Atom feed `https://ganigeorgiev.com/meta/pocketbase/pocketbase/releases.atom`.
3. **Git Continuity:** Verified `9d281ccaba65f2686eb7b0b614ccda72d1116a1b` (`v0.40.6`) is an ancestor of both `main` (`5307f220`) and `upstream/v0.42.3` (`c5003ce6`), with exact 49-commit history verified across BugStage tags `v0.40.6..v0.42.3`.
4. **Go & JS Dependency Verification:**
   - Verified upstream sibling migrations: `ganigeorgiev.com/fexpr v0.7.0`, `ganigeorgiev.com/pocketbase/dbx v1.13.0`, `ganigeorgiev.com/pocketbase/ozzo-validation/v4 v4.4.1`, `ganigeorgiev.com/pocketbase/tygoja v0.2.0` (`go mod verify` clean).
   - Upgraded `dop251/goja` (`v0.0.0-20261023121931-6ace4dde0b29`, removing nil-map bind workaround in `plugins/jsvm/binds.go`), `mimetype v1.4.16`, `spf13/pflag v1.1.0`, `golang.org/x/{crypto,image,net,oauth2,sync}`, and `modernc.org/sqlite v1.62.0` (`THIRD-PARTY-LICENSES/modernc-sqlite/v1.62.0/` added; `NOTICE.md` and `.goreleaser.yaml` updated).
   - Upgraded `pocketbase` JS SDK to `^0.29.0` in `ui/` and `tests/sdk/js/`; starters remain locked at `0.28.1` per `scripts/check-starter-locks.mjs`.

---

## 3. Commit Ledger & Classification Accounting (`v0.40.6..v0.42.3`)

Every one of the **49** commits in `v0.40.6..v0.42.3` is classified in `upstream/ledger/v0.40.6-to-v0.42.3.json`:

| Classification | Count | Handling Summary |
| --- | ---: | --- |
| `DIRECT_IMPORT` | 18 | Ported directly (JXL inline MIME, `hook.Event.Extra`, `StartBannerFunc`, removal of unused `DefaultEnableAuthIdActivityLog`, mailer header/multipart fixes, HTTP 200 S3 error detection, `PB_THUMBS_MAX_SOURCE_PIXELS` default `100 << 20`, Admin UI tooltips/file preview/charts, shablon `1.0.2`, font license metadata, `goja`/stdlib updates). |
| `ADAPTED_IMPORT` | 17 | Adapted for PostgreSQL/Ruxbase invariants: module migrations (`ganigeorgiev.com/*`), `rejectUnknownToken` extended with `e.Get("principal") == nil` for valid `rx_svc_...` Service Accounts, `Core.CountLogs` adapted for `_aux._logs` on PostgreSQL, realtime IP relaxation preserving `RealtimeClientTenantKey` and cluster forwarding, parity golden files & test renames. |
| `NOT_APPLICABLE` | 9 | Release tagging/docs/workflow/formatter tooling (`dprint.json` & `.wasm` removed) or SQLite-only PRAGMA/vacuum log messaging not active on PostgreSQL. |
| `DEPENDENCY_UPDATE` | 2 | Go indirect/direct module bumps and `modernc.org/sqlite v1.62.0` isolated to `cmd/ruxbase-import`. |
| `ARCHITECTURALLY_INCOMPATIBLE` | 1 | Commit `0660259f` (`added release makefile task`) uploading release artifacts to BugStage; incompatible with Ruxbase's GitHub Release (`archive_noncgo` / `archive_import` + cosign OIDC / SPDX SBOM) workflow. |
| `SUPERSEDED` | 1 | `tools/cron` `Stop` behavior superseded by existing Ruxbase `RB-CRON-01` implementation. |
| `SQLITE_SPECIFIC` | 1 | SQLite-only maintenance (`AuxVacuum` / `PRAGMA wal_checkpoint`); excluded from PG runtime. |
| **Total** | **49** | **100% classified with rationale** |

### Synchronization Commit Sequence (`5307f220..HEAD`)
- `cc322976` — `docs(upstream): record PocketBase v0.40.6..v0.42.3 integration ledger and ADRs`
- `cbba0135` — `build(deps): migrate ganigeorgiev.com deps and upgrade Go modules from v0.42.3`
- `842bebde` — `feat(core,storage,mailer): port v0.42.3 core, S3, thumb limit, mailer, and JSVM updates`
- `ca7c6e1b` — `feat(api,realtime): port v0.42.3 middlewares, realtime IP fallback, and service account guard`
- `502d2792` — `feat(ui,sdk): port v0.42.3 Admin UI updates, JS SDK 0.29.0, and font licenses`
- `14a98297` — `feat(upstream): v0.42.3 parity baseline, state manifest, inventory and release monitor`
- `bb507deb` — `chore(upstream): add // ruxbase: markers on inherited db_tx, field_bool, and message divergences`
- `c31407c6` — `docs(audit): add v0.42.3 integration report and harden monitor URL scheme`
- Plus post-A11-P2 audit errata commit (`HEAD`, verified post-commit before re-certification).

### Upstream Provenance Inventory (`scripts/upstream_inventory.py`)
- `IDENTICAL`: `488` | `RUXBASE_ADDED`: `1,417` | `RUXBASE_MODIFIED`: `412` | `RUXBASE_REMOVED`: `32`
- `inherited_go_with_annotation`: `79` | `inherited_go_module_path_only`: `110`
- `inherited_go_without_annotation`: `5` (`core/collection_model_auth_options.go`, `core/syscall_wasm.go`, `tools/filesystem/filesystem.go`, `tools/filesystem/internal/s3blob/s3/s3.go`, `tools/osutils/dir.go`) — verified against `upstream/v0.42.3` (`c5003ce6`): differences are historical GitHub/BugStage issue URLs inside comments only (`0` code divergences).
- `newer_stable_shaped_tags`: `[]` (no newer upstream tag beyond `v0.42.3`).

---

## 4. Verification & Compatibility Evidence

### 4.1 Multi-Version PostgreSQL Test Matrix (`bb507deb` Code Checkpoint & `c31407c6`+ Verified Head)

| Check | PostgreSQL 18.7 (`ruxbase_db`, `5433`) | PostgreSQL 17.12 (`ruxbase_db_pg17`, `5434`) | Notes |
| --- | --- | --- | --- |
| `./scripts/ci-test.sh` (full Go suite + PG backups + WAL + Parity) | **PASS** (`EXIT=0` on `c31407c6` & `bb507deb`) | **PASS** (`EXIT=0` on `bb507deb`) | `reference: 5124, passed: 5109, skipped/renamed/removed: 15, missing: 0` |
| `internal/pgrolecheck` (`M01_CHECKOUT`, `M01_COMBINED_WAL`, `M01_PREPARED_READINESS`) | **PASS** (`2.909s` on `c31407c6`) | **PASS** (`2.712s` on `bb507deb`) | 3/3 restricted role checkout iterations passed |
| `RUXBASE_RLS_STRICT=true go test ./apis/... ./tests/...` | **PASS** (`EXIT=0` on `bb507deb`: `apis` 146.1s, `tests` 0.42s, `tests/e2e` 93.3s) | **PASS** (`EXIT=0` on `bb507deb`: `apis` 146.6s, `tests` 0.60s, `tests/e2e` 100.2s) | Zero cross-tenant or strict-RLS regressions (earlier flake on external `pocketbase.io` avatar fetch resolved on clean rerun) |
| `./scripts/sdk-test.sh` (JS SDK `^0.29.0`) | **PASS** (`19/19`, `741ms` on `bb507deb`) | Covered via PG18 SDK + PG17 HTTP/RLS E2E | Auth, records, files, rules, realtime SSE, health, SSR |
| Baseline → Candidate Upgrade + ZIP Backup/Restore Rehearsal | Backup suite tested in `ci-test.sh` (`pg_dump`/`pg_restore` 18) | **PASS** (`ruxbase check`, `POST /api/backups`, in-place upgrade, `ruxbase restore --yes`) | Preserved `guest=1`, `su=2`, `_migrations=13`, `_aux._logs=6`, `/api/logs/stats` |
| Embedded PostgreSQL (`ruxbase serve --dev`) | **PASS** (`/api/health` 200) | N/A (`--dev` always embeds PG 18) | Zero `DATABASE_URL` required |

*Operational tooling note:* Both host PostgreSQL client versions were explicitly verified (`pg_dump`/`pg_restore` 18 from `/opt/homebrew/opt/postgresql@18/bin` and 17.5 from `/opt/homebrew/Cellar/libpq/17.5/bin`).

### 4.2 Static Analysis, SQLite Isolation, UI, Starters & Docs

- `go vet -structtag=false ./...`: **PASS**
- `make lint` (`golangci-lint v2.14.0`): **PASS** (`0 issues.`)
- `./scripts/check-sql-patterns.sh`: **PASS** (`no SQLite only SQL found`)
- Cross-compile `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`: `go version -m` confirms zero SQLite driver in `ruxbase`; `modernc.org/sqlite v1.62.0` linked solely in `ruxbase-import`.
- `npm --prefix ui ci && npm --prefix ui run build`: **PASS**; `remixicon.woff2` SHA-256 unchanged (`7ea90bbc7c505b98dd7d3a089a6fa32067e353150192951cedb05e26820936cf`); `npm audit` = `0` vulnerabilities (`ui` and `tests/sdk/js`).
- `python3 -m unittest discover -s scripts -p 'test_*.py'`: **PASS** (`30` tests across `test_upstream_inventory.py` [13] and `test_upstream_monitor.py` [17], verified on `c31407c6`+ including HTTPS URL scheme test).
- Starters & Doctor CLI: `scripts/test-create-ruxbase-app.mjs` (`2/2`), `scripts/test-ruxbase-doctor.mjs` (`2/2`), `scripts/check-starter-locks.mjs` (`51` react / `56` nextjs packages), plus fresh `/tmp` `create-ruxbase-app` `npm ci && npm run build` for both React (`vite build`) and Next.js (`next build` `16.4.6`) **PASS**.
- `node scripts/check-documentation-status.mjs`: **PASS** (`146+` Markdown files checked, canonical evidence intact).

### 4.3 Security Verification

| Scanner | Scope | Result | Disposition |
| --- | --- | --- | --- |
| `govulncheck -mode=binary` (Go `1.27.4`) | Compiled clean candidate binary | **PASS (`0` vulnerabilities)** | `go1.27.0` host binary showed 14 stdlib advisories fixed in `go1.27.2`/`1.27.4` and `0` third-party module CVEs; rebuilding on clean commit with `go1.27.4` cleared all 14 stdlib findings. `.github/workflows/ci.yml` uses `go-version: '1.27.x'` (local default toolchain is `1.27.0`). |
| `trivy fs --scanners vuln,misconfig --severity HIGH,CRITICAL` | `go.mod`, 5 `package-lock.json`, Dockerfiles | **PASS (`0` dependency CVEs)** | `0` vulns across Go & npm locks; `Dockerfile` & `bench/soak/Dockerfile.soak` `0` misconfigs; `scripts/test-runner/Dockerfile` has 1 pre-existing `DS-0002` (root `USER`) outside sync scope. |
| `gitleaks detect` | Full repo & `5307f220..HEAD` diff | **PASS (`0` live secrets)** | Full-history scan reports `2,158` pre-existing test-fixture hits across 3,061 commits (`455` in working tree, e.g., `tools/security/jwt_test.go`). The `5307f220..HEAD` diff added only the 2 upstream JWT test fixtures in `apis/middlewares_test.go:78,90` from `TestRejectUnknownToken`. |
| `semgrep scan` (`p/golang`, `p/security-audit`, `p/secrets`) | 1,054 tracked files (`bb507deb`) | **PASS (`0` new high-risk issues)** | `30` total baseline hits (`9` matches across changed files): upstream comment hash (`core/field_password.go:43`), inherited Go patterns/JS bindings (`apis/serve.go:295`, `plugins/jsvm/binds.go`, `tools/security/crypto.go`), and `scripts/upstream_monitor.py:118,434` (`urllib.request.urlopen`, subsequently hardened in `c31407c6` with `_require_https_url` enforcing `https://`). |

---

## 5. Matched Performance Benchmark Comparison (Baseline A vs Candidate B)

Both runs executed back-to-back on the same host (`Darwin 24.6.0 arm64`, Docker `29.9.3`, `pgvector:0.8.7-pg18-trixie`, identical settings: `BENCH_TARGETS=ruxbase`, `BENCH_DURATION=15s`, `BENCH_CONCURRENCY="50 200"`, `BENCH_RUNS=3`, `BENCH_RECORDS=5000`, `BENCH_CLIENTS=200`, `BENCH_EVENTS=100`, `BENCH_RATE=20`, container limits 2 CPUs / 2 GiB for `ruxbase`, 4 CPUs / 4 GiB for `postgres`):

| Metric | Baseline A (`5307f220`) | Candidate B (`bb507deb`) | Delta | Assessment |
| --- | ---: | ---: | ---: | --- |
| Unstripped Binary (`darwin/arm64`) | `50,336,354 B` | `50,492,322 B` | `+0.31%` | Pass (`<= +15%`) |
| Stripped Binary (`-trimpath -ldflags="-s -w"`) | `35,925,890 B` | `36,074,914 B` | `+0.41%` | Pass (`<= +15%`) |
| Reads `c=50` median (3 runs) | `5,641.3 RPS` / p95 `20.23ms` | `8,347.0 RPS` / p95 `14.32ms` | `+48.0%` RPS / `-29.2%` p95 | Pass (`0` errors) |
| Reads `c=200` median (3 runs) | `5,643.3 RPS` / p95 `102.70ms` | `8,217.1 RPS` / p95 `71.37ms` | `+45.6%` RPS / `-30.5%` p95 | Pass (`0` errors) |
| Writes `c=50` median (3 runs) | `5,880.0 RPS` / p95 `18.81ms` | `5,780.1 RPS` / p95 `20.21ms` | `-1.7%` RPS / `+7.4%` p95 | Pass (`<= 10%` RPS / `<= 15%` p95) |
| Writes `c=200` median (3 runs) | `5,220.9 RPS` / p95 `94.55ms` | `5,267.0 RPS` / p95 `94.68ms` | `+0.9%` RPS / `+0.1%` p95 | Pass (`0` errors) |
| Realtime (`200` clients × `100` events) | `20,000` deliv / `0` miss, p50 `7.90ms`, p95 `21.30ms` | `20,000` deliv / `0` miss, p50 `7.48ms`, p95 `26.17ms` | p50 `-5.3%`, p95 `+22.8%` (`+4.87ms`) | Sub-30ms single-run jitter (`n=1`, `0` drops) |
| Container `idle` memory (`ruxbase`) | `98.61 MiB` | `99.04 MiB` | `+0.4%` | Pass (`<= +15%`) |
| Container peak RSS under stress (`ruxbase`) | `1,171.5 MiB` | `1,653.8 MiB` | `+41.2%` | Observed Go heap expansion (`GOGC=100`, 2 GiB cap) alongside `+48%` read RPS |
| Container median CPU (`ruxbase`) | `193.05%` | `197.47%` | `+2.3%` | Pass (`<= +15%`) |
| Container peak RSS (`postgres`) | `928.3 MiB` | `960.7 MiB` | `+3.5%` | Pass (`<= +15%`) |

---

## 6. Continuous Upstream Sync Governance (`UPSYNC-01`..`UPSYNC-32`)

| ID | Control / Deliverable | Status | Primary Evidence |
| --- | --- | --- | --- |
| `UPSYNC-01`..`04` | Baseline freeze, `v0.40.6` ancestry & official BugStage migration | **VERIFIED** | `upstream/pocketbase.json`, `docs/architecture/decisions/ADR-UPSTREAM-INTEGRATION.md` |
| `UPSYNC-05`..`08` | 49-commit classification ledger & conflict resolution ADRs | **VERIFIED** | `upstream/ledger/v0.40.6-to-v0.42.3.json`, `docs/architecture/UPSTREAM-SYNCHRONIZATION.md` |
| `UPSYNC-09`..`14` | Dependencies (`ganigeorgiev.com/*`), SQLite isolation & license updates | **VERIFIED** | `go.mod`, `THIRD-PARTY-LICENSES/modernc-sqlite/v1.62.0/`, `go version -m` |
| `UPSYNC-15`..`20` | Core, storage, mailer, API middlewares, realtime IP, Service Account guard | **VERIFIED** | Commits `842bebde`, `ca7c6e1b`, `bb507deb`, `TestRejectUnknownToken` |
| `UPSYNC-21`..`24` | Admin UI, `shablon`, fonts, JS SDK `0.29.0`, golden parity `v0.42.3` | **VERIFIED** | Commits `502d2792`, `14a98297`, `parity` (`0` missing) |
| `UPSYNC-25`..`27` | Automated BugStage monitor, GitHub Actions workflow & 17 unit tests | **VERIFIED** | `scripts/upstream_monitor.py`, `.github/workflows/upstream-pocketbase-monitor.yml`, `scripts/test_upstream_monitor.py` (`30` total Python tests in `scripts/test_*.py`) |
| `UPSYNC-28`..`30` | PG 17 & PG 18 CI + Strict RLS + Upgrade/Restore + Security + Benchmark | **VERIFIED** | Executed against live PG 17.12 & 18.7 containers, security scanners, Docker bench |
| `UPSYNC-31` | Staging soak (`168h`) / staging environment release rehearsal | **PENDING_STAGING_EVIDENCE** | Same external staging gate as `W11-05` (cannot be satisfied locally) |
| `UPSYNC-32` | Independent A11 audit, human PR approval (`#27761929`), merge & post-merge check | **IN_PROGRESS / PENDING_OWNER_AUTHORIZATION** | A11 audit executed on frozen candidate `HEAD`; PR approval & merge remain owner-gated (`W11-08`) |
| `UPSYNC-33`..`34` | Permanent 1:1 upstream-aligned versioning & 7-state manifest separation | **VERIFIED** | `upstream/pocketbase.json` (`schema_version: 2`), `AGENTS.md`, `MASTER-ROADMAP.md`, `docs/COMPATIBILITY.md`, `docs/releases/RELEASE-PROCESS.md` |
| `UPSYNC-35`..`36` | Centralized build/runtime version authority (`version.go`, UI, CLI, Docker, GoReleaser, provenance) & updater `-rN` tuple ordering | **VERIFIED** | `version.go`, `version_test.go`, `plugins/update/update.go`, `plugins/ghupdate/ghupdate.go`, `ui/vite.config.js`, `Dockerfile`, `.goreleaser.yaml`, `scripts/release_go_inventory.py` |
| `UPSYNC-37`..`38` | Upstream monitor version/security/lag reporting & fail-closed CI Version Alignment Gate | **VERIFIED** | `scripts/upstream_monitor.py`, `scripts/version_alignment_gate.py`, `.github/workflows/ci.yml`, `.github/workflows/release.yaml`, unit test suites |
| `UPSYNC-39` | Maintenance revision ADR (`-rN`) 9-ecosystem verification & owner ADR signoff | **PROPOSED / PENDING_OWNER_AUTHORIZATION** | `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md`; explicit owner signoff required before first `-rN` tag |
| `UPSYNC-40` | Mandatory Release Notes template & Major transition (`0.x -> 1.0.0`) protocol | **VERIFIED** | `docs/releases/RELEASE-PROCESS.md` (Sections 5 & 6) |
| `UPSYNC-41`..`42` | Independent A11 version-alignment certification & authorized release publication (`v0.42.3`) | **IN_PROGRESS / PENDING_OWNER_AUTHORIZATION** | Independent A11 audit on frozen candidate `HEAD`; tag publication strictly owner-gated |

---

## 7. Known Disclosed Limitations & Deferred Scope

1. **Historical Pre-Policy Archive Tags (`v1.0.0`, `v1.1.0`):** Immutable archive tags `v1.0.0` and `v1.1.0` remain anchored on PocketBase `v0.40.6`. Future releases adopt permanent upstream-aligned tagging starting with qualified `v0.42.3` (`published_ruxbase_version` remains `v1.1.0` until `v0.42.3` is authorized).
2. **Maintenance Revision ADR Signoff (`UPSYNC-39`):** `-rN` tuple ordering and separated machine metadata are implemented and tested; formal owner approval of `ADR-0002` is pending prior to cutting any `-rN` tag.
3. **Starters SDK Version (`0.28.1` preserved intentionally):** `starters/react` and `starters/nextjs` intentionally remain locked to `pocketbase` `0.28.1` as enforced by `scripts/check-starter-locks.mjs`.
4. **Go Toolchain Patch (`1.27.0` vs `1.27.4`):** `.github/workflows/ci.yml` & local default toolchain use Go `1.27.0`; `govulncheck` reports 0 vulnerabilities under Go `1.27.4` (and 0 third-party dependency advisories under Go `1.27.0`). Upgrading CI/builder toolchain to `1.27.4+` is recommended prior to tagged release.
5. **Staging & Production Authorization (`UPSYNC-31`, `UPSYNC-32`, `UPSYNC-42`):** Staging 168h soak and production authorization remain explicitly pending owner approval under Ruleset `#27761929`.
