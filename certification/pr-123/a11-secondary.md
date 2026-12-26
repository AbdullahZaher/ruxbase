# A11 Secondary certification - PR 123

- Candidate commit: `09b09f3f8ccf861161bb9ea1ce6aa86a722354ce`
- Candidate tree: `7f42cfd0a894285602f13bf5a512418cdd3e701c`
- Merge base: `21b31ca5dcf01adc25dce9e8b06f4550f07872f5`
- Role: secondary, independent. No part in authoring or fixing the candidate. The primary record for this candidate was not read. The round 1 reports on `3a6456df` were read as history.
- Scope: critical (CI workflow, scripts, dependency lock, authorization-related RPC code).

## What was inspected

All 43 changed paths (renames expanded). Source, tests, scripts, workflow, docs and the lockfile were read as diffs, and the main files in full. The 11 `ui/dist` paths are generated and were not read line by line: a clean `npm ci` and build from an export of the candidate gave a directory identical to the committed one.

## Assessment per requirement

1. Starters: met. In real Chrome, for both generated starters against a live server: the newest 20 of 24 private records were shown in order, and a record created elsewhere arrived without a click. A list response held back across sign-out and a second user's sign-in did not show the first user's records in any recorded frame. A create response held back across sign-out restored nothing. An idle revoked session was noticed after 61 seconds, and a revoked session was noticed at once when creating a draft. In both cases the records, email, password and unsent draft were cleared, the page returned to the signed-out state and the guest list loaded. Browser storage stayed empty.
2. Unavailable metrics: met. With the jobs table unreadable, Prometheus omitted the jobs series and kept the real zero of the outbox, and the alerts and the overview named the missing group. With a cancelled context the capacity report returns an error instead of assuming a limit. With the cluster enabled, a failed slot query is named and the retained WAL series is omitted, for the hooks and the replication source. The JSON change is one optional field.
3. PostgreSQL metadata: met. A fingerprint of relations, functions, schemas, constraints, roles and grants was unchanged after 15 metadata and operations reads and two refused calls, and the registry was not created. Guests got 401 and ordinary users 403 on all 15 endpoints. Exposure and calls select the function of the named schema, and the SECURITY DEFINER check inspects that same function. Ambiguous names are refused. A registry row naming a missing schema, and an unreadable registry, both refuse the call. A same-named temporary function was not called in place of the exposed one.
4. CI: met. One existing step runs one more Node test file, the scaffolding test imports the live-list suite, and the existing browser check gains assertions. No check was removed or relaxed.
5. Scope: met. No tag points at the candidate and no release or deployment file changed. The two added lockfile entries match the registry integrity values.

## Round 1 findings

- Form state surviving an identity change (mandatory): resolved, confirmed in the browser for both starters.
- Assumed connection limit in the capacity report: resolved.
- Failed slot query not named with the hooks source: resolved for cluster nodes. A single node has no slot to measure.
- Undocumented refusal of overloaded or wrongly registered functions: resolved in `docs/OPERATIONS.md`.
- Schema names that cannot be quoted: resolved for quotes, backslashes, braces and brackets; see S-3.
- Generated JavaScript types not refreshed: still open, see S-2.

## Tests

| Check | Result |
| --- | --- |
| go vet on core, apis, tests/e2e | pass |
| Focused Go tests in tests/e2e, core and apis (operations, studio, RPC, tables, control plane, realtime, security), PostgreSQL 17.12 | pass |
| The same tests, PostgreSQL 18.7 | pass |
| Own HTTP and catalog probe, PostgreSQL 17 and 18 | pass |
| Own cluster-mode metrics probe, PostgreSQL 17 | pass |
| Node tests: generator, live list, doctor, studio panels (43) | pass |
| Starter lock check, documentation status, contract hashes | pass |
| ui/dist rebuild comparison | identical |
| Own Chrome scenario, React and Next.js | pass |
| Repository script check-starter-browser.mjs, React and Next.js | pass |

Own Go probes were added through `go test -overlay`, so no test file was written into the repository.

## Findings

- S-1, low, not mandatory, open. Compatibility: if a function name exists in several schemas, a call now runs the function of the registered schema; before, the PostgreSQL search path decided. An exposed function with overloads is now refused. This follows the owner requirement and is described in the operations guide, but operators with such functions should check their registry rows when upgrading.
- S-2, info, not mandatory, open. `plugins/jsvm/internal/types/generated/types.d.ts` does not contain the new `unavailable` snapshot field. Only editor hints are affected.
- S-3, info, not mandatory, open. Source review only: a schema name with a non-printable character passes the new name check, but the Go quoting would escape it, so the call would fail with a database error. Such a function has to be created and exposed by an administrator.

No open finding is mandatory.

## Limitations

- Not run: full Go suites, race detector, SDK suite, upgrade rehearsal, the Compose-based starter job, load tests and benchmarks. Mandatory GitHub CI covers the required ones; its state was not checked here.
- The dashboard was not driven in a browser. Its logic was checked by the Node tests, source review and the rebuild.
- Browser runs used headless Chrome on macOS; timer throttling of background tabs was not measured.
- The replication source was tested without a live slot, which is the unavailable case; a healthy slot was not measured.

## Verdict

PASS

The candidate meets the five owner requirements on this exact commit. The open items are low or informational. This is a technical assessment only; merge, release and production decisions stay with the owner.
