# A11 primary certification review, pull request 117

Candidate commit: 5c4f691c55417d28b4cae6b62dfd5e9471fd5739
Candidate tree: 063df604c71a4bafafd11dfaf38c2970ce1794b4
Base: ab1a2568944e40c7b9f6287780848e65b7cc979c

## Scope

Port of PocketBase v0.43.3 with its ledger, golden test list, manifest, dependencies and dashboard bundles; a replay gap for delete events whose stored snapshot cannot be used; scripts/runtime_smoke.py with CI and qualification jobs, including windows-runtime added to the publication gate; and a css-what override for the website. The change is critical (workflows, scripts, module files). 67 paths differ from the base with rename detection off.

The candidate moved twice during the review (bc109108, then b1ba738d, then 5c4f691c). Both later steps change only .github/workflows/release-qualification.yml, which was compared line by line. Go, script, dashboard and website results gathered on the earlier commits therefore apply to the candidate. The review was first requested on bc109108, starting 2026-12-24T05:52:08Z. The request for the candidate was received at 2026-12-24T06:08:55Z, which is the invocation time recorded in the JSON record.

## What was checked

- Ledger: the 77 entries equal the 63 entries of the v0.43.1 ledger, unchanged, plus exactly the 14 commits from upstream v0.43.1 to v0.43.3, compared against upstream objects. The summary counts match. Each new rationale was read against the files the commit touches; the SQLite optimize schedule and upstream-only documentation changes are correctly left out.
- Upstream verification: the alignment gate with upstream verification passed, taking the module proxy attestation and the preserved bundle for v0.43.3.
- Realtime authorization: hidden fields become usable only in a client-supplied subscription filter and only when that client is a superuser, on both the local path and the cluster snapshot path. Collection access rules are evaluated as before, request information is per client, and tenant scoping is not touched. A new two-node test covers superuser and guest subscribers, including deletes.
- Delete replay gap: the gap is now recorded whenever the stored snapshot is absent or cannot be loaded, including on the node that prepared messages. The effect is more conservative: affected subscribers resynchronize on resume. A failed load returns no delivery from the snapshot.
- GetUnsavedFiles returns an empty slice; no caller relies on a nil result.
- Gates: the publication gate adds windows-runtime and removes nothing. Test changes follow the new manifest state and do not drop assertions about publication.
- Workflows and secrets: workflow permission stays contents read, checkouts do not persist credentials, database passwords are disposable CI literals, and the published archives are checked with gh release verify-asset before use.
- Runtime jobs: the qualification run for the candidate passed supply-chain and windows-runtime (seed, restart, upgrade from the published release, restore and import on a Windows host). The Linux recovery smoke stages passed.
- Removed and renamed-away paths (16): the licence and patent files of the five golang.org/x modules are replaced by those of the new versions, identical in text to the old ones and to the module sources. The five replaced dashboard bundles differ from their successors only in file hashes and the version label, and nothing in the built dashboard refers to an old name. The new golden test list keeps every entry of the removed one and adds one.
- Release notes: no database migration is added since v0.43.1, confirmed by diff.
- Dashboard bundles rebuild identically from source. The website builds with the override and the production dependency audit reports no vulnerability. Module checksums verify and the third-party licence files match the collector output.

## Tests

- Go tests for apis and core selected for realtime, tenant, row-level security and file fields: passed on PostgreSQL 17 and PostgreSQL 18.
- Script unit tests: 433 run, 3 failures, all in the dedicated-host runner tests because macOS has no timeout command; the same three fail at the base.
- govulncheck with the Go 1.27.5 toolchain that CI pins: no vulnerabilities found.
- version_alignment_gate.py --verify-upstream: passed.
- Dashboard build and website build: passed.

## Findings

- A11P-117-01 (medium, mandatory, resolved). At bc109108 the qualification uploaded no Windows archive because the build directory is hidden, so windows-runtime was skipped; at b1ba738d the job then failed because the runner shell has no unzip. Both are corrected at the candidate, where both jobs succeeded.
- A11P-117-02 (info, open). The token in the step environment is inherited by the downloaded previous release, the built upstream binary and the candidate binaries that the smoke script starts. It is read only on a public repository. Limiting it to the download commands would be tidier.
- A11P-117-03 (info, open). The supply-chain evidence artifact lists checksums.txt from the hidden build directory and the upload silently leaves it out. This predates the change.
- A11P-117-04 (info, open). In the candidate qualification run, recovery on PostgreSQL 17 failed while uploading its result file (connection reset) after all smoke stages passed. Publication requires every job to succeed, so the run or the job has to be repeated. An earlier CI build also failed once on a timeout from the retired upstream host and passed on the candidate.
- A11P-117-05 (info, open). The manifest already records v0.43.3 as certified, merged and qualified before those steps happened, which follows the earlier practice but blurs states the project instructions keep apart. The ledger also names the commit it was authored on rather than the final base.
- A11P-117-06 (info, open). The three dedicated-host runner tests are not portable to macOS.

## Limitations

- The full test suite and PocketBase parity run were not repeated locally. When these records were written the CI test jobs on PostgreSQL 17 and 18, including their binary smoke step, and the qualification stability jobs had not finished. A merge and a publication still depend on their success.
- The smoke script was not run on the review machine, which lacks the PostgreSQL client tools; its evidence is the CI and qualification logs.
- Generated dashboard types and bundles were checked by rebuild or by reading the shape of the change, not line by line.
- No release asset was downloaded by the reviewer and no workflow was dispatched.

## Verdict

PASS

The port is complete and accurately recorded, the realtime changes keep authorization and tenant isolation, and no gate is weakened. The open items are informational. This review does not authorize publication or deployment.
