# ADR-0002: Upstream-Aligned Versioning & Independent Maintenance Revision Convention

- **Status:** Permanent base alignment is owner-directed. The maintenance numbering in §2.2 is **accepted**, approved by the repository owner on 2026-12-25. It replaces the earlier `-rN` suffix proposal, which was never approved or published. Approving the numbering does not authorize any release.
- **Date:** 2026-11-29
- **Deciders:** A01 Principal Architect, A02–A10 Engineering Leads; Independent Certification: A11; Final Approval: Repository Owner (`AbdullahZaher`)
- **Authority Baseline:** Supersedes ad-hoc `v1.0.0` placeholder target in forward release planning (`W11-08-PRODUCTION-GO-NOGO.md`, `COMPATIBILITY.md`) while preserving historical pre-policy Git tags (`v1.0.0`, `v1.1.0`) immutably.

## 1. Context

Ruxbase integrates security fixes, bug fixes, dependency upgrades, and compatible API/UI enhancements from **PocketBase** (`ganigeorgiev.com/pocketbase/pocketbase`) while remaining an independent, lightweight, PostgreSQL 17/18-native, Row-Level Security (RLS) self-hosted platform benchmarked against **Supabase Self-Hosted**.

Under the owner-directed **Mandatory Upstream-Aligned Versioning & Release Governance** mandate:

1. Ruxbase's canonical base release version must correspond **1:1** to the qualified PocketBase upstream release against which Ruxbase completed controlled synchronization and engineering certification (e.g., PocketBase `v0.42.3` -> Ruxbase `v0.42.3`, `v0.42.4` -> `v0.42.4`, `v1.0.0` -> `v1.0.0`).
2. Matching version numbers identify the **qualified upstream compatibility baseline**, never architectural or operational equivalence.
3. Ruxbase must independently ship critical PostgreSQL, RLS, runtime, dependency, security, performance, and operational hotfixes without waiting for a new PocketBase release and without changing the recorded upstream baseline.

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

### 2.2 Maintenance Numbering & Machine-Readable Separation

`ruxbase_base_version` is always the integrated PocketBase baseline (equal to `integrated_version`). `ruxbase_maintenance_revision` = `N` is the distance of the release number from that baseline: the display version is the base with its patch raised by `N`.

| Artifact / Field | Base Upstream-Aligned Release | First Ruxbase Patch | PocketBase then releases `v0.42.4` | A new minor |
| --- | --- | --- | --- | --- |
| Canonical Git Tag / Display Version | `v0.42.3` | `v0.42.4` | `v0.42.5` | `v0.43.0` |
| `ruxbase_base_version` | `v0.42.3` | `v0.42.3` | `v0.42.4` | `v0.43.0` |
| `ruxbase_maintenance_revision` | `0` | `1` | `1` | `0` |
| Development Default (before release preparation) | `v0.42.3-dev` | `v0.42.4-dev` | `v0.42.5-dev` | `v0.43.0-dev` |

Rules, enforced by `scripts/version_alignment_gate.py`:

1. For `N > 0` the display patch is exactly one above the highest of: the base, the last published Ruxbase version, `latest_discovered_upstream_version` and the recorded `known_tags`, all but the base only on the base's `major.minor` line. A published number is never reused or skipped, and the number of a known PocketBase release is not taken.
2. Every release is greater than the last published one in plain SemVer order, and its baseline never goes back.
3. Release notes and metadata always state the actual baseline. A Ruxbase patch number is **not** a claim that the PocketBase release with the same number is integrated: PocketBase may later publish that number, and Ruxbase then releases that baseline one patch higher.
4. The published record keeps both `published_ruxbase_version` and `published_upstream_baseline`; the baseline has the same `major.minor`, is not above the version and equals the one stated in the release notes of that version.

**Why the `-rN` suffix is withdrawn:** SemVer 2.0.0 ranks `v0.42.3-r1` *below* `v0.42.3`, so Go module resolution, dependency scanners and advisory affected-version ranges treat the fixed release as older than the vulnerable one.

Alternatives rejected:

- **`-rN` suffix (`v0.42.3-r1`):** Rejected for the precedence problem above.
- **SemVer build metadata (`v0.42.3+r1`):** Rejected because OCI Container Registry distribution specs forbid `+` in image tags (`[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}`), and `proxy.golang.org` ignores/strips arbitrary build metadata during module canonicalization.
- **Four-component versions (`v0.42.3.1`):** Rejected because `v0.42.3.1` is invalid under SemVer 2.0.0 and rejected by Go modules.

