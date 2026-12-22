# A11 primary certification: ruxbase/ruxbase PR #100

## Identity and provenance

- Candidate commit: 412166da17b7ed620029298fa5e2c196e3da3496
- Candidate tree: 6e501a788d9bead780e5141a99d3825ef87eea10
- Base (merge-base): 35cba3f832558867a4f71599f5d96935e9691ba9
- Head branch: website-migration-followup (4 commits). At review time refs/pull/100/head equalled the candidate and refs/heads/main equalled the base.
- Reviewer: A11, role primary, model claude-sonnet-5-6, sessionId local_71269d71-9142-4840-8fda-7f6fde087dde (read from get_session "self" before the review).
- Implementer sessions: local_5f0f295e-f919-4009-bf80-93e38d8d0bc0, local_279d07ff-bbc9-4fe8-9b1a-bdd4c0ff78b5. The reviewer is neither. local_5f0f295e started this review session and supplied the task brief; it supplied no verdict.
- Read-only: no edit, commit, push, deployment or workflow dispatch. Builds and mutation experiments ran in a disposable clone in this session's scratchpad. The only files written outside it are these records and logs.

## Scope

Classified critical: the change edits the guard that decides whether a documentation deployment may proceed. The gate's path patterns do not match website/scripts/, so this classification is a judgement, and it requires a separate secondary assessment.

Files inspected (all six changed files, by full diff; the guard, its test and website/package.json also in full):

- docs/RLS.md: one link moves to github.com/ruxbase/ruxbase. The target docs/architecture/W01-M01-PROVISIONING-READINESS.md exists in the candidate. No other text change.
- docs/contracts/reference.json: the docs/RLS.md evidence hash becomes c990927a7ed3ece648456346d576f289023b42be, which equals `git rev-parse 412166da:docs/RLS.md` (base blob was e6b6d5577b8d57a29936020761f30867d58aac92).
- website/astro.config.mjs: the GitHub social link only.
- website/package.json: adds tests/check-main-ci.test.mjs to test:foundation. No dependency or lockfile change.
- website/scripts/check-main-ci.mjs: one token changes, 'AbdullahZaher/ruxbase' to 'ruxbase/ruxbase'. The exact comparison, refs/heads/main check, 40-hex SHA check, token check, seven required workflows, head_sha/branch/event filter, newest-run selection, redirect refusal and timeout are unchanged.
- website/tests/check-main-ci.test.mjs: new; 23 tests.

Also read: .github/workflows/docs-deploy.yml (the guard's only caller, workflow_dispatch only, with job-level refs/heads/main condition) and the workflow lines that run test:foundation (docs-deploy.yml, docs-build-candidate.yml).

## Guard test assessment

The test spawns the real script with a data: module that replaces fetch, and with a fully replaced environment. It asserts that the canonical repository on a green main passes and that the request goes to api.github.com/repos/ruxbase/ruxbase. It rejects the legacy owner in two spellings, another owner, a suffixed name, a case variant, a sibling repository and an empty value; non-main refs including main-hotfix, feature/main, a tag, a pull ref and a bare "main"; an empty token; malformed SHAs; and non-green run sets. Rejections of context assert that no fetch happened.

Mutation check (logs/mutation.log): removing the repository check, the ref check, the token check, the SHA check, the conclusion check or the head_sha filter, one at a time, each makes the suite fail. Unmutated: 23 of 23 pass.

## Built output

- Canonical links on the two sampled pages are under https://ruxbase.github.io/ruxbase/; every sitemap-0.xml location is under that prefix; sitemap-index.xml points to sitemap-0.xml.
- llms.txt and llms-integrations.txt name source commit 412166da and link GitHub only under ruxbase/ruxbase (plus third-party PocketBase SDKs). check-ai.mjs verified canonical URLs, sitemap, AI discovery and source identity for 48 pages.
- Remaining AbdullahZaher strings in built text output are the Go module import paths, which are meant to stay.

## Tests

All run by this reviewer in the disposable clone at the candidate (Node v26.13.0, npm 12.2.2), all exit 0:

| Command (in website/) | Result |
| --- | --- |
| npm ci --no-audit --no-fund | pass |
| npm run test:foundation | 32/32 pass |
| npm run test:ai | 3/3 pass |
| npm run build | 49 pages; 57 evidence blobs verified; 193-file artifact sealed |
| node scripts/check-build.mjs | pass; 48 pages |
| node scripts/check-ai.mjs | pass |
| npm run test:retrieval | exit 0; main proxy 27/30, critical failures 0; other proxies all pass |
| node --test tests/check-main-ci.test.mjs with mutations | every mutation detected |

The three retrieval misses (build, database, liveness) were not compared with the base; the diff changes no retrieval input apart from one URL in the RLS guide.

## Findings

No critical, high, medium or low finding. No mandatory finding.

- F1 (info, open, outside this PR): other legacy identity references remain. .github/workflows/release.yaml line 31 still requires github.repository == 'AbdullahZaher/ruxbase', so the release job would be skipped in the transferred repository (it fails closed). .github/SECURITY.md (advisory link and cosign identity regexp) and the issue templates also use the old path. These need a separately reviewed follow-up before any release; whether old signatures need the old identity must be considered there.
- F2 (info, open): the new test does not cover the HTTP-error or total_count > 100 branches. Those lines are unchanged by this PR.
- F3 (info, open, predates this PR): website/graphify-out/graph.json is tracked at the base and holds local user path strings. It is not touched here and was not seen in the built output.

## Limitations

- At the last check, CI jobs build (main workflow), dev (macos-latest), lighthouse, release-snapshot, starter-integration, test (17) and test (18) were still pending. This report does not attest them; they must be green on this commit before merge. The agent-certification check fails only because evidence is not yet committed.
- CI and the deploy workflow use Node 25.2.1; local runs used Node 26.13.0.
- Browser smoke, Lighthouse, OpenAPI validation, recovery rehearsal and npm audit were not run locally.
- The live deployment guard was not run against the GitHub API, and no deployment was performed or authorized.
- JSON-LD and robots.txt are absent and out of scope by instruction.

## Verdict

PASS

This certifies the candidate's change only. It is not merge, deployment, publication or release authorization.
