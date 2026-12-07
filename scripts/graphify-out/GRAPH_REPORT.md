# Graph Report - scripts  (2026-12-04)

## Corpus Check
- 37 files · ~15,843 words
- Verdict: corpus is large enough that graph structure adds value.

## Summary
- 299 nodes · 636 edges · 24 communities (17 shown, 7 thin omitted)
- Extraction: 94% EXTRACTED · 6% INFERRED · 0% AMBIGUOUS · INFERRED: 40 edges (avg confidence: 0.73)
- Token cost: 0 input · 0 output

## Graph Freshness
- Built from commit: `4ad12ecd`
- Run `git rev-parse HEAD` and compare to check if the graph is stale.
- Run `graphify update .` after code changes (no API cost).

## Community Hubs (Navigation)
- [[_COMMUNITY_Community 0|Community 0]]
- [[_COMMUNITY_Community 1|Community 1]]
- [[_COMMUNITY_Community 2|Community 2]]
- [[_COMMUNITY_Community 3|Community 3]]
- [[_COMMUNITY_Community 4|Community 4]]
- [[_COMMUNITY_Community 5|Community 5]]
- [[_COMMUNITY_Community 6|Community 6]]
- [[_COMMUNITY_Community 7|Community 7]]
- [[_COMMUNITY_Community 8|Community 8]]
- [[_COMMUNITY_Community 9|Community 9]]
- [[_COMMUNITY_Community 10|Community 10]]
- [[_COMMUNITY_Community 11|Community 11]]
- [[_COMMUNITY_Community 12|Community 12]]
- [[_COMMUNITY_Community 13|Community 13]]
- [[_COMMUNITY_Community 14|Community 14]]
- [[_COMMUNITY_Community 15|Community 15]]
- [[_COMMUNITY_Community 16|Community 16]]
- [[_COMMUNITY_Community 17|Community 17]]
- [[_COMMUNITY_Community 18|Community 18]]
- [[_COMMUNITY_Community 19|Community 19]]
- [[_COMMUNITY_Community 20|Community 20]]
- [[_COMMUNITY_Community 21|Community 21]]
- [[_COMMUNITY_Community 22|Community 22]]
- [[_COMMUNITY_Community 23|Community 23]]

## God Nodes (most connected - your core abstractions)
1. `evaluate_and_sync()` - 35 edges
2. `UpstreamMonitorTests` - 24 edges
3. `str` - 22 edges
4. `MonitorError` - 20 edges
5. `Path` - 20 edges
6. `validate_repo_alignment()` - 18 edges
7. `Any` - 17 edges
8. `_base_state()` - 17 edges
9. `GitHubIssueClient` - 15 edges
10. `_FakeIssueClient` - 15 edges

## Surprising Connections (you probably didn't know these)
- `_FakeIssueClient` --uses--> `MonitorError`  [INFERRED]
  test_upstream_monitor.py → upstream_monitor.py
- `UpstreamMonitorTests` --uses--> `MonitorError`  [INFERRED]
  test_upstream_monitor.py → upstream_monitor.py
- `inspect_archive()` --calls--> `Any`  [INFERRED]
  release_go_inventory.py → upstream_monitor.py
- `verify_publication()` --calls--> `Any`  [INFERRED]
  release_publication_gate.py → upstream_monitor.py
- `summarize()` --calls--> `bool`  [INFERRED]
  check_release_evidence.py → upstream_monitor.py

## Communities (24 total, 7 thin omitted)

### Community 0 - "Community 0"
Cohesion: 0.10
Nodes (42): Any, bool, bytes, float, build_version_report(), cross_verify_git_tags(), default_git_ls_remote(), default_http_get() (+34 more)

