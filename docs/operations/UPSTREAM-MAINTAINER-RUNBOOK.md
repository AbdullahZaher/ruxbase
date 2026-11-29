# Upstream Maintainer Runbook

Standard Operating Procedure (SOP) for integrating future PocketBase releases discovered manually or by `.github/workflows/upstream-pocketbase-monitor.yml`.

## 1. Triage an Upstream Release Notification

1. Inspect the generated GitHub tracking issue (`[Upstream Sync] PocketBase vX.Y.Z available`) and check:
   - Whether `upstream/pocketbase.json` already has an active `in_progress_target` (`in_progress` lock prevents overlapping sync branches).
   - Commit log from current `upstream/pocketbase.json` `integrated_tag` (`vA.B.C`) to candidate `vX.Y.Z`.
   - Whether a changed-tag-identity alert fired — **stop immediately and investigate** if an existing immutable tag SHA moved.
2. Check upstream changelog and compare external dependency diffs (`fexpr`, `dbx`, `ozzo-validation/v4`, `tygoja`, `modernc.org/sqlite`, `golang.org/x/*`, JS SDK `pocketbase`).

## 2. Prepare Integration Branch & Ledger

1. Ensure local `main` is fast-forwarded to `origin/main` with clean working tree.
2. Fetch upstream tags without overwriting local tags:
   ```bash
   git fetch upstream --no-tags '+refs/tags/v*:refs/tags/upstream/v*'
   ```
3. Verify ancestor & extract commit diff:
   ```bash
   git log --reverse --format="%H|%aI|%s" upstream/vA.B.C..upstream/vX.Y.Z
   git diff upstream/vA.B.C..upstream/vX.Y.Z
   ```
4. Create branch `upstream/pocketbase-vX.Y.Z-sync` from `main`.
5. Update `upstream/pocketbase.json` (`integration_status: "in_progress"`, candidate target) and author `upstream/ledger/vA.B.C-to-vX.Y.Z.json` classifying **100%** of commits.

## 3. Execute Selective Porting

Apply commits in logically separated, reviewable commits with provenance trailers (`Upstream-Commit:`, `Upstream-Release:`, `Integration-Type:`):

1. **Dependencies:** Update `go.mod`/`go.sum`, rewrite changed external `ganigeorgiev.com/*` imports if needed (never touch `github.com/AbdullahZaher/ruxbase`), sync `THIRD-PARTY-LICENSES/modernc-sqlite/<ver>/` + `.goreleaser.yaml` + `NOTICE.md` if SQLite importer bumped.
2. **Core / Storage / Mailer / Security:** Port applicable fixes; exclude SQLite `PRAGMA`/`VACUUM`; preserve `tools/cron/cron.go` lock/stop guards. Regenerate JSVM declarations via `make jstypes`.
3. **APIs / Realtime / Middleware:** Check middleware priority interaction with Service Accounts (`e.Get("principal") != nil`), RLS session scoping, cluster request forwarding (`apis/cluster_forward.go`), and tenant isolation.
4. **UI / JS SDK:** Preserve `ui/.env` Ruxbase URLs, `ui/public/images/*` SVG assets, `ui/src/store.js` Ruxbase brand/accent/nav, vector/search/RLS/SQL Studio views. Update `tests/sdk/js/package.json` alongside `ui/package.json` and rebuild `ui/dist` via `npm --prefix ui ci && npm --prefix ui run build`.
5. **Golden Parity & Provenance:** Refresh `tests/golden/pocketbase-vX.Y.Z-tests.txt` from a containerized Linux checkout of the official upstream tag, review any changed golden snapshots carefully, document intentional Ruxbase differences in `docs/COMPATIBILITY.md` and `tests/golden/accepted.txt`, and update `UPSTREAM.lock.json`, `UPSTREAM.md`, `upstream/pocketbase.json`, and `scripts/upstream_inventory.py`.

## 4. Mandatory Verification Gate Before PR

Run on disposable PostgreSQL 17 **and** PostgreSQL 18 instances initialized with `scripts/ci-db-setup.sql`:

- `go vet -structtag=false ./...` and `make lint`
- `./scripts/check-sql-patterns.sh` and importer-only SQLite import check
- `./scripts/ci-test.sh` (runs `make test-accept` and PocketBase parity validator)
- `RUXBASE_RLS_STRICT=true go test -count=1 ./apis/... ./tests/...`
- `go test -count=1 ./tests/e2e/...` and `./scripts/sdk-test.sh`
- `python3 -m unittest discover -s scripts -p 'test_*.py'`
- Clean-install & pre-sync upgrade + backup/restore rehearsal on disposable DBs
- Security scans (`go mod verify`, `govulncheck`, `gitleaks`, `semgrep`, `trivy`)
- Matched Baseline vs Candidate performance comparison (`bench/run.sh`)

## 5. Independent Certification & PR

1. Freeze the exact candidate SHA/tree and hand over evidence to independent auditor **A11** (read-only verification, zero implementation involvement).
2. Remediate any findings on branch, re-run verification, and obtain A11 recertification.
3. Push `upstream/pocketbase-vX.Y.Z-sync` and open a PR into `main` targeting all required CI checks and human reviewer approval under ruleset `#27761929`.