The earlier version of this decision also rejected raising the upstream patch number, to keep PocketBase the owner of `X.Y.Z`. That is revised: it is the only form that every SemVer tool orders correctly. The cost is that the release number alone no longer names the baseline, so the baseline is published with every release.

## 3. Nine-Ecosystem Compatibility Analysis (`v0.42.3` baseline, patch `v0.42.4`)

| System | Compatibility Verdict | Behavior & Edge Cases | Implemented Mitigation / Policy |
| --- | --- | --- | --- |
| **1. Semantic Versioning 2.0.0** | **Full Compatibility** | A maintenance release is an ordinary patch release. | The baseline is carried separately in `ruxbase_base_version`. |
| **2. Go Module Version Resolution** | Conditional (`historical tags`) | `golang.org/x/mod/semver` orders patches correctly, but the immutable pre-policy tags `v1.0.0` and `v1.1.0` exist in repo history and outrank `v0.x` in `@latest` queries. | Go library consumers MUST specify explicit version queries (`go get github.com/AbdullahZaher/ruxbase@v0.42.4`); every advisory states them. |
| **3. Git Tags** | **Full Compatibility** | Plain `vX.Y.Z` annotated tags. | Release gate enforces immutable tags, rejects overwriting/moving existing tags, preserves pre-policy `v1.0.0`/`v1.1.0`, and matches tag == `ruxbase_display_version`. |
| **4. GitHub Releases** | **Full Compatibility** | Ordinary production releases. | Mandatory release notes state the base version, maintenance revision and upstream commit provenance. |
| **5. OCI Container Registries & Docker Tags** | **Full Compatibility** | Plain version tags. | `Dockerfile` labels (`org.opencontainers.image.version`, `io.ruxbase.base-version`, `io.ruxbase.maintenance-revision`, `io.ruxbase.upstream.pocketbase.version`). Mutable aliases move only on authorized publication. |
| **6. Package Managers (`Homebrew`, `DEB`, `RPM`, `Nix`, `Scoop`)** | **Not qualified** (no distribution channel configured) | Plain versions need no mapping. | Qualify before adding a channel. |
| **7. Automated Update Mechanisms (`plugins/update`, `plugins/ghupdate`)** | **Full Compatibility** | Plain patch comparison. | The comparator still accepts `-rN` for tolerance; no release uses it. |
| **8. Existing Deployment & Rollback Tooling** | **Conditional; rehearse against actual artifacts** | The installer provisions infrastructure; the source quickstart uses a locally built image. Neither resolves a release tag. Rollback must pin a verified binary archive or immutable image digest where supplied. | `generate-rc-provenance.sh`, `ruxbase version --json` and `ruxbase-import --version` distinguish the runtime version and upstream baseline. |
| **9. GoReleaser archives and artifact verification** | **Base releases supported; first maintenance publication not yet exercised** | Archive names and checksums use the display version (without the leading `v`). | The release workflow checks selected binary versions, archive names, exact draft asset digests and signed checksums. Rehearse with the actual tooling. |

## 4. Historical Pre-Policy Tags

Historical archive tags `v1.0.0` and `v1.1.0` predate upstream-aligned versioning and remain permanently anchored to PocketBase `v0.40.6`. Archive tags are not proof of public GitHub releases. In accordance with immutable release history rules:

- `v1.0.0` and `v1.1.0` MUST NOT be deleted, rewritten, or reassigned.
- Transitioning from pre-policy `v1.1.0` (`v0.40.6` baseline) to the first upstream-aligned release `v0.42.3` (`v0.42.3` baseline) requires explicit migration notes explaining why tag numbers reset from pre-policy `v1.x` to upstream-aligned `v0.42.3`.

## 5. Consequences

- Ships urgent PostgreSQL/RLS security fixes as ordinary patch releases. After a maintenance release the release number can be ahead of the baseline; read the baseline from the release notes or `ruxbase version --json`.
- Self-update checks, Go tooling and advisories order releases without special rules.
- Preserves clean automated CI gate enforcement (`scripts/version_alignment_gate.py`) against artificial version bumps or unauthorized tag releases.
