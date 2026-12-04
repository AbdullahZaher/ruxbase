# Graphify repository graph qualification

## Verdict: PASS WITH LIMITATIONS

The unified graph passes structural integrity and eligible-path coverage checks. Coverage means every Graphify-detected eligible repository path has a factual file-level node; it does **not** mean every file was semantically interpreted. Sensitive exclusions remain excluded. Two model-generated self-rationale edges were dropped as invalid, generated website routes were not misrepresented as local source files, and the remaining limits below stay explicit.

## Candidate and scope

- HEAD commit: `4ad12ecd0d1382ac07224a6f724a586efa41ffea`
- HEAD tree: `b65869ce41c255c33b05064283f77ecbd9aa9cdc`
- Graphify: `0.8.20`
- Detected eligible files: **2102** (code: 1718, document: 289, image: 95); detected sensitive exclusions: **104**
- Unified graph: **20252 nodes**, **36250 distinct undirected edges**, **1132 connected components**, **1591 communities**
- Eligible-path representation: **2102/2102 (100%)**; missing: **0**
- Preserved baseline scope-graph coverage: **1830 unique paths**. Supplemental extraction/semantic inputs are additive; inventory-only file nodes are not counted as content extraction.
- Inventory-only file nodes: **235**. Eligible `tests/data/` paths: **29**, represented as path metadata only; their fixture contents were not semantically extracted in this pass.

## Recovery and relationship evidence

- Golden API fixtures: **665 eligible files**, grouped into **6 logical batches**, maximum **120** per batch (76 sensitive exclusions retained for that scope). Batch manifest and per-batch graph artifacts are under `tests/golden/api/graphify-out/batches/`.
- Semantic documentation extraction: **257 input files** in 48 original chunks; 44 chunks passed, 4 failed validation/parsing. All **16** individual retry fragments passed validation. The final merge contains **66 schema-valid fragments**, **276 source paths with semantic nodes**, **1046 nodes**, and **487 accepted semantic edges**.
- Domain semantic extraction: **25 migration/contract/config files**, 5/5 chunks passed (77 nodes, 38 edges).
- Go metadata: `go list` found 72 packages, 0 incomplete; supplemental analysis generated 71 internal package nodes, 205 import edges, and 569 test edges from source/package metadata. It did not modify application code.
- Literal Markdown/HTML local links: **282 resolved references** were considered from eligible docs; Graphify's final graph contains 547 unique `references` edges overall.
- Evidence-backed cross-scope edges: **533** (conceptually_related_to: 1, implements: 1, imports: 131, references: 132, tests: 268). `contains` was counted only as file-to-source containment; tests/imports come from Go package metadata; references come from explicit local links; semantic edges retain source file and line-range provenance.
- Unresolved local-link candidates: **125**. 120 are `/ruxbase/` published-site routes; 36 map to duplicate eligible source mirrors and were left unresolved rather than choosing one; the rest target generated public artifacts (AI indexes and machine-readable files) not present in the source checkout. 5 non-site candidates target Graphify-ineligible/vendor/static paths. No edge was invented for these routes. Detailed candidates: `graphify-out/qualification/unresolved-local-links.json`.
- Semantic integrity: 66/66 fragments schema-valid; no invalid source paths or line citations. 2 self-rationale relationships were discarded; ambiguous/missing semantic endpoints remaining: 0.

## Integrity checks

- Unique node IDs: **20252/20252**; duplicate IDs: **0**.
- Dangling edges: **0**; self-loops: **0**.
- Graphify multigraph diagnostic: 0 exact duplicate edges, 0 same-endpoint relation collisions, 0 endpoint collapses; see `graphify-out/qualification/graphify-diagnose.json`.
- Relationship evidence records: **36804** across **36250** endpoint pairs; duplicate provenance keys: **0**. Relation counts: calls: 8446, conceptually_related_to: 169, contains: 23854, defines: 36, implements: 66, imports: 415, imports_from: 223, inherits: 2, method: 2434, rationale_for: 47, references: 547, semantically_similar_to: 5, shares_data_with: 8, tests: 543, uses: 9.
- Edge confidence counts across primary and preserved secondary records: AMBIGUOUS: 1, EXTRACTED: 34586, INFERRED: 2217.
- Graphify's simple-graph query/HTML interface traverses the primary edge per endpoint pair; additional distinct relation/provenance records are preserved under `evidence_records` and flattened in `graphify-out/qualification/relationship-evidence.json` so they are not silently lost.
- Nodes with non-null source paths outside the eligible Graphify inventory: **0** (paths are retained as inherited Graphify provenance; they are not counted toward eligible coverage).
- Full deterministic path dispositions: `graphify-out/qualification/repository-inventory.json`.

## Agent integration and smoke tests

- Project-level Pi MCP config: `.pi/mcp.json`, using the supported stdio Graphify server. The three GitHub PR tools are hidden; repository graph tools remain in `codemode` exposure. Project trust is required by Pi before loading `.pi/mcp.json`.
- Graphify MCP server connected and advertised its graph tools; direct MCP SDK smoke tests exercised `graph_stats`, a focused `query_graph`, and exact source-node lookups across backend, dashboard, API contract, security tests, CI, docs, and deployment config. All lookups returned the expected `source_file`; see `graphify-out/qualification/mcp-smoke-tests.json`.
- Runtime note: Graphify 0.8.20's MCP adapter requires the pre-2.0 Python MCP SDK API (`mcp.types.AnyUrl`). The environment was qualified with `mcp==1.30.0`; `mcp==2.3.0` failed to import this symbol. The project's Graphify graph and code remain independent of this optional runtime dependency.
- `pi mcp list` showed Graphify connected; the command's overall exit status remains 1 because an unrelated preconfigured Radius server needs sign-in. This does not block Graphify.

## Limitations and non-claims

- The 100% figure is eligible path representation by explicit file nodes, not a claim of full semantic understanding or complete relationships for every file. **235** files are represented by inventory-only file nodes.
- Graphify's existing structural edges include inferred relationships (2217 final edges); the MCP reports 94% extracted / 6% inferred / 0% ambiguous. Treat inferred edges as navigational hypotheses, not source facts.
- The image pass provides one vision-derived construction-grid description; other eligible images are represented by path metadata only.
- Public `/ruxbase/...` URLs are deployment routes, not necessarily source files. Documentation publishing defines AI indexes and machine-readable resources as generated static artifacts; they were not added as phantom file nodes.
- The `pi mcp list` global status is not fully green due Radius authentication. No GitHub PR/list/impact tool was called.
- This work generated local Graphify artifacts and `.pi/mcp.json` only; no application source was modified, and no commit, push, publication, or deployment was performed.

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
