# Upstream Supply Chain Security Policy

This document specifies trust boundaries, cryptographic/structural verification checks, and defensive controls for synchronizing Ruxbase with upstream PocketBase and its sibling dependencies.

## 1. Trusted Origins & Discovery Verification

1. **Canonical Domain:** `ganigeorgiev.com` over HTTPS only (redirects restricted, fail closed on invalid TLS).
2. **Multi-Signal Cross-Check:**
   - Go meta discovery: `https://ganigeorgiev.com/pocketbase/pocketbase?go-get=1` must resolve `ganigeorgiev.com/pocketbase/pocketbase git https://ganigeorgiev.com/git/pocketbase/pocketbase`.
   - Git tag & object integrity: `git ls-remote --tags https://ganigeorgiev.com/git/pocketbase/pocketbase` cross-referenced with local fetched objects (`git rev-parse refs/tags/upstream/<tag>^{commit}` and `^{tree}`).
   - Go checksum database (`sum.golang.org`): all external Go modules (`ganigeorgiev.com/fexpr`, `ganigeorgiev.com/pocketbase/dbx`, `ganigeorgiev.com/pocketbase/ozzo-validation/v4`, `ganigeorgiev.com/pocketbase/tygoja`) are verified via `go mod verify` and recorded in `go.sum`.
   - BugStage Release Assets: upstream publishes SHA-256 `checksums.txt` downloadable via BugStage files API (`https://ganigeorgiev.com/api/files/releases/<recordId>/<file>`); maintainers can compare source tags and release checksums before trusting artifacts.

## 2. Automated Monitor Defenses (`.github/workflows/upstream-pocketbase-monitor.yml`)

`scripts/upstream_monitor.py` enforces the following fail-closed security controls:

- **Channel & Prerelease Filtering:** Accepts only `channel == "default"` and strict semantic tags matching `^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$` (rejects `-rc`, `-alpha`, `-beta`, malformed versions, and non-default channels).
- **Downgrade Prevention:** Compares candidate version strictly `>` last integrated version from `upstream/pocketbase.json`.
- **Changed Tag Identity Detection:** Verifies the remote Git commit SHA (`refs/tags/<tag>^{commit}`) against any previously recorded commit SHA for that tag and alerts loudly if an upstream tag was moved/re-tagged.
- **Metadata Sanitization:** Strips HTML/control characters/ANSI escapes, truncates untrusted changelog fields, escapes GitHub issue markdown (`@mentions`/HTML comments/`</details>` injections), and rejects unexpected hosts/schemes in release URLs.
- **Timeout & Availability Resilience:** Explicit per-request HTTPS timeouts (`<= 15s`) and bounded retries; network errors or partial/unavailable metadata exit non-zero without altering repository files or state manifests.
- **Least-Privilege Workflow:** Actions pinned to full 40-character Git commit SHAs; workflow runs with `permissions: contents: read, issues: write` and never pushes commits, tags, or branches to `main`.

## 3. SQLite Boundary & Third-Party License Integrity

- `modernc.org/sqlite` (and its `libc`, `mathutil`, `memory` transitive dependencies) is permitted **exclusively** inside `cmd/ruxbase-import`. CI verifies zero SQLite imports across core server packages (`ruxbase`).
- Every bump of `modernc.org/sqlite` must synchronize `THIRD-PARTY-LICENSES/modernc-sqlite/<version>/{LICENSE,LICENSE-3RD-PARTY.md}`, `.goreleaser.yaml`, and `NOTICE.md`.
- Font asset binaries under `ui/public/fonts/` keep intact SHA-256 hashes checked by `.github/workflows/ci.yml`; license `README.md` files accompany each font directory (`ibm-plex-sans`, `ibm-plex-mono`, `remixicon`).

## 4. Vulnerability Scanning Gate

Every synchronization candidate must pass before certification:
1. `go mod verify` (clean sumdb verification)
2. `govulncheck ./...` (zero unaddressed reachable Go stdlib/module CVEs)
3. `gitleaks` secret scan (zero exposed credentials)
4. `semgrep` SAST scan (zero high/critical security findings)
5. `trivy` dependency/filesystem/config scan + npm lockfile audit (`npm --prefix ui audit --audit-level=high` / vulnerability triage)
