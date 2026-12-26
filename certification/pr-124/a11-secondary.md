# A11 secondary certification: PR 124

- Candidate commit: 9d5691b0de60d975b3d4e8ae1f30a5e703c6c7b1
- Candidate tree: 9eecdc0aee26a4f07eba8d8d883a4a16a902d658
- Merge base: a149da1f550b5a61cdbd60fde5887721bb4fa40b
- Role: secondary, read-only, did not author or fix any part of the candidate. The primary record was not read.
- Session identifier d866a471-bbe0-4d16-b517-f759fa320dca was generated with uuidgen for this record; it is not issued by the platform.

## Scope and inspection

All 35 changed files are in scope, and the scope is critical because scripts/ changes. The full diff was
inspected at 5e06e1ef988e47f2e0c6edbb559ddcebcb31b832. That commit is the direct parent of this candidate, and the
delta of three files was then read in full: docs/OPERATIONS.md, its blob hash in docs/contracts/reference.json (which
matches), and tests/e2e/sql_rpc_upgrade_query_test.go. No product code, script or ui file changed in the delta.
The ui/dist files were verified by an identical rebuild, not line by line.

- The diagnostic is still a single SELECT over the registry and system catalogs.
- Accepting aggregates agrees with the server, which runs an exposed ordinary aggregate.
- The overload advice is safe in the order given. After unexpose and rename, a guest call was refused; after exposing
  without a rule, only a superuser could call the function.

## Tests

Run on this candidate:

- pass: go vet ./tests/e2e
- pass: go test -count=1 -run 'SQLRPC|RPC|MetadataBrowser' ./apis ./tests/e2e on PostgreSQL 17 (no apis test matched)
- pass: same focused go test on PostgreSQL 18 (no apis test matched)
- pass: own Go probe outside the repository, PostgreSQL 17 and 18: documented query and ExecuteRPC for an aggregate, ordered-set aggregate, window function, procedure and overloads, then the documented unexpose, rename and expose sequence
- pass: node scripts/check-documentation-status.mjs

Carried from 5e06e1ef988e47f2e0c6edbb559ddcebcb31b832, inputs unchanged:

- focused Go tests of apis and tests/e2e on PostgreSQL 17 and 18, and 80 Node tests
- clean ui build identical to the committed ui/dist
- starter browser check, three runs for each generated starter, and three mutations of the React starter that it rejected
- HTTP probes of the metadata routes (401 for a guest, 403 for an ordinary user) and a Chrome probe with HTML in object names

Not run:

- full Go suites and race detector. Left to CI; its jobs for this commit had not all finished when this record was written.
- browser, Node and ui build checks on this exact commit. Their inputs are unchanged since 5e06e1ef988e47f2e0c6edbb559ddcebcb31b832; the earlier results are carried, not repeated.
- Docker Compose walkthrough of the getting-started text. Not run locally.

## Findings

- S-1 (low, not mandatory, resolved): The upgrade guide called aggregates uncallable. The query now accepts them and the text names only procedures and window functions. Confirmed with an ordinary aggregate, a procedure and a window function on both PostgreSQL versions.
- S-2 (low, not mandatory, resolved): The overload fix did not mention that the function keeping the name reuses the stored access rule. The guide now says so and tells the operator to unexpose first and expose with a reviewed rule. The sequence was executed and kept the name closed to guests throughout.
- S-3 (info, not mandatory, open): A wildcard bind address is printed as 127.0.0.1, so the start banner no longer hints that the server listens on all interfaces. The listener is unchanged.
- S-4 (info, not mandatory, open): The reconnect browser check assumes no unrelated list reload in a 1.5 second window. The only such source is the 60 second session check. No flake was seen in six runs.
- S-5 (info, not mandatory, open): An ordered-set aggregate is reported as ok although a call fails because it needs WITHIN GROUP. This kind was never callable through RPC, so it is not an upgrade effect, and the call fails closed.

## Limitations

- Carried evidence was produced by this reviewer in this same review conversation on 5e06e1ef988e47f2e0c6edbb559ddcebcb31b832, whose tree differs from this candidate only in docs/OPERATIONS.md, docs/contracts/reference.json and tests/e2e/sql_rpc_upgrade_query_test.go.
- agent.session_id was generated with uuidgen for this record, as instructed by the coordinating session. It is not a platform-issued session identifier.
- The delta answers findings this reviewer raised. The reviewer suggested the direction of the wording but did not write the change.
- ui/dist was verified by an identical rebuild, not read line by line.
- The diagnostic was probed with synthetic registries, not with a database upgraded from a published version.
- This is an agent assessment, not a human review.

## Verdict

PASS

Both earlier low findings are resolved and only informational notes stay open. This assessment does not
authorize a merge, release or deployment.
