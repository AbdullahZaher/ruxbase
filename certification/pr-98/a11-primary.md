# A11 primary independent certification report: PR 98 (ruxbase/ruxbase)

Candidate commit: 639ab300c41593255a5292dc45388c3c59f441c3
Candidate tree: 48a55a283308b793339c23087f890e44f534b5c8
Base: origin/main 3581372ea155eca5970dfdc4a50dce0358e20edc
Head branch: chore/readme-postgres-discovery (PR open, head equals candidate commit)
Agent: A11, claude-haiku-5-5, session local_38425834-ef87-4601-9663-6dfed3a832f3, primary role
Implementer sessions excluded: local_279d07ff-bbc9-4fe8-9b1a-bdd4c0ff78b5 and local_5f0f295e-f919-4009-bf80-93e38d8d0bc0
Mode: read-only. No repository file was edited, committed, pushed or published.

## Scope and identity

The identities were verified with git rev-parse in the read-only worktree: 639ab300 resolves to 639ab300c41593255a5292dc45388c3c59f441c3 and its tree to 48a55a283308b793339c23087f890e44f534b5c8. The merge-base with origin/main is 3581372ea155eca5970dfdc4a50dce0358e20edc. The candidate changes 52 paths (git diff --name-status with rename detection). It changes no Go file and no ui/src file. The tree has no certification/pr-98 directory; the existing directories are pr-84, pr-86, pr-90, pr-92, pr-93, pr-96, pr-97 and pr-99.

Gate rules were read from origin/main (docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md and scripts/agent_certification_gate.py). The candidate touches .github/workflows/docs-deploy.yml, AGENTS.md, scripts/create-ruxbase-app.mjs and scripts/test-create-ruxbase-app.mjs. These are critical-scope paths, so the gate requires a second independent agent record in addition to this primary record.

## Findings

F1 (low, non-mandatory, open): website/astro.config.mjs line 30 still sets the GitHub social link to https://github.com/AbdullahZaher/ruxbase. This file is not in the candidate diff. The candidate's stated purpose is to use the canonical repository URL in public links, so this is an inconsistency on the public site. Recommended: change the href to https://github.com/ruxbase/ruxbase before merge or record an explicit accepted deferral.

F2 (low, non-mandatory, open): The headline ratio of 5.36x compares against default-configured Supabase only. The supplementary tuned run (sourceClean=false, excluded from the headline) reports 2,822.51 inserts/s at concurrency 200. Against that figure the three-node result is about 2.60x. The tuned numbers appear in the supplementary table, but the headline sentence does not mention them. Recommended: state the tuned comparison in or next to the headline sentence.

F3 (low, non-mandatory, open): The README introduction no longer names the PocketBase base version (v0.40.6 in the base README). The upstream reference now appears only through the UPSTREAM.lock.json link and the upstream policy. LICENSE.md is unchanged, so the license notice is intact. Recommended: restore an explicit upstream version statement.

F4 (info): The candidate is critical scope under the gate rules. A secondary independent agent record is required.

## Verified (no defect found)

Benchmark recomputation: every cell in the README table and in both SVG charts was recomputed as the arithmetic mean of three trials from bench/results/20261122-122216-matched-supabase.jsonl and bench/results/20261122-124102-matched-supabase-tuned.jsonl. The mean of Supabase write p95 at concurrency 200 is 251.575 and is shown as 251.58. All errors are zero. The SHA-256 of the two raw files equals the values recorded in docs/architecture/W11-06-MATCHED-SUPABASE-BENCHMARK.md. The README headline names harness source 66d34926 and image feaa7451. Environment files record sourceClean=true for the default run and sourceClean=false for the tuned run. The commit feaa7451 differs from 66d34926 only in ruxbase.go (16 deletions) and ruxbase_test.go (23 deletions), as the README states. Both runs use 5 CPUs and 6 GiB per stack, and the PostgreSQL settings match the README.

Canonical URLs: no old Pages origin remains in README.md, AGENTS.md, docs/public, website, starters, scripts/create-ruxbase-app.mjs, ui/.env or the documentation workflow, other than the reviewed regex literals. The live check returned HTTP 200 for https://ruxbase.github.io/ruxbase/version.json and HTTP 404 for the old origin. The Go module path github.com/AbdullahZaher/ruxbase is unchanged and intentional.

Dashboard build: each of the nine changed ui/dist chunk pairs and ui/dist/index.html is identical to its base after origin normalization and hashed-name normalization.

Charts: both SVGs have role="img", aria-labelledby, title and desc. Their text labels match the raw data.

Starters and tests: the starter regression tests pass on the exported candidate. The 38 remaining text diffs were checked mechanically, and 35 differ only by origin swap; the other three were read manually.

Product behaviour: the candidate changes documentation, configuration strings, the website build config and a script assertion. It changes no Go or UI source logic.

## Limitations

The website build (npm ci and website/scripts/check-build.mjs) was not run. The UI build and dependency installation were not run. The sitemap and robots output were not checked because website output is not part of the repository. The gate script was not run against PR 98 because no certification record for PR 98 exists in the tree. The live GitHub Pages check covers only version.json. No external search-indexing claim was verified. The benchmark runs have not been independently reproduced.

## Tests

T1 node --test scripts/test-create-ruxbase-app.mjs against a git archive of 639ab300: pass, 2 of 2.
T2 Python recomputation of all benchmark cells from both raw JSONL files: pass, every README cell matches.
T3 SHA-256 of both raw JSONL files: pass, matching the W11-06 record.
T4 Normalized comparison of ui/dist changed bundles against base: pass, 10 of 10 files.
T5 Mechanical comparison of remaining text diffs against base with origin substitution: pass, 35 of 38; 3 manually reviewed and accepted.
T6 gh pr view 98 --repo ruxbase/ruxbase: pass, state OPEN, head 639ab300c41593255a5292dc45388c3c59f441c3, base main.
T7 curl of the canonical and old Pages version.json: pass, 200 and 404.
NOT RUN: website build and check-build.mjs; UI build; agent-certification gate execution.

## Verdict

PASS
This verdict covers the exact candidate commit 639ab300c41593255a5292dc45388c3c59f441c3 and tree 48a55a283308b793339c23087f890e44f534b5c8. No mandatory or high or critical finding is open. Findings F1 to F3 are low and non-mandatory and are recorded above. A secondary independent agent assessment is required because the candidate is critical scope. This is agent technical certification only. It does not constitute owner acceptance, merge authorization, or production or release authorization.
