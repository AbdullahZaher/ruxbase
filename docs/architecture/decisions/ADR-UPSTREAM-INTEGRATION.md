# ADR-0001: Official PocketBase Upstream Migration & Selective Integration Architecture

- **Status:** Accepted
- **Date:** 2026-11-29
- **Deciders:** A01–A10 Engineering Architecture Leads (subject to independent A11 certification and maintainer approval)
- **Baseline Anchor:** Ruxbase `main` at `5307f220a3ce07869212c7c2afdf24613bc65a7c` (PocketBase ancestry `v0.40.6` / `9d281ccaba65f2686eb7b0b614ccda72d1116a1b`)
- **Target Release:** PocketBase `v0.42.3` (`c5003ce63deee71cc6821f338f0d4e1994b3db40`, tree `b703b2ae9aa9663291b424a99d9d68ef2bc4d802`)

## Context

Official PocketBase moved on `2026-10-23` / `v0.40.6`–`v0.41.0` from `https://github.com/pocketbase/pocketbase` to self-hosted BugStage at `https://ganigeorgiev.com/pocketbase/pocketbase` (Git endpoint `https://ganigeorgiev.com/git/pocketbase/pocketbase`, Go module `ganigeorgiev.com/pocketbase/pocketbase`). Its sibling libraries (`fexpr`, `dbx`, `ozzo-validation/v4`, `tygoja`) also migrated to `ganigeorgiev.com/*`. Meanwhile, Ruxbase has diverged purposefully into an independent, PostgreSQL 17/18-native, RLS-enforcing backend platform compared only against **Supabase Self-Hosted**, preserving module `github.com/AbdullahZaher/ruxbase`.

## Decisions

1. **Official Canonical Upstream Source:**
   - Configure `upstream` remote pointing to `https://ganigeorgiev.com/git/pocketbase/pocketbase` (`no_push`, `--no-tags`, fetched explicitly into `refs/tags/upstream/*` namespace to avoid local tag collision) and retain `upstream-legacy` (`https://github.com/pocketbase/pocketbase.git`, `no_push`) solely for historical `v0.40.6` provenance.
   - Use BugStage REST API (`https://ganigeorgiev.com/api/collections/releases/records`) + Atom feed (`https://ganigeorgiev.com/meta/pocketbase/pocketbase/releases.atom`) + Git remote tag/commit/tree verification + Go module proxy (`proxy.golang.org`) as multi-signal release discovery.

2. **Selective Patch-Porting Over Raw Upstream Git Merges:**
   - Preserve `UPSTREAM.md` and `UPSTREAM.lock.json` provenance rules (`automatic_merge: false`). Every inherited commit between releases is classified into explicit dispositions (`DIRECT_IMPORT`, `ADAPTED_IMPORT`, `SUPERSEDED`, `SQLITE_SPECIFIC`, `DEPENDENCY_UPDATE`, `ARCHITECTURALLY_INCOMPATIBLE`, `NOT_APPLICABLE`) in a machine-readable ledger (`upstream/ledger/*.json`).
   - Do **not** run automatic `git merge upstream/...`, rewrite `github.com/AbdullahZaher/ruxbase` module paths to PocketBase, or import `ganigeorgiev.com/pocketbase/pocketbase`.
   - Mark inherited Go file edits with `// ruxbase: <reason>` and attach commit trailers (`Upstream-Commit:`, `Upstream-Release:`, `Integration-Type:`).

3. **Architectural & Security Conflict Resolutions (v0.40.6 → v0.42.3):**
   - **External Dependency Migration (`61711550`):** Upgrade external Gani Georgiev libraries (`ganigeorgiev.com/fexpr v0.7.0`, `ganigeorgiev.com/pocketbase/dbx v1.13.0`, `ganigeorgiev.com/pocketbase/ozzo-validation/v4 v4.4.1`, `ganigeorgiev.com/pocketbase/tygoja v0.2.0`) and `golang.org/x/*` / `mimetype` / `goja` security updates after verifying zero SQLite/SQL regression. Update `modernc.org/sqlite` to `v1.62.0` **strictly confined** to `cmd/ruxbase-import` along with `THIRD-PARTY-LICENSES/modernc-sqlite/v1.62.0/` and `NOTICE.md`. Keep `modernc_versions_check.go` excluded from core server packages.
   - **`rejectUnknownToken` + Ruxbase Service Accounts (`6ff009c2`):** Import the fail-closed `rejectUnknownToken` middleware (returning `401` for invalid/expired Bearer tokens instead of silent guest fallback) while **explicitly preserving** `e.Get("principal") != nil` so valid `rx_svc_...` Service Account keys authenticate cleanly while unknown/invalid/revoked `rx_svc_` or JWT tokens fail closed with `401`. Document this API behavior in `docs/COMPATIBILITY.md` and `tests/golden/accepted.txt`.
   - **Logs Cleanup & SQLite Vacuum Exclusion (`7e0f8919`, `7b9ab7cc`):** Import PostgreSQL-compatible `core.App.CountLogs(optExprs ...dbx.Expression) (int64, error)` and improved error logging, while **excluding** SQLite `AuxVacuum()` / `PRAGMA wal_checkpoint(TRUNCATE)`. PostgreSQL autovacuum reclaims dead tuples and `scripts/check-sql-patterns.sh` forbids `PRAGMA` and `VACUUM INTO`.
   - **Cron Stop Concurrency (`3595f22c`):** Mark `SUPERSEDED` because `tools/cron/cron.go` already implements Ruxbase's atomic `stopCh` lock-free guard (`RB-CRON-01`) alongside distributed `ClaimFunc`.
   - **Realtime Subscription IP Relaxation & OAuth2 Fallback (`7b0cac5b`, `0a2caef0`):** Import upstream's proxy/NAT-resilient IP relaxation (`RealtimeOAuth2SubscriptionClientIPKey`) while keeping Ruxbase `RealtimeClientTenantKey` tenant scoping, cluster peer forwarding (`apis/cluster_forward.go`), and 30-minute client lifetimes intact.
   - **Admin UI & Branding Preservation (`567a27a0`, `f1feb0d6`, `8d0e9c64`, `eb867157`, `457ae171`, `7a41c7b5`, `9873ed8f`):** Remove `dprint` (`4.1 MB` `.wasm` eliminated), upgrade `pocketbase` JS SDK to `^0.29.0` (both `ui/` and `tests/sdk/js/`), add missing vendored font `README.md` license files (`W00-09` closure without mutating pinned `remixicon.woff2`), adopt auth state fallbacks, JXL/WebM preview support, and OAuth2 sortable reordering, while retaining 100% of Ruxbase branding, navigation, Vector/Search fields, RLS tabs, Operations, and SQL Studio UI.

4. **Continuous Upstream Monitoring Governance:**
   - Run a daily least-privilege GitHub Action (`.github/workflows/upstream-pocketbase-monitor.yml`) backed by `scripts/upstream_monitor.py` that queries BugStage REST + Git tags, enforces channel=`default`, semver ordering, prerelease exclusion, tag immutability checks, and input sanitization, and opens/updates deduplicated human-review tracking issues without ever mutating `main` or bypass rulesets.

## Consequences

- Zero regression to PostgreSQL 17/18 semantics, Native RLS boundaries, restricted runtime roles (`ruxbase_app`), or Service Account auth.
- Complete cryptographic & ledger auditability from upstream BugStage commits/tags through Ruxbase integration commits to independent `A11` certification.