### Community 1 - "Community 1"
Cohesion: 0.16
Nodes (10): _base_state(), _FakeIssueClient, _http_json(), Unit and edge-case tests for scripts/upstream_monitor.py (Section 12.5 scenarios, _release(), UpstreamMonitorTests, evaluate_and_sync(), Do not forward metadata requests or GitHub credentials to another origin. (+2 more)

### Community 2 - "Community 2"
Cohesion: 0.16
Nodes (18): main(), github(), main(), verify_publication(), Verify publication rules without writing tags, comments or GitHub releases., Regression coverage for the offline and release-candidate alignment checks., VersionAlignmentGateTests, expected_candidate_version() (+10 more)

### Community 3 - "Community 3"
Cohesion: 0.23
Nodes (14): InventoryTests, annotated_paths(), classify(), fetch_tag(), git(), main(), module_path_only(), read_policy() (+6 more)

### Community 4 - "Community 4"
Cohesion: 0.19
Nodes (11): Path, build_inventory(), digest(), git(), inspect_archive(), load_version_authority(), main(), ReleaseGoInventoryTest (+3 more)

### Community 5 - "Community 5"
Cohesion: 0.14
Nodes (15): apiStatuses, args, consoleErrors, evaluate(), failedRequests, failures, m, [origin, draftName] (+7 more)

### Community 6 - "Community 6"
Cohesion: 0.26
Nodes (7): int, str, main(), summarize(), verify(), Regression tests for release evidence and checklist reconciliation., ReleaseEvidenceTests

### Community 8 - "Community 8"
Cohesion: 0.23
Nodes (9): RuntimeError, await_ready(), Run the documented Docker Compose Quickstart in a disposable CI project.  Requir, request(), await_http(), docker(), provision(), Full Phase 3 starter acceptance on an isolated GitHub Actions runner.  The test (+1 more)

### Community 9 - "Community 9"
Cohesion: 0.24
Nodes (10): choices, fail(), input, main(), opts, out(), positional, root (+2 more)

### Community 10 - "Community 10"
Cohesion: 0.18
Nodes (8): cli, dry, lock, pkg, proc, response, root, target

### Community 11 - "Community 11"
Cohesion: 0.25
Nodes (6): content, errors, lines, markdownFiles, root, status

### Community 12 - "Community 12"
Cohesion: 0.38
Nodes (4): as_json(), call(), current_user(), Negative and positive Next.js App Router cookie-session integration.  Runs again

### Community 13 - "Community 13"
Cohesion: 0.60
Nodes (4): checkPlan(), run(), verifyPlans(), accepted

### Community 14 - "Community 14"
Cohesion: 0.33
Nodes (3): args, checks, result

### Community 15 - "Community 15"
Cohesion: 0.40
Nodes (3): data, exe, server

### Community 16 - "Community 16"
Cohesion: 0.50
Nodes (3): folder, lock, packageJson

### Community 17 - "Community 17"
Cohesion: 0.67
Nodes (3): cleanup(), MSYS_NO_PATHCONV, gen-fixtures.sh script

## Knowledge Gaps
- **48 isolated node(s):** `SSLContext`, `sdk-test.sh script`, `root`, `cli`, `response` (+43 more)
  These have ≤1 connection - possible missing edges or undocumented components.
- **7 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **Why does `evaluate_and_sync()` connect `Community 1` to `Community 0`, `Community 3`?**
  _High betweenness centrality (0.121) - this node is a cross-community bridge._
- **Why does `Path` connect `Community 4` to `Community 0`, `Community 2`, `Community 3`?**
  _High betweenness centrality (0.101) - this node is a cross-community bridge._
- **Why does `MonitorError` connect `Community 0` to `Community 8`, `Community 1`?**
  _High betweenness centrality (0.076) - this node is a cross-community bridge._
- **Are the 3 inferred relationships involving `UpstreamMonitorTests` (e.g. with `GitHubIssueClient` and `MonitorError`) actually correct?**
  _`UpstreamMonitorTests` has 3 INFERRED edges - model-reasoned connections that need verification._
- **Are the 2 inferred relationships involving `MonitorError` (e.g. with `_FakeIssueClient` and `UpstreamMonitorTests`) actually correct?**
  _`MonitorError` has 2 INFERRED edges - model-reasoned connections that need verification._
- **Are the 17 inferred relationships involving `Path` (e.g. with `main()` and `.setUp()`) actually correct?**
  _`Path` has 17 INFERRED edges - model-reasoned connections that need verification._
- **What connects `SSLContext`, `Structured fail-closed monitor error.`, `Parse strictly formatted stable vMAJOR.MINOR.PATCH tag.` to the rest of the system?**
  _74 weakly-connected nodes found - possible documentation gaps or missing edges._