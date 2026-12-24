# ADR: Bounded release qualification replaces the 168-hour staging soak

- **Status:** Accepted
- **Date:** 2026-12-23
- **Decided by:** repository owner (written directive)
- **Supersedes:** the mandatory 168-hour staging soak of `W11-05`, wherever an earlier
  document makes it a condition of publication or of a production decision.

## Context

Earlier plans required 168 continuous hours of staging soak before publication.
The owner directive states that this requirement had already been cancelled in
favour of bounded functional tests, short stability checks and benchmarks. That
earlier decision was not recorded in the repository; this record is the
authoritative statement of the policy.

No 168-hour soak has been completed. It is not marked as passed, and earlier
results, including failures, stay as recorded.

## Decision

Publication requires, for the exact release commit:

| Area | Evidence |
| --- | --- |
| Functional correctness: build, vet, lint, PostgreSQL 17 and 18 suites, strict RLS, authorization, tenant isolation, SDK, dashboard | post-merge `ci.yml` run |
| Race detector on realtime and cluster code | `release-qualification.yml`: `race` |
| Interruption, reconnection, delivery, migration, upgrade, backup and restore | `recovery (17)`, `recovery (18)` |
| Twelve minute two node stability run: reads, writes, deletes, denied requests, realtime resumes; no crash, stall, unauthorized or cross tenant result, lost event or unbounded growth | `stability (17)`, `stability (18)` |
| One bounded Quick and one bounded Standard benchmark with no errors or missing events | `performance (quick)`, `performance (standard)` |
| Secret scan, dependency audit, archive and binary inspection, checksums, SBOMs, installation smoke test | `supply-chain` |
| Windows release archive: embedded database, upgrade from the published release, dump/restore and SQLite import | `windows-runtime` |

`scripts/release_publication_gate.py` reads the qualification run from GitHub. It
requires the latest run for the exact commit to have passed every job, and the
owner's publication authorization to name that run and to be recorded after it.
A free-text evidence reference is not accepted. Signatures and provenance are
created and verified by `release.yaml` during publication.

The benchmarks are the bounded workloads of `bench/run.sh` on a shared CI
runner. They detect failures and gross regressions. They are not comparable with
other hosts or platforms and support no performance claim.

A run qualifies only on its first attempt; after a failure a new run is
dispatched.

The limits of this evidence:

- The secret scan covers the commits after `d3698dee`, the base of the earlier
  repository audit, not the whole history.
- Checksums, SBOMs, archive inspection and the installation smoke test apply to a
  snapshot build of the commit, not to the published files. The smoke test runs
  the linux amd64 binary only. Signatures are checked at publication.
- License files are checked by `ci.yml` (archive contents and linked Go
  modules). There is no license compatibility review.
- The dashboard is built and audited; there is no UI interaction test here.
- The benchmarks take minutes, well inside the 30 to 45 minutes allowed.

Independent agent certification and the owner's publication authorization are
unchanged.

## Consequences

- A publication is an early public release for development, testing and
  evaluation. It does not certify production readiness, long-duration stability
  or a soak. Production remains **NO-GO** until separately authorized.
- A longer soak remains available as an optional engineering diagnostic
  (`bench/soak/`). It is not a publication condition.
- `bench/soak/README.md` and `bench/stress/README.md` still describe the soak as
  mandatory. Those statements are superseded by this record; they are left as
  written because a change under `bench/` starts a load measurement.

## Amendment 2026-12-23: macOS dev mode check

By owner decision, `dev (macos-latest)` moved from `ci.yml` to `ci-macos.yml` and is no longer required for publication: GitHub did not assign a hosted macOS runner to the release commit in repeated attempts. It still runs on pull requests and pushes. It covers only the embedded PostgreSQL dev mode; the macOS archives are built by `release-snapshot`.
