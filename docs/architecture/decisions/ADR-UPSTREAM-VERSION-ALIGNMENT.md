# ADR-0002: Upstream-Aligned Versioning & Independent Maintenance Revision Convention

- **Status:** Permanent base alignment is owner-directed. The `-rN` maintenance distribution convention is **proposed** pending explicit owner authorization; it is not a prerequisite for an unmodified base release.
- **Date:** 2026-11-29
- **Deciders:** A01 Principal Architect, A02–A10 Engineering Leads; Independent Certification: A11; Final Approval: Repository Owner (`AbdullahZaher`)
- **Authority Baseline:** Supersedes ad-hoc `v1.0.0` placeholder target in forward release planning (`W11-08-PRODUCTION-GO-NOGO.md`, `COMPATIBILITY.md`) while preserving historical pre-policy Git tags (`v1.0.0`, `v1.1.0`) immutably.

## 1. Context

Ruxbase integrates security fixes, bug fixes, dependency upgrades, and compatible API/UI enhancements from **PocketBase** (`ganigeorgiev.com/pocketbase/pocketbase`) while remaining an independent, lightweight, PostgreSQL 17/18-native, Row-Level Security (RLS) self-hosted platform benchmarked against **Supabase Self-Hosted**.

Under the owner-directed **Mandatory Upstream-Aligned Versioning & Release Governance** mandate:

1. Ruxbase's canonical base release version must correspond **1:1** to the qualified PocketBase upstream release against which Ruxbase completed controlled synchronization and engineering certification (e.g., PocketBase `v0.42.3` -> Ruxbase `v0.42.3`, `v0.42.4` -> `v0.42.4`, `v1.0.0` -> `v1.0.0`).
2. Matching version numbers identify the **qualified upstream compatibility baseline**, never architectural or operational equivalence.
3. Ruxbase must independently ship critical PostgreSQL, RLS, runtime, dependency, security, performance, and operational hotfixes without waiting for a new PocketBase release and without modifying the aligned upstream base version.

Prior to this ADR, historical pre-policy tags `v1.0.0` and `v1.1.0` were created against the `v0.40.6` upstream baseline, runtime binaries defaulted to `(untracked)` (`ruxbase.go`) / `dev` (`apis/mcp_api.go`) / `"v0.1.0-dev"` (`ui/.env`), and the inherited PocketBase self-updater (`plugins/update/release.go` and `plugins/ghupdate/release.go`) parsed dot-separated integers via `strconv.Atoi`, causing `"0.42.3-r1"` to parse patch `"3-r1"` as `0` and mis-order below `"0.42.3"`.

## 2. Decisions

### 2.1 Centralized Version Authority (`upstream/pocketbase.json`)

[`upstream/pocketbase.json`](../../../upstream/pocketbase.json) (`schema_version: 2`) is the single authoritative machine-readable source of version and synchronization state. All seven governance states MUST remain explicitly separated and never conflated:

