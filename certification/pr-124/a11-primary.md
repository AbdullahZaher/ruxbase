# A11 primary certification report, PR 124

- Candidate commit: 9d5691b0de60d975b3d4e8ae1f30a5e703c6c7b1
- Candidate tree: 9eecdc0aee26a4f07eba8d8d883a4a16a902d658
- Merge base: a149da1f550b5a61cdbd60fde5887721bb4fa40b
- Role: primary, read-only. A11 did not author or fix any part of the candidate.

## Scope and inspection

This review replaces the A11 primary review of 5e06e1ef988e47f2e0c6edbb559ddcebcb31b832. The one later commit changes
docs/OPERATIONS.md, the blob hash of that file in docs/contracts/reference.json, and
tests/e2e/sql_rpc_upgrade_query_test.go. That delta was read in full and what it affects was
run again. Results marked as carried come from the earlier commit; none of their inputs changed.
The live probe reused the server binary built there, because no non-test Go file or ui/dist
file changed. The final candidate was also compiled.

All 35 changed paths were covered. Source, tests, scripts and documentation were read in
full as diffs, with core/sql_rpc.go, apis/sql_rpc.go, apis/installer.go, the relevant part of
apis/serve.go and the React starter read around them. The generated ui/dist assets were not
read line by line. They were verified by a clean npm ci and build of the exported candidate,
which gave a byte-identical ui/dist directory. Deleted assets were checked only as deletions.

## Assessment by requirement

1. RPC upgrade guidance. The documented query was extracted from docs/OPERATIONS.md and run
   inside a READ ONLY transaction on PostgreSQL 17 and 18. It classified missing, wrong schema,
   overloaded, procedure, aggregate and same-name cases correctly, and its blocking statuses agree with
   the resolution code. The response table matched the live server (404 on call, 400 or 404 on
   detail, 400 on expose). Renaming an overload, exposing again with the right schema and
   unexposing worked as written. Unexposing before the rename prevents the stored access rule
   from applying to the other overload, as the guide now states. No migration is added or changed.
2. Starters. Application code is unchanged; only coverage and one README sentence change.
   The browser check now covers a dropped connection, a missed change, a second identity and
   a revoked session, and no earlier assertion was removed. It passed for both frameworks. With
   the reload on reconnect removed it was rejected, so the new check has real detection power.
   Resync, coalescing, late responses, bounded retries and recovery are covered by unit tests.
3. Database objects. The dialog sent only GET requests to three existing endpoints. Guests
   got 401, ordinary users 403 and superusers 200 on all four metadata URLs tested. Overloads
   are shown and copied with input types. A table name with HTML in it was rendered as text.
   RefSchema and extension are additive fields. Function ordering is now stable.
4. Getting started. With --http=0.0.0.0 the server printed a 127.0.0.1 link. The change
   affects only the printed and launched URL, not the listener, token, lifetime or when it is
   issued. The link created the first superuser, its token then got 401, and a restart with a
   superuser printed no link. Specific addresses are left unchanged.
5. Scope. No workflow, governance, certification, migration, release or dependency file
   changed. A pattern scan for private paths and common credential formats found nothing.

## Tests

- pass: Final candidate: go test ./tests/e2e -run 'RPC|MetadataBrowser' (PostgreSQL 17 and 18, 11 top-level tests each)
- pass: Final candidate: gofmt -l, go vet and golangci-lint of ./tests/e2e, scripts/check-sql-patterns.sh, go build ./examples/base, git diff --check, scripts/check-documentation-status.mjs
- pass: Final candidate: own live probe of the revised query in a READ ONLY transaction, aggregate call, rename-only and documented unexpose-first order (PostgreSQL 17 and 18)
- pass: Carried from 5e06e1ef, inputs unchanged: go test ./apis -run 'ServerAddr|Install|SQLRPC|RPC|Table|Serve' (PostgreSQL 17 and 18, 6 top-level tests each)
- pass: Carried from 5e06e1ef, inputs unchanged: go vet -structtag=false ./apis ./core; gofmt -l; golangci-lint on the same packages
- pass: Carried from 5e06e1ef, inputs unchanged: node --test create-ruxbase-app, ruxbase-doctor, studio-panels and starter-live-list suites
- pass: Carried from 5e06e1ef, inputs unchanged: node scripts/check-starter-locks.mjs
- pass: Carried from 5e06e1ef, inputs unchanged: npm ci and npm run build in a clean export, then diff -r of ui/dist against the candidate (identical)
- pass: Carried from 5e06e1ef, inputs unchanged: Own live probe of the built server on PostgreSQL 17 and 18: setup link, endpoint authorization, doctor
- pass: Carried from 5e06e1ef, inputs unchanged: scripts/check-starter-browser.mjs against generated React (Vite dev) and Next.js (next start) apps in Chromium, PostgreSQL 17
- pass: Carried from 5e06e1ef, inputs unchanged: Mutation: reload on reconnect removed from the generated React app; the browser check rejected it at 'reload after reconnect'
- pass: Carried from 5e06e1ef, inputs unchanged: Own Chromium probe of the database objects dialog on PostgreSQL 18

The Node total of 80 includes the live-list tests twice, because the scaffolding suite imports
that file and it was also named directly.

## Findings

- A11P-1 (low, not mandatory, resolved): At commit 5e06e1ef the upgrade guide said that an exposed aggregate cannot be called, although it can. The query now reports it as ok, and the live call returned 200 on PostgreSQL 17 and 18.
- A11P-2 (medium, not mandatory, resolved): At commit 5e06e1ef the overload fix did not say that renaming one overload makes the remaining one callable under the stored access rule, possibly one written for the other overload. The first A11 primary review did not report this. Reproduced on PostgreSQL 17 and 18: with a stored public rule, a guest could call the remaining overload after the rename. This is server behaviour, not changed by this PR. The guide now warns about it and says to unexpose first; that order was tested and the old rule did not come back.

No open finding.

## Limitations

- Full Go suites, race detection, the Docker Compose stack and its overlays, the Next.js
  session script and platform builds were not run here; they are left to mandatory CI.
- Starter browser runs used PostgreSQL 17 only; the dialog probe used PostgreSQL 18 only.
- Paging of long lists was checked by unit test, not in the browser: "Show more" did not appear
  with the data used. HTTPS with a wildcard address was assessed by reading only.
- The Compose quickstart commands were read against compose.yaml and not executed.
- The window function status was checked by reading only.
- An early probe run stopped on a stale migration file in a reused scratch directory. That
  was an environment fault; the probe was repeated from a fresh directory.

## Verdict

PASS

The exact candidate meets the stated requirements and has no open finding.
