# A11 secondary certification report - PR 125

Candidate commit f2eb10cb1b356b1fb425f854da2a9b82f70cf507, tree 9fb99ce975a0ac9bcb7327781c3a7545370d286f, merge base 0c07d3389c20a7e827f4407b1541710fb8cced54. Independent, read-only assessment; the primary record was not read. Scope: the seven changed files, classed critical because an authentication test path is touched. No production authentication or realtime source changes; the only production change is core/sql_rpc.go.

## Assessment

SSE recovery. The failed CI log shows both first connections with one control frame, no live frame, an empty cursor, and the same journal position at bind and at close. Without a cursor the server has no anchor to reject, so not asking for a resynchronization is the documented behaviour, not a product defect. I reproduced the same failure text on the base version of the test by delaying the first write by 2.5 s. The new helper acts on the request that carries Last-Event-ID, before the server handles it, checks that the cursor names a retained row, removes the journal and then writes once per user. That removes the poll race; the fixed durations left are the campaign schedule, and the check that at least one resynchronization was required is unchanged.

OAuth2. The mock is chosen by the client id stored in the collection of each scenario, so the request still passes through provider lookup, InitProvider, SetContext, SetRedirectURL and the unchanged handler. Apple uses the same dispatcher around the real provider, and the handler decides the Apple name step by provider name, not by type. No write to auth.Providers remains after init.

RPC listing. The registry name is a primary key, so the left join adds no rows. Exposure and access rule now come from one statement, and a failed read is returned. Without the registry the column is false. The route keeps its superuser middleware and its second check. Execution does not use the listing.

## Tests

All ran on disposable databases and on copies outside the repository.

- SSE formal recovery and authorization-change tests: passed on PostgreSQL 17, and on PostgreSQL 18 with the race detector.
- Server changed to never send the replay_unavailable resynchronization: all five recovery subtests failed, as they should.
- Server changed to send only the first such resynchronization in the process: the first case passed, the next failed.
- Replay changed to lose the first event of each window: the signed replay and restart continuity tests failed; the recovery tests did not notice.
- Live delivery changed to lose every seventh event: the delivery reconciliation, signed replay, restart and recovery diagnostic tests failed; the recovery test did not notice, and neither did its base version.
- OAuth2, auth methods, external auth and collection tests: passed with the race detector on PostgreSQL 17; the OAuth2, auth method and external auth tests passed on PostgreSQL 18.
- Dispatcher changed to ignore mocks: all 21 scenarios that register a mock failed, including both Apple name cases; the other 8 do not reach a provider. No mock scenario passes vacuously.
- RPC tests: passed on PostgreSQL 17 and 18. The new listing test failed with the base source.
- DateTime Value and Scan tests: passed 500 times. gofmt, vet of the affected packages and the SQL pattern check: clean.
- JS types regenerated and compared, ignoring order and random names: see S-2.

## Findings

- S-1 (info, open, not mandatory): the formal recovery test proves that a resynchronization is required and its baseline verified. It does not prove that no event is lost. The base test had the same limit and other tests in the package cover loss.
- S-2 (low, open, not mandatory): types.d.ts is not the full generator output. A regeneration also adds the exported function markModifiedRealtimeCaptures and several unexported declarations that predate this change. The added lines themselves are correct.
- S-3 (info, open, not mandatory): HasTable reports a failed catalog query as "no table", so a failure at that exact step would still list functions as not exposed. It predates this change and calls stay denied in that case.
- S-4 (info, open, not mandatory): the CI job dev (ubuntu-latest) failed on this candidate because the embedded PostgreSQL download returned HTTP 429. It is unrelated to the diff and needs a rerun.

## Limitations

- The original OAuth2 map race was not reproduced; the CI log shows a concurrent map read and map write, and the cause was confirmed by reading the code.
- Full suites, the SDK suite, lint and load tests were not run locally. CI test (17) passed on the candidate; CI test (18) was green when this report was written.
- The authorization-change recovery tests keep a fixed 12 s campaign.

## Verdict

PASS

The change is correct for the reviewed scope, and the recovery tests detect a server that stops requiring the resynchronization.
