# A11 secondary review of pull request 117

Candidate commit: 5c4f691c55417d28b4cae6b62dfd5e9471fd5739
Candidate tree: 063df604c71a4bafafd11dfaf38c2970ce1794b4
Base: ab1a2568944e40c7b9f6287780848e65b7cc979c

Independent, read-only review. Probes ran in a temporary copy against disposable PostgreSQL 17 and 18 databases. The review started on bc1091081ebb93a272c46f1d00834488b0380429 and moved with the candidate to b1ba738d67a22b0e2bb6bb2ff5917ab1c03a1ae3 and then to the commit above. The two later commits change only .github/workflows/release-qualification.yml, so local test results from bc109108 apply to the same code.

## Scope

Port of PocketBase v0.43.2 and v0.43.3, a realtime replay gap fix, the runtime smoke, upgrade and import script with its CI jobs, the windows-runtime qualification job and its place in the publication gate, the css-what override, dependency updates, ledger, manifest and documentation.

## Verification

- Upstream comparison: diffed the v0.43.1 and v0.43.3 modules obtained through the Go checksum database. The source changes are the superuser hidden field realtime filter, GetUnsavedFiles returning a list, an SQLite optimize cron (Ruxbase has no such job) and file handling work already present in the published v0.43.1. The first two are ported; nothing applicable is missing.
- Hidden field filter: hidden fields are allowed only when the subscriber is a superuser, on both the live path and the deleted snapshot path. Guests stay refused. The guest access memo never covers authenticated clients.
- Replay gap: before the change the delete branch always had a delete key, so an unusable snapshot returned without recording a gap. The fix records it before that return. It can only add a resynchronization, never remove one. Both new tests fail with the four source files restored to the base.
- Golden list: an own run of the upstream v0.43.3 tests on SQLite reproduces 5140 of 5142 entries with the parity tool; the other two are upstream file watcher tests that failed on this host.
- Runtime script: ran seed, upgrade from a v0.43.1 build, dump and restore, and import on PostgreSQL 17 and 18, with a PocketBase v0.43.3 source and with the repository test data. All passed. Failures raise and return a non zero exit.
- Publication gate: every qualification job must succeed, so a skipped or failed windows-runtime job blocks publication. The job name matches. Downloads of the previous release are checked with gh release verify-asset.
- Dependencies: go mod verify and go mod tidy diff are clean, license folders are exact renames matching the new versions.
- Removed paths: all 16 are replaced by a renamed file. The ten license and patent files are byte identical under the new version folders. The golden list differs in its two header lines and one added test. The five dashboard chunks differ only in the version label and in the hashed chunk names they import, and index.html points at the new entry chunk. Old names remain only in earlier certification records.

## Tests

apis Realtime tests and core Record and FileField tests passed on PostgreSQL 17 and 18. Script unit tests: 433 run, three failures identical on the base (the host has no timeout command); one connection reset error on one run passed on rerun, in a file this change does not touch. Version alignment gate passed. govulncheck was not run because it could not load packages on this host.

CI on the candidate: windows-runtime, supply-chain, race, both performance jobs and recovery (18) succeeded in Release Qualification run 51523834024. recovery (17) passed its tests and its upgrade, restore and import step, then failed to upload its artifact with a connection reset.

## Findings

1. Resolved, medium, mandatory. On b1ba738d the windows-runtime job stopped because Git Bash on the runner has no unzip, which would have blocked every publication. The candidate extracts with python -m zipfile and the job then passed end to end.
2. Open, low, not mandatory, present before this change. The supply-chain artifact lists .builds/checksums.txt. The candidate's own comment states that upload-artifact skips the hidden .builds folder, so that file is probably absent from the artifact. I did not download the artifact to confirm it.
3. Open, information. The runtime script does not check the server exit status after the interrupt, so a failure during shutdown would pass.
4. Open, information. windows-runtime tests the archive built by the qualification run, not the bytes the release workflow publishes later, and its database has no pgvector.
5. Open, information. The local test failures listed above come from the host.
6. Open, information. recovery (17) needs a green run on the release commit; the gate will require it.

## Limitations

The stability jobs and the CI test (17), test (18) and release-snapshot checks were still running when this was written. The certification check fails until evidence is committed, as expected. The dashboard bundles, the generated JavaScript types and the website lock file were reviewed as diffs and not rebuilt. The embedded database smoke path was not run locally; the Windows job ran it. The rest of the CI and ledger history outside the fourteen new commits was not audited.

## Verdict

PASS

The port is complete, the realtime changes hold up under probing, and the one blocking defect found during review is fixed and was observed working. The open findings are low or informational. Merge still depends on the required checks succeeding.
