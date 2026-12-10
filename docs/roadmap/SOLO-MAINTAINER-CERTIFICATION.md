# Solo Maintainer & Agent-Based Certification Policy

Owner decision: 2026-12-10. Scope: Ruxbase engineering, integration and release governance. The project owner is the sole human maintainer and final decision authority. A second human reviewer is optional, not a technical certification requirement. This policy is prospective; preserve all historical findings, review identities, approvals and failures.

## Roles and independence

- A01 coordinates implementation; A02–A10 implement and test assigned scopes.
- A11 is a separately invoked read-only certification agent, with no participation in authoring or fixing the candidate being audited. Give it the frozen source, requirements and raw evidence, not a prewritten verdict. It may run read-only inspections and tests in disposable environments; never grant it merge, publish, production or policy mutation authority.
- For critical security, data integrity, migration and release changes, obtain a second independently invoked agent assessment of the affected scope, preferably using a different model when available. Conflicts, missing evidence or inability to establish role separation remain HOLD.
- The owner alone authorizes acceptance, merge, qualification, release and deployment as distinct decisions. An agent assessment is not human independent review; never impersonate another person or attribute a review to an account that did not perform it.

## Certification record

A11 must produce its own report tied to exact full commit and tree, base and scope, agent/session provenance and role separation, actual files/symbols inspected, raw evidence references/checksums, tests independently run and their outcomes, findings with severity and reproducible evidence, limitations, and explicit verdict (PASS, REQUEST_CHANGES, HOLD). A template, a green CI badge or an unverified summary is insufficient. Reviewers must not self-certify their implementation. Any candidate change invalidates its prior certification for the changed scope and requires exact-candidate review. No open mandatory finding or missing mandatory evidence may be silently accepted.

## Integration and release controls

Keep protected PR integration, mandatory CI checks, exact-head evidence, unresolved-review-thread handling, no force pushes or deletion, and no bypass actors. Target steady state: no required second-human approval; use an enforceable required agent-certification evidence check and a separate owner authorization record. The evidence check must validate candidate identity, provenance, report completeness, verdict and mandatory findings, fail closed, and be controlled outside the candidate's ability to mark itself passing. Agent reports do not replace runtime testing, mandatory security/performance/soak gates, or owner authorization.

Transition: historic human approvals and reports stay as recorded. The migration removed the second-human approval from ruleset #27761929 only after the replacement gate below was verified live (fail-closed and passing) on the exact governance PR; the verified live settings are recorded in that PR's certification evidence. Do not spoof an auditor GitHub ID, self-approve a PR, disable checks, change historic approvals, or use bypass. No publication until the release-specific gates are satisfied.

## Agent certification evidence gate

Executable definition: [`.github/workflows/agent-certification.yml`](../../.github/workflows/agent-certification.yml) and [`scripts/agent_certification_gate.py`](../../scripts/agent_certification_gate.py), tested by `scripts/test_agent_certification_gate.py` in required CI.

1. Freeze the candidate. Hand A11 the PR number, exact commit/tree/base, requirements and raw evidence. The implementer must not draft A11's verdict.
2. A11 writes `certification/pr-<N>/<name>.json` (record) and `<name>.md` (full technical report). Commit them unchanged, in commits that touch nothing else, on top of the candidate. Any later code change makes the candidate the new commit and invalidates the records.
3. The workflow runs from the protected base branch (`pull_request_target`), reads the PR only through the GitHub API, and sets commit status `agent-certification` on the exact head it evaluated (a head that moves mid-run fails). Ruleset #27761929 requires that status from the GitHub Actions app and requires branches to be up to date, so the gated head tree is the merged tree.

The gate FAILS unless every check holds: same-repository PR; the head tree equals the candidate tree except for this PR's evidence directory (exact Git tree comparison, independent of API file-list limits) and evidence commits only add files there; the candidate touches no certification evidence; each record has schema 1, kind `A11_AGENT_CERTIFICATION`, this PR, exact candidate commit, tree and merge-base; agent `A11` with model, session id and invocation time; `participated_in_implementation: false`, `read_only: true`, and a session id absent from `implementer_session_ids`; `inspected_files` covers every file the PR changes, including rename sources; evidence items carry SHA-256 (any `certification/` reference must exist in this PR's evidence and match); at least one independently executed test passed and none failed; no open finding that is mandatory or high/critical; verdict `PASS`; and a checksum-pinned report, distinct per assessment, that names the commit and tree, has tests, findings, limitations and one Verdict section, and states an unqualified PASS there. If the PR changes critical paths (`.github/`, `scripts/`, `migrations/`, release docs, this policy, AGENTS.md, dependency locks, build/container files, or auth/security/crypto/permission/migration files, judged by both new and rename-source paths), every record must classify the scope critical and a `secondary` record from a different agent session is required. API errors, malformed data or missing files fail closed.

Residual limits, stated honestly: the solo owner account commits all evidence, so the gate cannot cryptographically prove a record came from an agent rather than a person; it proves completeness, exact identity and consistency, and makes any fabrication a deliberate, auditable act. A PR that adds its own workflow could also publish a status in the same context from GitHub Actions; such a change is critical scope, so two independent agents must inspect it. The one-time bootstrap `pull_request` trigger in the workflow must be removed by a follow-up PR after the gate reaches `main`. The gate does not replace runtime tests, security/performance/soak gates, formal qualification or owner authorization.

## Active PR #82

Do not wait for another person's technical report as a permanent requirement. Use separately invoked A11 agent review of the DEV policy and R03 local correction, then the exact final integrated candidate, with an additional agent assessment of evidence integrity as appropriate. The earlier incomplete review remains historical evidence and is not certification. Preserve the strict S7 failures, R05, memory budget, `qualificationPass=false`, and all formal qualification limitations. No retroactive DEV labels, unauthorized merge, VPS operation or production release. The final candidate and the separate owner decision for isolated VPS testing are still required.

## Reporting

Distinguish agent technical certification, owner acceptance, live branch-gate enforcement, formal qualification and production authorization. Missing tools or infrastructure are BLOCKED/NOT RUN, not PASS. Historical reports are immutable; the new policy does not recertify them.
