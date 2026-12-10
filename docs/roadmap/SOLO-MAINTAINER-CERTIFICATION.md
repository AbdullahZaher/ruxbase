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

Transition: the owner has selected agent-based certification; existing executable GitHub rulesets and release preflight constraints remain binding until migrated through an authorized, tested governance change. Do not remove required human approval from a live ruleset before the replacement evidence gate is enforceable. Do not spoof an auditor GitHub ID, self-approve a PR, disable checks, change historic approvals, or use bypass to transition. Migrate ruleset #27761929 and the release preflight's auditor identity checks, including positive and fail-closed negative tests and exact-SHA evidence. Record the verified live settings and post-migration checks. Where a legacy control still requires another account, report it as a governance migration blocker, not as an engineering certification requirement. No publication until the release-specific migration and all release gates are satisfied.

## Active PR #82

Do not wait for another person's technical report as a permanent requirement. Use separately invoked A11 agent review of the DEV policy and R03 local correction, then the exact final integrated candidate, with an additional agent assessment of evidence integrity as appropriate. The earlier incomplete review remains historical evidence and is not certification. Preserve the strict S7 failures, R05, memory budget, `qualificationPass=false`, and all formal qualification limitations. No retroactive DEV labels, unauthorized merge, VPS operation or production release. The final candidate and the separate owner decision for isolated VPS testing are still required.

## Reporting

Distinguish agent technical certification, owner acceptance, live branch-gate enforcement, formal qualification and production authorization. Missing tools or infrastructure are BLOCKED/NOT RUN, not PASS. Historical reports are immutable; the new policy does not recertify them.
