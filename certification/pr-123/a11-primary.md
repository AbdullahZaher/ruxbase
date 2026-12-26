# A11 primary certification report, PR 123

- Candidate commit: 09b09f3f8ccf861161bb9ea1ce6aa86a722354ce
- Candidate tree: 7f42cfd0a894285602f13bf5a512418cdd3e701c
- Merge base: 21b31ca5dcf01adc25dce9e8b06f4550f07872f5
- Role: primary, agent A11, model claude-opus-5-6. No part in authoring or fixing the candidate. Read-only except for this report and its record.
- Scope: critical (.github/, scripts/ and a dependency lock).

## What was inspected

Every changed path, renames expanded. Source, tests, docs, scripts, workflow and lock changes were read as diffs, and the main changed files in full. The generated ui/dist assets, including the deleted ones, were not read line by line: a clean npm ci and build from an export of the candidate produced a ui/dist identical to the committed one.

## Tests

Run by this agent on macOS arm64, Go 1.27.0, Node 26.13.0, PostgreSQL 17 and 18:

| Check | Result |
| --- | --- |
| go vet and gofmt on core, apis, tests/e2e; SQL pattern check | pass |
| Focused Go tests in core, tests/e2e and apis (operations, studio, RPC, tables, security, control plane, realtime), both PostgreSQL versions | pass; six opt-in or load tests skip themselves |
| Own Go probe, both versions: catalog fingerprint around ten metadata and operations reads and refused calls, 401/403/200 matrix, same name in two schemas, SECURITY DEFINER per schema, overloads, wrong registered schema, unusual schema names, missing jobs and storage tables, revoked token | pass |
| Node tests: generator, live list for both starters, doctor, studio panels (43) | pass |
| Starter locks, documentation status | pass |
| ui/dist rebuild comparison | identical |
| scripts/check-starter-browser.mjs in Chrome, generated React (Vite) and Next.js (production build) against a live server | pass |
| Own Chrome probe, both starters | pass |

The Chrome probe covered: guest list, newest 20 with live update and refill after a delete, a list response held back across sign-out and another sign-in, a create held back across sign-out, idle revocation (noticed after 60 to 61 s), revocation during an active create, empty form fields and browser storage after each session end, and the guest list returning.

The first Next.js runs failed because of my own setup, not the candidate: the build used the default backend port, and a later run replayed migration files left by the previous one. Both were corrected and the checks then passed.

GitHub CI was read, not rerun. When last read all jobs had passed except test (17) and test (18), still pending, and the certification gate, which fails as expected without evidence.

## Requirement assessment

1. Starters: met. Records are bound to the identity that loaded them, closed lists ignore late responses, and every session end clears the auth store, records and typed values.
2. Unavailable metrics: met. Failed reads are named in one optional field, raise a warning alert, are left out of Prometheus and shown as unavailable. A real zero is still exported. An unreadable storage table blocks the release check, and the capacity endpoint returns an error instead of assuming a limit.
3. Metadata: met. The catalog fingerprint was unchanged by reads and no registry table was created. Functions are resolved and called by schema, ambiguous names are refused, and a wrong registry entry fails closed. Authorization results were as expected.
4. CI: met. One step runs one more test file, the generator test imports the live list suite, and the browser check gains assertions. Nothing was removed or relaxed.
5. Scope: met. No tag points at the candidate and no release or deployment file changes.

## Findings

Earlier round, checked again on this commit:

- F1 (medium, mandatory), form values surviving a session end: resolved. Confirmed in Chrome for both starters.
- F2 (low), assumed connection limit: resolved, with a regression test.
- F3 (low), failed slot query with the hooks source: resolved in source for cluster nodes. A single node has no slot to measure and still exports 0.
- S-2 (low), undocumented refusal of ambiguous exposed functions: resolved in docs/OPERATIONS.md.
- S-4 (info), schema names that cannot be quoted: resolved, they are refused before exposure.

Open, none mandatory:

- F4 (info): plugins/jsvm/internal/types/generated/types.d.ts was not regenerated for the new snapshot field and error value.
- F5 (info): core/sql_rpc.go ListRPCFunctions ignores an error of the per-function exposure count, so a failed read would list the function as not exposed. This predates the change; calls use a separate lookup that returns the error.
- F6 (info): the operations guide does not mention the metrics_unavailable alert or that a Prometheus series can be absent. Operators with threshold rules should also alert on absence.

## Limitations

- Not run: full Go suites, race detector, SDK suite, upgrade rehearsal, load tests and benchmarks. Mandatory CI covers the full suites; test (17) and test (18) must finish successfully before merge.
- The failed slot query on a cluster node and the replication source were reviewed in source and by unit test, not on a live cluster.
- The dashboard was not driven in a browser in this round; its logic was checked by Node tests, source review and the API responses it reads.
- Browser checks used headless Chrome on macOS only. Background tab throttling was not measured.
- Log files named in the record are local and are not committed.

## Verdict

PASS

This applies to the exact commit and tree above. It does not authorize a merge, release or deployment.
