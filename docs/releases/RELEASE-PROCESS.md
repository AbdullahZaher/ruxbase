# Ruxbase Upstream-Aligned Release Process

Authoritative operational governance for synchronizing PocketBase upstream releases, publishing aligned Ruxbase base releases (`vX.Y.Z`), shipping independent Ruxbase maintenance patch releases, and handling major upstream version transitions (`0.x` -> `1.0.0`).

Canonical machine-readable state authority: [`upstream/pocketbase.json`](../../upstream/pocketbase.json)
Architecture decision record: [`ADR-0002: Upstream-Aligned Versioning & Maintenance Revision Convention`](../architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md)

---

## 1. Upstream-Aligned Versioning Policy

A release of an unmodified qualified PocketBase baseline takes its number. A Ruxbase-only patch release takes the next patch number and keeps recording the real baseline (ADR-0002 §2.2):

| Integrated PocketBase Release | Base Ruxbase Release (`N = 0`) | Maintenance Releases (`N > 0`) |
| --- | --- | --- |
| `v0.42.3` | `v0.42.3` | `v0.42.4`, `v0.42.5`, ... |
| `v0.42.4`, released by PocketBase after Ruxbase published `v0.42.4` | number taken | `v0.42.5` (base `v0.42.4`, `N = 1`) |
| `v0.43.0` | `v0.43.0` | `v0.43.1`, ... |

> [!IMPORTANT]
> Version alignment identifies the **qualified upstream compatibility baseline**, NOT functional or architectural equivalence. Ruxbase remains an independent PostgreSQL 17+-native, RLS-enforcing backend platform compared only against **Supabase Self-Hosted**.

### Immutable Tag & Historical Transition Rules

1. Never overwrite, force-move, or delete an already-published Git tag, GitHub Release, checksum signature, or container digest.
2. Never advance `ruxbase_base_version` ahead of the certified `integrated_version` in `upstream/pocketbase.json`.
3. Historical pre-policy tags (`v1.0.0` and `v1.1.0`, anchored on PocketBase `v0.40.6`) remain reserved. Do not rewrite or recreate them. Their presence in a historical checkout does not establish a published GitHub Release. The first intended aligned release is `v0.42.3`.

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
| `published_ruxbase_version` / `published_upstream_baseline` | Last verified published aligned release and its upstream baseline (`null` until publication is verified) | Reviewed follow-up after the GitHub release workflow and immutable release verification |

`null` means there is no recorded certification or publication for the field; do not substitute the integration candidate. Build-time metadata is a snapshot of the authority as of the artifact's source commit, not a live publication status endpoint.

---

## 3. Mandatory 15-Step Synchronization & Release Lifecycle

Every new stable PocketBase release executes this controlled pipeline:

