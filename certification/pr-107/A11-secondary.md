# A11 secondary certification: pull request 107 (release preparation for v0.43.1)

- Commit: `1613195ede317b7366db52f601fca89ed47d31ff`
- Tree: `4783c9ecc8281d21abd84217c3139ade79953480`
- Base (main): `88d92d9d6ca34e3bd87973165821e807eb8b1230`
- Role: secondary, independent of the implementation and of the primary review. Read-only.
- Emphasis: what a first public user receives.

## Scope

All changed files: changelog, notice, two added license texts, release notes, the license collector and its test,
two version tests, the rebuilt dashboard bundles and the upstream state manifest.

## Round 2 delta

This candidate differs from the first reviewed one, `58107a8acd2f5bb2a8e5f5bc6801b3b3679fc1a1`, only in
`docs/releases/v0.43.1.md`. The new statements were checked:

- Backup client tools, version rule and the two environment variables match the code.
- The missing operating system signature statement matches the release configuration, and it points to the
  verification section below it.
- The replay limit of 100 events per client across its subscriptions matches the replay query and the realtime guide.
- The realtime guide linked for the replication source limits contains a limitations section.
- The statement that `v1.0.0` and `v1.1.0` have no tags or releases matches the repository as queried in round 1.

The version alignment check with official upstream verification and its eight tests pass on this candidate.

## Tests

Executed independently on a private clone with Go 1.27.5. Items 1 to 5, 7 and 8 ran on the first candidate and
carry over, because the only changed file is not an archive member and no code, script or workflow changed. The
binaries of this candidate embed a different revision and were not rebuilt. Item 6 was repeated for alignment.

1. Release build: all 9 server and 6 importer targets built with the release flags (`CGO_ENABLED=0`, `-trimpath`,
   `-s -w`). The binaries embed the exact candidate revision, unmodified, and `golang.org/x/net` v0.64.0.
   The server does not link SQLite.
2. Archives: the 15 archives were assembled from the file lists of `.goreleaser.yaml` (goreleaser itself was not
   available). Every listed notice file exists. All 52 linked modules have license texts, with no stale entry.
   Running the license collector again leaves the tree unchanged, including the two added regexp2 texts.
3. Private data: binaries and archive members were scanned for home directory paths, maintainer identifiers,
   working folder names, access tokens, private keys, the test database password and private network addresses.
   The only hit is the standard shared address range constant `100.64.0.0`.
4. Dashboard: after normalising chunk names and the version label, the main bundle equals the base bundle. The
   other bundles differ only in the import name. It was not rebuilt from source.
5. Fresh install from the extracted macOS arm64 archive against new empty databases on PostgreSQL 17 and 18 with a
   non-superuser role that may create databases and roles: start, health, superuser creation and sign-in, dashboard
   showing v0.43.1, collection and records, API rule filtering, anonymous write rejected, a rule change taking
   effect, and restart all worked. Backup creation returned 400 (finding N1). The test databases were dropped.
6. Version alignment with verification against the official upstream passed; `go mod tidy -diff` is empty, so the
   release hook leaves the tree clean. The ten release, license, version and certification script test files passed.
7. Publication path, by reading the workflow and gate and querying repository settings: immutable releases are
   enabled; the certification App variables exist; main requires the certification status from that App with the
   up-to-date rule; the release environment is limited to main; the repository has no release and no tag, so
   `v0.43.1` cannot collide. The remaining steps (merge, post-merge CI, qualification run, the two records, the
   settings token, the signed tag and dispatch) are owner or post-merge steps.
8. Public instructions: the linked repository pages, advisory and quickstart page are reachable or present at this
   commit. The signing identity in the security policy matches the release workflow path. The module path in the
   install command matches `go.mod`, and the old owner address redirects to the repository.

## Findings

- **N1 (low, resolved).** Binary installs need `pg_dump` and `pg_restore` for backups. The release notes now say
  so. The operations guide still does not, which is acceptable for this release.
- **N2 (info, open).** The `release` environment held no secret when queried, so the settings token required by the
  publication preflight was not yet set. The preflight fails closed without it. Owner step.
- **N3 (info, resolved).** The notes now state that the macOS and Windows binaries have no operating system code
  signature or notarization.
- **N4 (info, open).** The notes now describe `v1.0.0` and `v1.1.0` correctly. The security policy still calls them
  tags, although the public repository has none. Harmless.

No critical, high or medium finding.

## Limitations

- goreleaser, syft and cosign were not run: archive names and contents are a reproduction of the configuration,
  and SBOM generation, signing and `cosign verify-blob` were not exercised. CI runs the goreleaser snapshot.
- Only the macOS arm64 binary was executed; the others were built and inspected. The importer was only asked for
  its version.
- The Docker Compose quickstart and the `go get` command were not run (the tag does not exist yet).
- A database role without the right to create roles was not tried. Backup with the client tools installed and
  restore were not tried.
- No full test suite, lint or load run. CI results for this candidate were not checked.

## Verdict

PASS

The candidate is safe to merge. The open items are informational notes only.
