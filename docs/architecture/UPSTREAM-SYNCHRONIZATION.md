# Permanent Upstream Synchronization Architecture

Ruxbase integrates security fixes, bug fixes, dependency upgrades, and compatible API/UI enhancements from **PocketBase** (`ganigeorgiev.com/pocketbase/pocketbase`) without sacrificing PostgreSQL-native execution, Row-Level Security (RLS), Service Account isolation, cluster features, or lightweight self-hosted simplicity.

## 1. Canonical Coordinates & Remotes

| Role | Identifier / Endpoint | Notes |
| --- | --- | --- |
| Canonical Upstream Module | `ganigeorgiev.com/pocketbase/pocketbase` | Discoverable via `?go-get=1` and `proxy.golang.org` |
| Official Git Clone URL | `https://ganigeorgiev.com/git/pocketbase/pocketbase` | `upstream` remote (`no_push`, `--no-tags`) |
| Historical Read-Only Archive | `https://github.com/pocketbase/pocketbase.git` | `upstream-legacy` remote for `<= v0.40.6` provenance only |
| Primary Release Metadata API | `https://ganigeorgiev.com/api/collections/releases/records` | BugStage REST API (`channel='default'`, semantic version filter) |
| Secondary Release Feed | `https://ganigeorgiev.com/meta/pocketbase/pocketbase/releases.atom` | Atom XML feed |
| Ruxbase State Manifest | [`upstream/pocketbase.json`](../../upstream/pocketbase.json) | Current synced version, commit, tree, remote policy |
| Legacy Lockfile Anchor | [`UPSTREAM.lock.json`](../../UPSTREAM.lock.json) | Synchronized schema metadata for inventory checks |

## 2. Classification Taxonomy

Every upstream commit between `(last_synced_tag .. target_tag]` must be recorded in `upstream/ledger/<from>-to-<to>.json` with one primary disposition:

- `DIRECT_IMPORT`: Cherry-picked / ported verbatim (aside from Go module import paths and `// ruxbase:` markers).
- `ADAPTED_IMPORT`: Ported with deliberate adjustments for PostgreSQL, RLS, Service Accounts, Cluster mode, UI branding, or exclusion of unrelated files (e.g., `ui/.env`, `README.md`, `CHANGELOG.md`).
- `DEPENDENCY_UPDATE`: Go module or npm lockfile upgrade verified for compatibility and license compliance.
- `ALREADY_IMPLEMENTED`: Fix or behavior already independently delivered in Ruxbase.
- `SUPERSEDED`: Replaced by a stronger Ruxbase-native design (e.g., `tools/cron/cron.go` `RB-CRON-01`).
- `SQLITE_SPECIFIC`: Strictly tied to SQLite internals (`PRAGMA`, `VACUUM INTO`, `sqlite_master`, `modernc_versions_check.go`); excluded from core server packages.
- `ARCHITECTURALLY_INCOMPATIBLE`: Conflicts with mandatory Ruxbase invariants (e.g., module rename to PocketBase, BugStage self-hosted upload task).
- `BREAKING_CHANGE`: Alters public HTTP/SDK behavior; requires explicit compatibility evaluation and update to `docs/COMPATIBILITY.md` and `tests/golden/accepted.txt`.
- `NOT_APPLICABLE`: Version bumps in `ui/.env`, upstream changelog backports, docs specific to BugStage hosting.

## 3. Synchronization Workflow

```
BugStage API + Git Tags ──▶ Daily Monitor (.github/workflows/upstream-pocketbase-monitor.yml)
                                    │ (validates stable semver, channel, tag immutability)
                                    ▼
                        GitHub Tracking Issue (human triage, no auto-merge)
                                    │
                                    ▼
  Isolated Branch (upstream/pocketbase-vX.Y.Z-sync) ──▶ Commit Ledger + ADR Delta
                                    │
       ┌────────────────────────────┴────────────────────────────┐
       ▼                                                         ▼
Selective Patch Porting (with // ruxbase: + Git trailers)   Baseline A vs Candidate B Bench
       │                                                         │
       └────────────────────────────┬────────────────────────────┘
                                    ▼
  PG 17 & PG 18 + RUXBASE_RLS_STRICT=true + SDK + Security + Golden Parity Checks
                                    │
                                    ▼
     Freeze Candidate SHA ──▶ Independent A11 Read-Only Audit ──▶ PR to main (Ruleset #27761929)
```

## 4. Non-Negotiable Preservation Invariants

1. Root Go module remains `github.com/AbdullahZaher/ruxbase`.
2. Production persistence targets PostgreSQL 17+; embedded PG is `--dev` only; SQLite stays strictly confined to `cmd/ruxbase-import`.
3. `// ruxbase: <reason>` comments annotate every divergence in inherited Go files.
4. Commits carry structured provenance trailers:
   - `Upstream-Commit: <sha>`
   - `Upstream-Release: vX.Y.Z`
   - `Integration-Type: <classification>`
5. No direct commits or merges bypass branch ruleset `#27761929` on `main`.

## 5. Upstream-Aligned Versioning & Release Governance

Ruxbase follows **1:1 upstream-aligned versioning** (`1` qualified PocketBase upstream release = `1` canonical Ruxbase base release version, e.g., `v0.42.3` -> `v0.42.3`, `v1.0.0` -> `v1.0.0`) without implying functional or architectural equivalence (`RELEASE-PROCESS.md`).

- **Centralized Authority:** [`upstream/pocketbase.json`](../../upstream/pocketbase.json) (`schema_version: 2`) explicitly maintains all seven lifecycle states (`latest_discovered_upstream_version`, `upstream_under_evaluation`, `in_progress_target`/`current_synchronization_target`, `last_reviewed_upstream_version`, `last_certified_upstream_version`, `last_merged_upstream_version`, `published_ruxbase_version`).
- **Maintenance Revisions (`vX.Y.Z-rN`):** Independent Ruxbase PostgreSQL/RLS/security/runtime hotfixes preserve `ruxbase_base_version` and increment `ruxbase_maintenance_revision` (`v0.42.3-r1`, `v0.42.3-r2`) per [`ADR-0002`](decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md), using separated JSON/OCI fields and tuple ordering in `plugins/update` and `plugins/ghupdate`.
- **Automated Enforcement:** `scripts/version_alignment_gate.py` verifies the authority, official upstream commit/tree, complete ledger and runtime identity. `scripts/release_publication_gate.py` separately requires exact protected-main CI, independent certification and owner authorization in GitHub. See the [release process](../releases/RELEASE-PROCESS.md); discovery and tag pushes cannot publish.