1. `latest_discovered_upstream_version` — newest stable upstream release discovered by the monitor.
2. `upstream_under_evaluation` — stable upstream version currently undergoing triage/evaluation (or `null` when idle).
3. `in_progress_target` / `current_synchronization_target` — upstream release currently under active integration or candidate PR review.
4. `last_reviewed_upstream_version` — newest upstream release whose commit range has complete classification ledger review.
5. `last_certified_upstream_version` — newest upstream release with completed verification and independent A11 certification.
6. `last_merged_upstream_version` — newest upstream synchronization merged into protected `main` (`v0.40.6` until PR #70 merges).
7. `published_ruxbase_version` — last verified published aligned Ruxbase release tag (`null` if none is recorded); history is tracked separately under `historical_pre_policy_tags`.

### 2.2 Maintenance Revision Format & Machine-Readable Separation

Independent Ruxbase maintenance releases on a fixed upstream baseline use:

| Artifact / Field | Base Upstream-Aligned Release | First Ruxbase Hotfix | Second Ruxbase Hotfix |
| --- | --- | --- | --- |
| Canonical Git Tag / Display Version | `v0.42.3` | `v0.42.3-r1` | `v0.42.3-r2` |
| `ruxbase_base_version` | `v0.42.3` | `v0.42.3` | `v0.42.3` |
| `ruxbase_maintenance_revision` | `0` | `1` | `2` |
| `ruxbase_display_version` | `v0.42.3` | `v0.42.3-r1` | `v0.42.3-r2` |
| Development Default (before release preparation) | `v0.42.3-dev` | `v0.42.3-r1-dev` | `v0.42.3-r2-dev` |

Alternatives rejected:

- **SemVer build metadata (`v0.42.3+r1`):** Rejected because OCI Container Registry distribution specs forbid `+` in image tags (`[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}`), and `proxy.golang.org` ignores/strips arbitrary build metadata during module canonicalization.
- **Four-component versions (`v0.42.3.1`):** Rejected because `v0.42.3.1` is invalid under SemVer 2.0.0, rejected by Go modules, and violates canonical upstream alignment.
- **Bumping upstream patch (`v0.42.4`):** Strictly forbidden because PocketBase owns upstream `X.Y.Z` numbering; artificial advancement violates owner governance.

## 3. Nine-Ecosystem Compatibility Analysis (`v0.42.3` / `v0.42.3-rN`)

| System | Compatibility Verdict | Behavior & Edge Cases | Implemented Mitigation / Policy |
| --- | --- | --- | --- |
| **1. Semantic Versioning 2.0.0** | Conditional (`Prerelease precedence caveat`) | Syntactically valid SemVer 2.0.0 (`prerelease = r1`). **Crucial caveat:** SemVer 2.0.0 §11 ranks `0.42.3-r1 < 0.42.3`, and single-token `-r10` sorts lexically before `-r2`. | Separate machine-readable fields (`ruxbase_base_version`, `ruxbase_maintenance_revision`, `ruxbase_display_version`) plus deterministic tuple ordering `(major, minor, patch, maintenance_revision)` where upstream prereleases (`-rc.1`, `-alpha`, `-beta`, `-dev`) sort `< 0`, base release `= 0`, and `-rN` sorts as integer `N >= 1`. |
| **2. Go Module Version Resolution** | Conditional (`Explicit @pinning required for -rN`) | Go MVS (`golang.org/x/mod/semver`) treats `-r1` as a prerelease (`semver.Prerelease("v0.42.3-r1") == "-r1"`), so `@latest` selects `v0.42.3` over `v0.42.3-r1`. Furthermore, immutable pre-policy Git tags `v1.0.0` and `v1.1.0` exist in repo history and outrank `v0.x` in `@latest` queries regardless of `-rN`. | Ruxbase is primarily distributed as self-hosted binaries/containers pinned to exact release tags. Go library consumers requiring a specific aligned release or maintenance patch MUST specify explicit version queries (`go get github.com/AbdullahZaher/ruxbase@v0.42.3` or `@v0.42.3-r1`); every maintenance advisory highlights exact `go get ...@vX.Y.Z-rN` coordinates. |
| **3. Git Tags** | **Full Compatibility** | Standard annotated Git tags accept `v0.42.3`, `v0.42.3-r1`, `v0.42.3-r10` cleanly. | Release gate enforces immutable tags, rejects overwriting/moving existing tags, preserves pre-policy `v1.0.0`/`v1.1.0`, and matches tag == `ruxbase_display_version`. |
| **4. GitHub Releases** | **Full Compatibility** | GitHub Releases supports arbitrary tag strings and allows `prerelease: false` for maintenance revisions. | Document explicit `base_version` + `maintenance_revision` + upstream commit provenance in `.goreleaser.yaml` / mandatory Release Notes Template; mark authorized `vX.Y.Z-rN` releases as production releases (`draft: false`, `prerelease: false`). |
| **5. OCI Container Registries & Docker Tags** | **Full Compatibility** | OCI tag regex allows `[.-_]` and rejects `+`, so `v0.42.3` and `v0.42.3-r1` are valid OCI tags without escaping. | Embed structured OCI labels (`org.opencontainers.image.version`, `io.ruxbase.base-version`, `io.ruxbase.maintenance-revision`, `io.ruxbase.upstream.pocketbase.version`) in `Dockerfile`. Tag images strictly with the immutable release tag (`v0.42.3`, `v0.42.3-r1`), updating mutable aliases only on authorized publication. |
| **6. Package Managers (`Homebrew`, `DEB`, `RPM`, `Nix`, `Scoop`)** | **Not qualified** (no distribution channel configured) | `dpkg` interprets `-` as upstream/Debian separator unless escaped or mapped; RPM requires numeric `Version:` (`0.42.3`) + `Release: r1`; Homebrew parses `-r1` in `version` or uses `revision 1`. | Supply separated `base_version` (`0.42.3`) and `maintenance_revision` (`0`, `1`, ...) in GoReleaser/provenance metadata so package manifests map cleanly (`Version=0.42.3, Release=r1`). |
| **7. Automated Update Mechanisms (`plugins/update`, `plugins/ghupdate`)** | **Fixed — Tuple Ordering Required** | Legacy `compareVersions(a, b)` ran `strconv.Atoi("3-r1") == 0`, evaluating `0.42.3-r1` as `0.42.0 < 0.42.3` and skipping security hotfixes. | Updated `compareVersions` in `plugins/update/release.go` and `plugins/ghupdate/release.go` (annotated `// ruxbase:`) to compare `(major, minor, patch, maintenance_revision)` so `v0.42.3-rc.1 < v0.42.3 < v0.42.3-r1 < v0.42.3-r2 < v0.42.3-r10 < v0.42.4`. Covered by unit tests. |
| **8. Existing Deployment & Rollback Tooling** | **Conditional; rehearse against actual artifacts** | The installer provisions infrastructure; the source quickstart uses a locally built image. Neither resolves a release tag. Rollback must pin a verified binary archive or immutable image digest where supplied. | `generate-rc-provenance.sh`, `ruxbase version --json` and `ruxbase-import --version` distinguish the runtime version and upstream baseline. |
| **9. GoReleaser archives and artifact verification** | **Base snapshots supported; maintenance publication not qualified** | Archive names and checksums must preserve the exact display version (without the leading `v` in filenames), not silently reduce `0.42.3-rN` to its base. | The release workflow checks selected binary versions, archive names, exact draft asset digests and signed checksums. Rehearse the proposal with the actual tooling before adoption. |

## 4. Historical Pre-Policy Tags

Historical archive tags `v1.0.0` and `v1.1.0` predate upstream-aligned versioning and remain permanently anchored to PocketBase `v0.40.6`. Archive tags are not proof of public GitHub releases. In accordance with immutable release history rules:

- `v1.0.0` and `v1.1.0` MUST NOT be deleted, rewritten, or reassigned.
- Transitioning from pre-policy `v1.1.0` (`v0.40.6` baseline) to the first upstream-aligned release `v0.42.3` (`v0.42.3` baseline) requires explicit migration notes explaining why tag numbers reset from pre-policy `v1.x` to upstream-aligned `v0.42.3`.

## 5. Consequences

- Eliminates divergence between upstream compatibility baselines and Ruxbase release numbers without delaying urgent PostgreSQL/RLS security hotfixes.
- Prevents accidental downgrade/skip bugs in self-update checks (`v0.42.3-r1` > `v0.42.3`).
- Preserves clean automated CI gate enforcement (`scripts/version_alignment_gate.py`) against artificial version bumps or unauthorized tag releases.
