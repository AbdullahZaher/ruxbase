# Ruxbase Upstream-Aligned Release Process

Authoritative operational governance for synchronizing PocketBase upstream releases, publishing aligned Ruxbase base releases (`vX.Y.Z`), shipping independent Ruxbase maintenance hotfixes (`vX.Y.Z-rN`), and handling major upstream version transitions (`0.x` -> `1.0.0`).

Canonical machine-readable state authority: [`upstream/pocketbase.json`](../../upstream/pocketbase.json)
Architecture decision record: [`ADR-0002: Upstream-Aligned Versioning & Maintenance Revision Convention`](../architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md)

---

## 1. Upstream-Aligned Versioning Policy

Ruxbase maintains a strict **1:1 base version alignment** with the qualified PocketBase upstream release:

| Qualified PocketBase Release | Canonical Ruxbase Base Release | Maintenance Revisions (Independent) |
| --- | --- | --- |
| `v0.42.3` | `v0.42.3` | `v0.42.3-r1`, `v0.42.3-r2`, ... |
| `v0.42.4` | `v0.42.4` | `v0.42.4-r1`, ... |
| `v0.43.0` | `v0.43.0` | `v0.43.0-r1`, ... |
| `v1.0.0` | `v1.0.0` | `v1.0.0-r1`, ... |

> [!IMPORTANT]
> Version alignment identifies the **qualified upstream compatibility baseline**, NOT functional or architectural equivalence. Ruxbase remains an independent PostgreSQL 17+-native, RLS-enforcing backend platform compared only against **Supabase Self-Hosted**.

### Immutable Tag & Historical Transition Rules

1. Never overwrite, force-move, or delete an already-published Git tag, GitHub Release, checksum signature, or container digest.
2. Never advance `ruxbase_base_version` ahead of the certified `integrated_version` in `upstream/pocketbase.json`.
3. Historical pre-policy tags (`v1.0.0` and `v1.1.0`, anchored on PocketBase `v0.40.6`) remain untouched in Git history. All releases following adoption of this policy follow upstream-aligned tags starting at `v0.42.3` once authorized.

---

## 2. Seven-State Release & Synchronization Model

`upstream/pocketbase.json` (`schema_version: 2`) explicitly separates all seven lifecycle states so temporary lag between upstream discovery and Ruxbase release qualification never triggers artificial version bumps:

| State Field in `upstream/pocketbase.json` | Meaning | Updated When |
| --- | --- | --- |
| `latest_discovered_upstream_version` | Newest stable upstream PocketBase release detected (BugStage REST/Atom/Git) | Daily upstream monitor run or manual intake |
| `upstream_under_evaluation` | Upstream version currently undergoing triage & compatibility impact review (`null` when none) | Maintainer opens triage issue |
| `in_progress_target` / `current_synchronization_target` | Upstream release actively being synced on an isolated branch or candidate PR | Branch creation (`integration_status: "in_progress"`) through PR readiness (`current_synchronization_target`) |
| `last_reviewed_upstream_version` | Newest upstream release with complete 100%-classified commit ledger | Ledger & ADR delta committed on sync branch |
| `last_certified_upstream_version` | Newest upstream release verified by PG 17/18 + RLS + SDK + Parity + independent A11 audit | A11 certification sign-off on frozen candidate SHA |
| `last_merged_upstream_version` | Newest upstream synchronization merged into protected `main` under Ruleset `#27761929` | Protected PR merged to `main` & post-merge CI verified |
| `published_ruxbase_version` | Currently published immutable Ruxbase release tag (`v1.1.0` historical pre-policy until `v0.42.3` is authorized & tagged) | Separately authorized GitHub release workflow completes |

---

## 3. Mandatory 15-Step Synchronization & Release Lifecycle

Every new stable PocketBase release executes this controlled pipeline:

