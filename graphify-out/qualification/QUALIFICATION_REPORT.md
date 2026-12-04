# Graphify repository graph qualification

## Verdict: PASS WITH LIMITATIONS

The unified graph passes structural integrity and eligible-path coverage checks. Coverage means every Graphify-detected eligible repository path has a factual file-level node; it does **not** mean every file was semantically interpreted. Sensitive exclusions remain excluded, and their path strings are redacted from output artifacts. Two model-generated self-rationale edges were dropped as invalid, generated website routes were not misrepresented as local source files, and the remaining limits below stay explicit.

## Candidate and scope

- Source `origin/main` commit used for extraction: `32ac4b93b7dfecafc94a3505c8486aebaffb3a07`
- Source tree: `b65869ce41c255c33b05064283f77ecbd9aa9cdc`
- Prior qualified baseline: `4ad12ecd0d1382ac07224a6f724a586efa41ffea` (tree `b65869ce41c255c33b05064283f77ecbd9aa9cdc`); its tree matches the source tree, but the earlier working tree had 85 additional Git-ignored paths. The later integration commit is separate from this graph source identity.
- Graphify: `0.8.20`
- Detected eligible files: **2017** (code: 1705, document: 225, image: 87); detected sensitive exclusions: **103**
- Unified graph: **19701 nodes**, **35476 distinct undirected edges**, **1083 connected components**, **1528 communities**
- Eligible-path representation: **2017/2017 (100%)**; missing: **0**
- Preserved baseline scope-graph coverage: **1827 unique paths**. Supplemental extraction/semantic inputs are additive; inventory-only file nodes are not counted as content extraction.
- Inventory-only file nodes: **163**. Eligible `tests/data/` paths: **29**, represented as path metadata only; their fixture contents were not semantically extracted in this pass.

## Main synchronization and recovery

- Tracked source delta from the prior qualified baseline: **0 file changes** (no dependency or architecture source changes); source main is exactly `origin/main`.
- Baseline-only paths absent from target-main eligibility: **85**, all Git-ignored/untracked local paths and none copied as source files. The portable `.pi/mcp.json` config was explicitly transferred as the integration deliverable. Sensitive excluded path references in the delivered artifact set: **0** after redacting 10 source/display strings and 2 unresolved link targets.
- Carried scope artifacts sanitized: 23 non-empty scope graphs; the empty `tests/data` graph was omitted so test-fixture directory cloning remains unaffected. Stale/ignored source nodes and incident edges were removed before unification. Semantic fragments were reduced from 66 to 60; 177 stale-source semantic nodes and 86 edges were removed.

## Recovery and relationship evidence

- Golden API fixtures: **665 eligible files**, grouped into **6 logical batches**, maximum **120** per batch (76 sensitive exclusions retained for that scope). Batch manifest and per-batch graph artifacts are under `tests/golden/api/graphify-out/batches/`.
- Semantic carry-forward: the previous workspace recorded **257 attempted files** across 48 chunks (44 passed, 4 failed, with 16 individual retries); these are historical baseline counts, not target-main coverage. After source-path reconciliation, **60 fragments** remain, all schema/provenance validated, covering **228 target-eligible source paths** with **869 nodes** and **401 accepted edges**.
- Domain semantic carry-forward: the previous workspace processed 25 migration/contract/config files. The target-main graph retains **25 domain source paths**, **77 nodes**, and **38 edges** from valid fragments.
- Go metadata: `go list` found 72 packages, 0 incomplete; supplemental analysis generated 70 internal package nodes, 197 import edges, and 543 test edges from source/package metadata. It did not modify application code.
- Literal Markdown/HTML local links: **241 resolved references** were considered from eligible docs; Graphify's relationship evidence contains 498 `references` records overall.
- Evidence-backed cross-scope edges: **504** (conceptually_related_to: 1, implements: 1, imports: 131, references: 103, tests: 268). `contains` was counted only as file-to-source containment; tests/imports come from Go package metadata; references come from explicit local links; semantic edges retain source file and line-range provenance.
- Unresolved local-link candidates: **23**. 18 are `/ruxbase/` published-site routes; 0 map to duplicate eligible source mirrors and were left unresolved rather than choosing one; the rest target generated public artifacts (AI indexes and machine-readable files) not present in the source checkout. 5 non-site candidates target Graphify-ineligible/vendor/static paths. No edge was invented for these routes. Detailed candidates: `graphify-out/qualification/unresolved-local-links.json`.
- Semantic integrity: 60/60 retained fragments schema-valid; no invalid source paths or line citations. 2 self-rationale relationships were discarded; ambiguous/missing semantic endpoints remaining: 0. One `conceptually_related_to` relationship from `CHANGELOG.md` remains explicitly marked `AMBIGUOUS` and is not treated as a source fact.

