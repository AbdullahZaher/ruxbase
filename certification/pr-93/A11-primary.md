# A11 Primary certification report — PR #93 PocketBase v0.43.1 synchronization (v13 candidate)

Candidate commit: 559f68893aa66e9c60b6f9947576584f228cb12e
Candidate tree: 531302ba3de7f14f7c1b2c3da734f635e05287f5
Base: 45184bc3ee5eb05ea30e58bac8374c1bd958febf
Chain: 172f8d37ba3c68a4ce5c774266dbac35c6ca78cd (superseded, never certified) -> 714d09d1b0df825bd294505e5f58c543c35c0d6f (prior negative record, preserved locally) -> a9c6022d302755983c005153652a9331aec17f5f (prior negative record, preserved locally) -> 3accdd3a94f99b0e57be52b8cc77c38750fbdb04 (prior positive record superseded by secondary governance finding) -> 5cb5a2c6694e94baa10162cf02c922cd86482d8b (prior positive record superseded by secondary findings F6/F7) -> 8cf14a0b9c96e80dbab53a2062f28dc86db80836 (prior negative record on F8, preserved locally) -> 70a14fc26b381b8f203d92df71dc3f112ecf3b79 (prior positive record superseded by secondary findings F9/F10) -> 559f68893aa66e9c60b6f9947576584f228cb12e (this audit). Only the last is assessed here.

## Identity and delta

Detached worktree /private/tmp/a11-sync-primary-v13 at HEAD 559f68893aa66e9c60b6f9947576584f228cb12e, tree 531302ba3de7f14f7c1b2c3da734f635e05287f5, clean throughout. Delta vs 70a14fc2 verified directly: exactly 2 files — .goreleaser.yaml (two importer-archive notice paths v1.62.0 -> v1.64.0) and tests/golden/rls-fixtures.sql (exactly one changed line, line 110, demo5 view-policy function body). Changed vs base computed from git diff: 162 files; inspected_files lists all 162. Neither changed file is in the reference evidence set, and pins recompute 57/57 on this tree. Ledger/range re-verified: 63 unique SHAs, summary exact, upstream range set+order equal, last-14 files match 14/14.

## Findings

Disposition of prior findings F1-F8: all remain resolved and re-verified on this tree (OAuth goldens, Docker embed, routes 61/58, retrieval fixture, Python governance fixtures + comment sweep, sqlite v1.64.0 notices present byte-identical to module cache with v1.62.0 retained for the registry, hyphen collision parity — code unchanged since 8cf14a0b except the fixture below).

Secondary F9 (goreleaser importer notices still pointed at v1.62.0 while the importer links modernc.org/sqlite v1.64.0 — deterministic release-snapshot failure): resolved. I verified .goreleaser.yaml now lists THIRD-PARTY-LICENSES/modernc-sqlite/v1.64.0/LICENSE and LICENSE-3RD-PARTY.md (zero remaining v1.62.0 references in the file), both paths exist in the repo and are byte-identical to module cache v1.64.0, and they match the ci.yml snapshot derivation (importer_version taken from the built importer binary's embedded dep list resolves to v1.64.0, notices bundled into importer archives and cmp-checked against those repo paths). Retention of the v1.62.0 directory in the repo does not break snapshot expectations: goreleaser archives include only explicitly listed files, and the snapshot check compares only the listed v1.64.0 paths (plus remixicon/tinymce for server archives), so the retained historical directory is simply unbundled registry evidence, exactly as F8 requires it to remain present.

Secondary F10 (RLS golden fixture still hyphenating demo5 view-policy aliases with underscores, failing TestRLSCompileFixtures after the F7 delimiter change): resolved. The fixture diff vs 70a14fc2 is exactly one line; mechanical proof: replacing hyphens with underscores in the new line reproduces the predecessor line byte-for-byte, and line counts and all other lines are unchanged — alias identifiers only, no policy-logic, join-order, or condition change. PG17 strict TestRLSCompileFixtures passes on this tree.

No open mandatory, high, or critical findings remain.

Hosted classification on exact head 559f6889 at report cutoff: only the agent-certification/gate jobs are red (expected pre-evidence state), 19 checks pass, and build/test/release-snapshot jobs were pending — notably the release-snapshot job that F9 affected is among the pending, so this certification rests on the locally verified derivation agreement above (goreleaser paths exist and match the version ci.yml derives from the importer binary, whose embedded dep version I verified via go.mod/importer build in the version-gate step below) rather than on a completed hosted snapshot run.

## Limitations

Backup integration tests not run locally (pg_dump >= 17 absent on this host; only Homebrew PostgreSQL 15.13), recorded not_run in the JSON record. Full Go ./... suite, PG18 strict, SDK and parity runner not executed; focused PG17 battery, Python discover base-comparison in scratch copies (identical method both sides), Docker build, route node check, and scratch website build/retrieval were executed. The goreleaser snapshot itself was not run locally (no goreleaser/docker release pipeline executed end-to-end); F9 verification is by path-existence, byte-equality to the module cache, and derivation agreement between .goreleaser.yaml and ci.yml. Hosted build/test/release-snapshot jobs pending at cutoff as noted in Findings.

## Tests

- Identity: HEAD/tree/clean in /private/tmp/a11-sync-primary-v13; 2-file delta vs 70a14fc2; 162 files vs base from git diff — pass
- F9: .goreleaser.yaml v1.64.0 notice paths exist and are byte-identical to module cache; zero v1.62.0 refs in goreleaser config; ci.yml derivation inspected (v1.62.0 dir retained unbundled, snapshot expects only listed v1.64.0 paths) — pass
- F10: fixture diff is one line; hyphen-to-underscore normalization reproduces predecessor byte-for-byte; PG17 strict TestRLSCompileFixtures — pass
- go build ./...; go vet -structtag=false ./...; gofmt -l changed Go files — pass
- go test -race -count=1 ./tools/cron/... — pass
- PG17 strict core drain/resolver(incl. joins_collision_check)/expand/ValidateValue/tenant-scope subsets — pass
- PG17 strict apis subset incl. OAuth2 redirect, -json + recovered-panic checker — pass (97 pass actions, 0 fail)
- Python discover scratch comparison vs base — pass (347 tests, failure set identical to base pre-existing environment set, zero new failures)
- node buildCoverage (61/58/0); docker build --target build — pass
- Scratch website build + retrieval on this tree — pass (28/30, zero critical failures)
- version_alignment_gate --verify-upstream with locally built binaries — pass (v0.43.1-dev, upstream_verified true); pins 57/57; ledger 63/range/last-14 — pass
- Backup tests — not_run (pg_dump >= 17 absent locally; reason in JSON)

## Verdict
PASS
Candidate 559f68893aa66e9c60b6f9947576584f228cb12e (tree 531302ba3de7f14f7c1b2c3da734f635e05287f5) is certified by this primary record on the evidence above. Findings F1 through F10 are all resolved and dispositioned in the Findings section; no open mandatory, high, or critical findings remain. This certification covers the frozen candidate only and grants no merge, deployment, or production authorization; qualification remains NO-GO pending separate human gates and completion of the pending hosted jobs. The accompanying schema-1 JSON record (pr 93, primary, critical scope, evidence pointing at this report) validates against scripts/agent_certification_gate.py validate_record.