1. **Discover** the new official PocketBase release (`ganigeorgiev.com/pocketbase/pocketbase`, `channel="default"`, non-prerelease SemVer).
2. **Verify** tag immutability, commit SHA, Git tree SHA, and ancestor lineage against `upstream/pocketbase.json` `known_tags`.
3. **Freeze** the target upstream version in triage and check for security advisories or breaking changes.
4. **Create** an isolated synchronization branch (`upstream/pocketbase-vX.Y.Z-sync`) from protected `main`.
5. **Analyze** the entire commit range `(integrated_version .. target]` into `upstream/ledger/<from>-to-<to>.json` covering 100% of upstream commits.
6. **Import** compatible upstream bug fixes, performance improvements, and UI/SDK updates (`DIRECT_PORT` / `DEPENDENCY_UPDATE`).
7. **Adapt** PostgreSQL 17+, native RLS, Service Account, cluster, and SQLite-isolation-sensitive changes (`// ruxbase:` markers + provenance trailers).
8. **Resolve** applicable upstream security fixes and verify fail-closed authentication/authorization regressions.
9. **Document** all justified exclusions (`SQLITE_SPECIFIC`, `SUPERSEDED`, `ARCHITECTURALLY_INCOMPATIBLE`, `NOT_APPLICABLE`) in the ledger and compatibility docs.
10. **Execute** the full test campaign: Go unit/integration tests, live PostgreSQL 17 & 18 CI suites, `RUXBASE_RLS_STRICT=true`, PocketBase golden parity (`make test-accept`), JS SDK suite, upgrade/backup/restore drills, matched benchmark regression check, and `scripts/version_alignment_gate.py`.
11. **Obtain Independent Certification** from **A11** (strictly read-only Principal Certification Auditor) on the frozen candidate commit/tree SHA.
12. **Obtain Human Maintainer Approval** under branch ruleset `#27761929` (`required_approving_review_count: 1`, `bypass_actors: []`).
13. **Merge** via protected pull request into `main`. No direct pushes or history rewrites.
14. **Verify Post-Merge** CI on `main`, record `last_merged_upstream_version` = `vX.Y.Z`, and validate candidate provenance (`scripts/generate-rc-provenance.sh`).
15. **Publish** the matching Ruxbase release tag (`vX.Y.Z`) via `.github/workflows/release.yaml` **only after** separate human release authorization (`W11-08` / `UPSYNC-42`), staging gates (`W11-05` / `UPSYNC-31`), and passing CI checks.

---

## 4. Independent Maintenance & Hotfix Workflow (`vX.Y.Z-rN`)

Ruxbase MUST ship urgent fixes immediately without waiting for PocketBase when addressing:

- PostgreSQL 17/18-specific vulnerabilities, query planner regressions, or locking defects
- Native Row-Level Security (RLS), Service Account, IAM, or tenant-isolation security flaws
- Ruxbase runtime, realtime/WAL, durable job/outbox, function runtime, or storage defects
- Performance regressions or memory leaks
- Container, Helm/Compose deployment, or third-party dependency CVEs (`govulncheck`, `npm audit`, Trivy)

Procedure for issuing `vX.Y.Z-rN` on qualified base `vX.Y.Z`:

1. Ensure hotfix branch originates from `main` (or the qualified release commit) still aligned on `integrated_version: "vX.Y.Z"`.
2. Keep `integrated_version`, `ruxbase_base_version`, and `UPSTREAM.lock.json` `reference_version` unchanged (`vX.Y.Z`).
3. Increment `ruxbase_maintenance_revision` monotonically (`0` -> `1` -> `2`), setting `ruxbase_display_version` = `vX.Y.Z-rN`.
4. Ensure [`ADR-0002`](../architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md) is approved before cutting the first `-rN` release tag.
5. Run regression + security tests, obtain independent A11 review and human PR approval, merge, and tag `vX.Y.Z-rN` when release-authorized.
6. Update all Go module security notices with explicit `go get github.com/AbdullahZaher/ruxbase@vX.Y.Z-rN` upgrade instructions per the Go MVS prerelease caveat.

---

## 5. Mandatory Release Notes Template (Section 10)