## Integrity checks

- Unique node IDs: **19701/19701**; duplicate IDs: **0**.
- Dangling edges: **0**; self-loops: **0**.
- Graphify multigraph diagnostic: 0 exact duplicate edges, 0 same-endpoint relation collisions, 0 endpoint collapses; see `graphify-out/qualification/graphify-diagnose.json`.
- Relationship evidence records: **36018** across **35476** endpoint pairs; duplicate provenance keys: **0**. Relation counts: calls: 8437, conceptually_related_to: 124, contains: 23194, defines: 36, implements: 49, imports: 415, imports_from: 223, method: 2434, rationale_for: 46, references: 498, semantically_similar_to: 2, shares_data_with: 8, tests: 543, uses: 9.
- Edge confidence counts across primary and preserved secondary records: AMBIGUOUS: 1, EXTRACTED: 33818, INFERRED: 2199.
- Graphify's simple-graph query/HTML interface traverses the primary edge per endpoint pair; additional distinct relation/provenance records are preserved under `evidence_records` and flattened in `graphify-out/qualification/relationship-evidence.json` so they are not silently lost.
- Nodes with non-null source paths outside the eligible Graphify inventory: **0**.
- Full deterministic path dispositions: `graphify-out/qualification/repository-inventory.json`.

## Agent integration and smoke tests

- Project-level Pi MCP config: `.pi/mcp.json`, using the supported stdio Graphify server. The three GitHub PR tools are hidden; repository graph tools remain in `codemode` exposure. Project trust is required by Pi before loading `.pi/mcp.json`.
- Graphify MCP server connected and advertised its graph tools; direct MCP SDK smoke tests exercised `graph_stats`, a focused `query_graph`, and exact source-node lookups across backend, dashboard, API contract, security tests, CI, docs, and deployment config. All lookups returned the expected `source_file`; see `graphify-out/qualification/mcp-smoke-tests.json`.
- Runtime note: Graphify 0.8.20's MCP adapter requires the pre-2.0 Python MCP SDK API (`mcp.types.AnyUrl`). Reproducible setup: `python3 -m pip install 'graphifyy==0.8.20' 'mcp==1.30.0'`. The environment was qualified with `mcp==1.30.0`; `mcp==2.3.0` failed to import this symbol. The project's Graphify graph and code remain independent of this optional runtime dependency.
- `pi mcp list` showed Graphify connected; the command's overall exit status remains 1 because an unrelated preconfigured Radius server needs sign-in. This does not block Graphify.

## Limitations and non-claims

- The 100% figure is eligible path representation by explicit file nodes, not a claim of full semantic understanding or complete relationships for every file. **163** files are represented by inventory-only file nodes.
- Graphify's structural edges include inferred relationships (2199 final primary edges); the MCP summary reports 94% extracted / 6% inferred / 0% ambiguous for its primary graph view, while the complete flattened evidence ledger contains 1 `AMBIGUOUS` record(s). Treat inferred edges as navigational hypotheses, not source facts, and do not read the compact MCP percentage as exhaustive provenance.
- Graphify's root HTML uses a version-pinned vis-network script from `https://unpkg.com` with Subresource Integrity. The graph payload is embedded locally; no query, fetch, beacon, or graph-data upload path was found. Opening the HTML requires that static CDN GET unless the library is bundled offline.
- The image pass provides one vision-derived construction-grid description; other eligible images are represented by path metadata only.
- Public `/ruxbase/...` URLs are deployment routes, not necessarily source files. Documentation publishing defines AI indexes and machine-readable resources as generated static artifacts; they were not added as phantom file nodes.
- The `pi mcp list` global status is not fully green due Radius authentication. No GitHub PR/list/impact tool was called.
- No application source was modified. The integration candidate contains Graphify artifacts, qualification evidence, and `.pi/mcp.json`; it does not merge to `main` or authorize deployment/release. The source-main SHA above is the graph input identity; the later integration commit SHA is recorded separately in the delivery handoff.

## Artifacts

- Unified graph: `graphify-out/graph.json`
- Flattened relationship/provenance ledger: `graphify-out/qualification/relationship-evidence.json`
- Visualization: `graphify-out/graph.html`
- Graphify summary: `graphify-out/GRAPH_REPORT.md`
- Qualification inventory: `graphify-out/qualification/repository-inventory.json`
- Integrity ledger: `graphify-out/qualification/final-integrity.json`
- Go relationships: `graphify-out/qualification/go-package-relationships.json`
- Semantic self/endpoint findings: `graphify-out/qualification/semantic-ambiguous-edges.json`
- MCP smoke test: `graphify-out/qualification/mcp-smoke-tests.json`
- MCP project config: `.pi/mcp.json`