1. **Discover** the new official PocketBase release (`ganigeorgiev.com/pocketbase/pocketbase`, `channel="default"`, non-prerelease SemVer).
2. **Verify** tag immutability, commit SHA, Git tree SHA, and ancestor lineage against `upstream/pocketbase.json` `known_tags`.
3. **Freeze** the target upstream version in triage and check for security advisories or breaking changes.
4. **Create** an isolated synchronization branch (`upstream/pocketbase-vX.Y.Z-sync`) from protected `main`.
5. **Analyze** the entire commit range `(integrated_version .. target]` into `upstream/ledger/<from>-to-<to>.json` covering 100% of upstream commits.
6. **Import** compatible upstream bug fixes, performance improvements, and UI/SDK updates (`DIRECT_IMPORT` / `DEPENDENCY_UPDATE`).
7. **Adapt** PostgreSQL 17+, native RLS, Service Account, cluster, and SQLite-isolation-sensitive changes (`// ruxbase:` markers + provenance trailers).
8. **Resolve** applicable upstream security fixes and verify fail-closed authentication/authorization regressions.
9. **Document** all justified exclusions (`SQLITE_SPECIFIC`, `SUPERSEDED`, `ARCHITECTURALLY_INCOMPATIBLE`, `NOT_APPLICABLE`) in the ledger and compatibility docs.
10. **Execute** the full test campaign: Go unit/integration tests, live PostgreSQL 17 & 18 CI suites, `RUXBASE_RLS_STRICT=true`, PocketBase golden parity (`make test-accept`), JS SDK suite, upgrade/backup/restore drills, matched benchmark regression check, and `scripts/version_alignment_gate.py`.
11. **Obtain Independent Agent Certification** from **A11** (a separately invoked, strictly read-only certification agent with no part in the candidate) on the frozen candidate commit/tree SHA, plus a second independent agent assessment for this critical release scope. Commit both records under `certification/pr-<N>/` so the required `agent-certification` status passes ([policy](../roadmap/SOLO-MAINTAINER-CERTIFICATION.md#agent-certification-evidence-gate)).
12. **Satisfy branch ruleset `#27761929`** (after its migration to the agent gate): protected PR, all mandatory CI checks, the `agent-certification` status from the certification App, resolved review threads and `bypass_actors: []`. A second human approval is optional, not required.
13. **Merge** via protected pull request into `main`. No direct pushes or history rewrites.
14. **Verify Post-Merge** CI on `main`, record `last_merged_upstream_version` = `vX.Y.Z`, and validate candidate provenance (`scripts/generate-rc-provenance.sh`).
15. **Publish** only after the owner's separate release authorization (`W11-08` / `UPSYNC-42`), owner authorization (`UPSYNC-31`), passing CI checks and the [bounded release qualification](../architecture/decisions/ADR-RELEASE-QUALIFICATION.md) of the exact commit. Follow the runbook below; a tag push never publishes.

### When the official upstream endpoint is unavailable

`scripts/version_alignment_gate.py --verify-upstream`, used by CI and the publication preflight, reads the pinned tags and the ledger range from the official Git endpoint. Its answer is authoritative: a mismatch fails.

Only when the endpoint cannot even be listed, the gate requires the Go module proxy (`proxy.golang.org`) to attest that each pinned tag named the pinned commit when it read it from that same endpoint, then fetches those commit IDs from the upstream project's GitHub repository. Commit, tree, ancestry and range checks are the same. The gate prints a notice when it takes this path. It cannot see a tag that upstream moved after the proxy recorded it.

### Publication preflight and immutable delivery

1. After the sync PR merges and passes CI, use a protected release-preparation PR for the merged/certified upstream state, release notes and rebuilt dashboard. Clear the completed integration's in-progress lock. Set `release_qualification_status: "qualified_for_release"` only to prepare the exact release artifact identity. It does **not** grant publication or claim that anything has been published. Leave `published_*` unchanged.
2. Freeze the actual release-preparation merge commit at the tip of `main`. Obtain the full post-merge `ci.yml` run and independent A11 agent certification of that exact commit/tree. The A11 report committed in the release-preparation PR certified that PR's candidate; the gate verified the PR head is the candidate plus only its evidence, and the preflight verifies the merge commit's tree equals that gated head tree and that the committed report matches the record's checksum (it does not re-read the report's content). Branch CI and A11 reports for any other tree do not qualify. The release-preparation PR head must carry a passing `agent-certification` status from the certification App.
3. The owner configures GitHub immutable releases and the repository Actions variables `AGENT_CERT_APP_SLUG` and `AGENT_CERT_APP_ID` (the agent-certification App). (The legacy `RUXBASE_A11_USER_ID` auditor-account variable is no longer read.) Create the `release` environment with deployment branches limited to `main`, and only then add `RUXBASE_RELEASE_SETTINGS_TOKEN` as a secret of that environment (never as a repository secret): a preflight-only token with repository Administration **read** access, used to verify the immutable-release setting. The publication job does not use this credential.
4. The release maintainer (the personal account `AbdullahZaher`, pinned by numeric ID in `scripts/release_publication_gate.py`; the owning organization cannot author comments) posts two separate, unedited JSON comments on the merged release-preparation PR: first the A11 agent's certification record exactly as the agent produced it, then the maintainer's own publication authorization. Both objects contain `tag`, `commit`, `tree`, `upstream_commit` and `upstream_tree` (exact values, not shortened SHAs). In addition:

   | Record | Required fields |
   | --- | --- |
   | A11 agent certification (posted by the maintainer account, authored by the agent) | `"kind": "A11_AGENT_CERTIFICATION"`, `"result": "PASS"`, `"unresolved_mandatory_findings": []`, `"evidence": "<agent technical report permalink>"`, `"agent": {"name": "A11", "model": "…", "session_id": "…"}`, `"participated_in_implementation": false`, `"read_only": true`, `"report_path": "certification/pr-<N>/<name>.md"` (the A11 report committed in the release-preparation PR), `"report_sha256": "<its SHA-256>"` |
   | Release maintainer | `"kind": "PUBLICATION_AUTHORIZATION"`, `"decision": "GO"`, `"qualification_run": <run ID of release-qualification.yml for the commit>`; for maintenance only: `"maintenance_adr_approved": true` |

   The comments are posted by the only account, so the preflight cannot prove agent authorship from the comment itself; agent independence is enforced by the `agent-certification` gate on the release-preparation PR and by the checksum-pinned report. Never write or edit an agent's verdict. A11 verifies the security, upgrade/recovery, performance, distribution metadata and parity evidence, not just CI status. After the post-merge CI, dispatch `release-qualification.yml` on `main`; the owner reviews that run and records the separate publication decision. Do not edit published evidence records; any changed commit requires new records and new exact-head CI.
5. From a clean checkout of the exact candidate, the owner runs the read-only pre-tag check using authenticated GitHub CLI with access to repository administration settings (add the scoped settings token to the command environment, never to Git or logs):

   ```sh
   python3 scripts/release_publication_gate.py --pre-tag --tag "$TAG" \
     --certification "$A11_COMMENT_ID" --authorization "$OWNER_COMMENT_ID"
   ```

6. Only after preflight passes, the owner creates and pushes a signed annotated tag without force, checks that GitHub verifies it, and dispatches `release.yaml` on `main` with the tag and two comment IDs. The workflow repeats preflight, checks the signed tag points at the exact candidate and refuses pre-existing releases or drafts. It uploads archives, SPDX SBOMs, signed checksums and signed provenance to a draft, verifies version metadata and checksums, publishes the immutable release, and then verifies the published release in a separate read-only job. Investigate any failed or partially staged release; do not bypass the gate by editing the tag or clobbering assets.

   Recovery: a run first checks for a release with the tag. A draft or a mutable release stops it before anything is built. A published immutable release switches the run to verification only: the publication gate, build and upload are skipped and the read-only `verify` job checks the published assets. The same check can be run locally with `python3 scripts/verify_published_release.py <tag>` (needs `gh` and `cosign`). Verification retries only while GitHub has not yet created the release attestation, for about five minutes.
7. Verify the GitHub release attestation, signed provenance and signed checksums. Record the published fields via a follow-up PR only after successful publication. Signatures issued by this workflow identify `.github/workflows/release.yaml@refs/heads/main`; signatures of historical artifacts retain their original verification instructions.

### Distribution and rollback

- The development dashboard, source builds and local quickstart use the embedded manifest. The installer provisions local infrastructure and does not choose a server release. Upgrade/rollback by exact verified archive tag (or immutable image digest when supplied); never infer a production release from a development build or a mutable alias.
- `python3 scripts/check_oci_version.py ruxbase:version-check` builds and checks manifest-derived OCI labels against the server and importer. This does not push an image. No registry or package-manager publication channel is configured by this workflow. Adding one requires its own immutable artifact verification and explicit authorization.
- Version matching does not change the existing JS SDK, starter or dependency release lifecycles.

---

### Solo-maintainer governance transition

The owner has selected [agent-based certification](../roadmap/SOLO-MAINTAINER-CERTIFICATION.md). The preflight (`scripts/release_publication_gate.py`) no longer requires a separate auditor GitHub account; it requires an A11 agent certification record, a separate later owner authorization, a passing `agent-certification` status from the owner's certification App on the release-preparation PR head whose tree equals the release tree, a committed A11 report matching the record's checksum, and a `main` ruleset that requires that status with up-to-date branches. Historical releases and their human-review evidence remain unchanged.

If the mirror also lacks the target commit, the gate reads it from the hash-pinned bundle in `upstream/objects/`. This is limited to v0.43.2 and v0.43.3; see `upstream/evidence/v0.43.3-provenance.md`.

## 4. Independent Maintenance & Hotfix Workflow

Ruxbase MUST ship urgent fixes immediately without waiting for PocketBase when addressing:

- PostgreSQL 17/18-specific vulnerabilities, query planner regressions, or locking defects
- Native Row-Level Security (RLS), Service Account, IAM, or tenant-isolation security flaws
- Ruxbase runtime, realtime/WAL, durable job/outbox, function runtime, or storage defects
- Performance regressions or memory leaks
- Container, Helm/Compose deployment, or third-party dependency CVEs (`govulncheck`, `npm audit`, Trivy)

Procedure for a maintenance release on the qualified base `vX.Y.Z`:

1. Ensure hotfix branch originates from `main` (or the qualified release commit) still aligned on `integrated_version: "vX.Y.Z"`.
2. Keep `integrated_version`, `ruxbase_base_version`, and `UPSTREAM.lock.json` `reference_version` unchanged (`vX.Y.Z`). Never record a PocketBase version that is not integrated.
3. Set `ruxbase_display_version` to the smallest patch above the base, the last published Ruxbase version and the known PocketBase releases (`latest_discovered_upstream_version`, `known_tags`) on the same minor line, and `ruxbase_maintenance_revision` to its distance from the base patch. `-rN` versions are not accepted.
4. The numbering is approved ([`ADR-0002`](../architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md)); each release still needs its own owner authorization, with `"maintenance_adr_approved": true`.
5. Run applicable regression and security tests and follow the same protected merge, exact-candidate certification and publication preflight as a base release.
6. State the actual PocketBase baseline in the release notes, and give `go get github.com/AbdullahZaher/ruxbase@<version>` upgrade instructions in security notices.

---

## 5. Mandatory Release Notes Template (Section 10)

Every GitHub Release and release entry under `docs/releases/` MUST follow this structure:

```markdown
# Ruxbase vX.Y.W

- **Ruxbase Release Version:** `vX.Y.W` (`W = Z + N`)
- **Ruxbase Base Version:** `vX.Y.Z`
- **Ruxbase Maintenance Revision:** `<N>` (`0` for base aligned release)
- **Qualified PocketBase Upstream Baseline:** `vX.Y.Z` (commit `<40-hex>`, tree `<40-hex>`)
- **Ancestor Baseline:** `<prior-upstream-tag>` (`<40-hex>`)
- **Commit Provenance Ledger:** `upstream/ledger/<from>-to-<to>.json` (or maintenance hotfix PRs)

## Inherited Upstream Improvements & Fixes
- Summary of `DIRECT_IMPORT` and `DEPENDENCY_UPDATE` changes integrated from PocketBase `vX.Y.Z`.

## Adapted PostgreSQL, RLS & Architecture Changes
- Summary of `ADAPTED_IMPORT`, SQLite exclusions (`SQLITE_SPECIFIC`), Service Account/RLS guards, and intentional API differences (`docs/COMPATIBILITY.md`).

## Ruxbase-Specific Fixes (Runtime, Security, Maintenance)
- Security vulnerabilities, RLS fixes, performance improvements, dependency patches, or infrastructure fixes delivered independently in Ruxbase.

## Schema, Migration & Compatibility Notes
- Clean install, schema migration upgrade guidance, PostgreSQL 17/18 compatibility, JS SDK version compatibility, and Go module explicit pin instructions (`@vX.Y.W`).
- *Historical upgrade note (for first aligned release `v0.42.3`):* Pre-policy tags `v1.0.0`/`v1.1.0` targeted PocketBase `v0.40.6`; see upgrade steps for version numbering realignment.

## Verification & Certification Evidence
- Describe the security, benchmark, upgrade and recovery evidence. Automation appends the exact prepared commit/tree, CI run, A11 certification and publication authorization to the GitHub release notes and provenance (do not try to embed a commit's own SHA in its source tree).

## Known Limitations & Non-Goals
- Explicit statement of any non-applicable upstream items, staging/operational assumptions, or deferred features.
```

---

## 6. Major Upstream Transition Governance (`v0.x` -> `v1.0.0`)

When PocketBase cuts `v1.0.0` (or any subsequent major bump `vN.0.0`), Ruxbase treats it as a **Major Upstream Transition** and MUST NOT bump to `v1.0.0` casually. The pre-policy `v1.0.0` tag is reserved for the historical `v0.40.6` baseline. The release gate rejects that tag (and reserved `v1.1.0`) even if absent on the remote. A future collision blocks publication until the owner approves a distinct distribution identifier that preserves the upstream-aligned canonical base version and immutable history. Never reassign a historical tag.

Required transition checklist before authorizing a major upstream bump:

- [ ] Complete 100% commit classification of the breaking upstream range into `upstream/ledger/<from>-to-v1.0.0.json`.
- [ ] Audit every breaking API, collection schema, hook lifecycle, auth token, and JS/Dart SDK change (`tests/golden/accepted.txt` + `docs/COMPATIBILITY.md`).
- [ ] Verify automated PostgreSQL 17 & 18 schema migration, data preservation, rollback/restore rehearsal, and `ruxbase-import` compatibility across all existing tables, triggers, vector indexes, and RLS policies.
- [ ] Run full security & strict-RLS re-certification (`RUXBASE_RLS_STRICT=true`, negative cross-tenant/privilege-escalation suites, security scanners).
- [ ] Verify matched performance benchmark shows no unapproved degradation against Baseline and Supabase Self-Hosted (`docs/BENCHMARKS.md`).
- [ ] Publish an explicit Upgrade & Breaking Changes Migration Guide in `docs/releases/`.
- [ ] Obtain independent A11 certification and explicit repository owner **GO** authorization (`W11-08`).