Every GitHub Release and release entry under `docs/releases/` MUST follow this structure:

```markdown
# Ruxbase vX.Y.Z[-rN]

- **Ruxbase Release Version:** `vX.Y.Z[-rN]`
- **Ruxbase Base Version:** `vX.Y.Z`
- **Ruxbase Maintenance Revision:** `<N>` (`0` for base aligned release)
- **Qualified PocketBase Upstream Baseline:** `vX.Y.Z` (commit `<40-hex>`, tree `<40-hex>`)
- **Ancestor Baseline:** `<prior-upstream-tag>` (`<40-hex>`)
- **Commit Provenance Ledger:** `upstream/ledger/<from>-to-<to>.json` (or maintenance hotfix PRs)

## Inherited Upstream Improvements & Fixes
- Summary of `DIRECT_PORT` and `DEPENDENCY_UPDATE` changes integrated from PocketBase `vX.Y.Z`.

## Adapted PostgreSQL, RLS & Architecture Changes
- Summary of `ADAPTED_IMPORT`, SQLite exclusions (`SQLITE_SPECIFIC`), Service Account/RLS guards, and intentional API differences (`docs/COMPATIBILITY.md`).

## Ruxbase-Specific Fixes (Runtime, Security, Maintenance)
- Security vulnerabilities, RLS fixes, performance improvements, dependency patches, or infrastructure fixes delivered independently in Ruxbase (`rN` details when `rN >= 1`).

## Schema, Migration & Compatibility Notes
- Clean install, schema migration upgrade guidance, PostgreSQL 17/18 compatibility, JS SDK version compatibility, and Go module explicit pin instructions (`@vX.Y.Z[-rN]`).
- *Historical upgrade note (for first aligned release `v0.42.3`):* Pre-policy tags `v1.0.0`/`v1.1.0` targeted PocketBase `v0.40.6`; see upgrade steps for version numbering realignment.

## Verification & Certification Evidence
- Exact candidate SHA & tree SHA, CI workflow run links (PG 17, PG 18, Strict RLS, SDK, Golden Parity, Version Alignment Gate), independent A11 certification report, security scan summary, and matched benchmark summary.

## Known Limitations & Non-Goals
- Explicit statement of any non-applicable upstream items, staging/operational assumptions, or deferred features.
```

---

## 6. Major Upstream Transition Governance (`v0.x` -> `v1.0.0`)

When PocketBase cuts `v1.0.0` (or any subsequent major bump `vN.0.0`), Ruxbase treats it as a **Major Upstream Transition** and MUST NOT bump to `v1.0.0` casually. Note that immutable pre-policy Git tag `v1.0.0` already exists on commit anchored at PocketBase `v0.40.6`; major-version migration documentation MUST explicitly disambiguate historical pre-policy tags from upstream-aligned `v1.0.0+` or adopt an explicit owner-authorized disambiguation addendum before publishing.

Required transition checklist before authorizing a major upstream bump:

- [ ] Complete 100% commit classification of the breaking upstream range into `upstream/ledger/<from>-to-v1.0.0.json`.
- [ ] Audit every breaking API, collection schema, hook lifecycle, auth token, and JS/Dart SDK change (`tests/golden/accepted.txt` + `docs/COMPATIBILITY.md`).
- [ ] Verify automated PostgreSQL 17 & 18 schema migration, data preservation, rollback/restore rehearsal, and `ruxbase-import` compatibility across all existing tables, triggers, vector indexes, and RLS policies.
- [ ] Run full security & strict-RLS re-certification (`RUXBASE_RLS_STRICT=true`, negative cross-tenant/privilege-escalation suites, security scanners).
- [ ] Verify matched performance benchmark shows no unapproved degradation against Baseline and Supabase Self-Hosted (`docs/BENCHMARKS.md`).
- [ ] Publish an explicit Upgrade & Breaking Changes Migration Guide in `docs/releases/`.
- [ ] Obtain independent A11 certification and explicit repository owner **GO** authorization (`W11-08`).
