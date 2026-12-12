# Ruxbase W11-05 — 168-Hour Continuous Staging Soak Harness

Dedicated, persistent, production-representative staging soak platform for closing Release Gate **`W11-05`**.

Unlike `bench/stress/` (which runs disposable short-duration stress suites with `trap cleanup EXIT`), `bench/soak/` is designed to operate **unattended for 168 consecutive real wall-clock hours** on a **dedicated, isolated staging VPS** with persistent volumes, separated PostgreSQL roles, continuous diurnal customer journeys, 60-second telemetry, scheduled controlled fault injections, online backup/restore verification, fail-closed safety guardrails, and strictly read-only independent A11 certification.

---

## 1. Mandatory Isolation Boundaries

- **Dedicated staging VPS or isolated VM ONLY.** `deploy-staging.sh` and `soak preflight` fail closed if unrelated or production containers are detected on the host.
- **No public exposure** of PostgreSQL, Prometheus, Grafana, exporters, or admin endpoints (`127.0.0.1` loopback bindings only; PostgreSQL has no published host port).
- **Strict least-privilege PostgreSQL roles** provisioned by `deploy/init-staging-roles.sql`:
  - `ruxbase_app` (`NOSUPERUSER`, `NOBYPASSRLS`) — runtime serving & worker
  - `ruxbase_migrator` (`NOSUPERUSER`, `NOBYPASSRLS`) — schema migrations
  - `ruxbase_wal` (`REPLICATION`, `NOSUPERUSER`, `NOBYPASSRLS`) — logical replication
  - `ruxbase_monitor` (`pg_monitor`, `NOSUPERUSER`, `NOBYPASSRLS`) — read-only telemetry & `postgres_exporter`
- **Persistent named Docker volumes** — never auto-destroyed on runner exit.
- **Separate restore verification target** (`postgres-restore-target`) — online backup/restore drills never overwrite the running staging database.

---

## 2. Layout

| Path | Purpose |
| --- | --- |
| `deploy/docker-compose.staging.yml` | Persistent staging stack (`postgres`, `postgres-restore-target`, `ruxbase`, `soak-worker`, `soak-engine`, `postgres-exporter`, `node-exporter`, `prometheus`, `grafana`) |
| `deploy/postgres.conf` | PostgreSQL 17/18 staging config (`wal_level=logical`, `max_slot_wal_keep_size=1GB`, `pg_stat_statements`, autovacuum & lock telemetry) |
| `deploy/init-staging-roles.sql` | Separated least-privilege role & extension bootstrap (`vector`, `pgcrypto`, `pg_stat_statements`) |
| `deploy/systemd/` | Supervised `ruxbase-soak.service`, `ruxbase-soak-backup.timer`, and `ruxbase-soak-faults.timer` units for unattended 7-day operation |
| `monitoring/prometheus.yml` | 30s scrape config for Ruxbase `/api/ops/metrics?format=prometheus`, PostgreSQL, host, soak engine, and worker |
| `monitoring/alerts.yml` | 11 critical safety & integrity alert rules |
| `monitoring/grafana/` | Auto-provisioned Prometheus datasource & 12-panel W11-05 Grafana dashboard |
| `cmd/soak/` | Go CLI (`preflight`, `worker`, `pilot`, `freeze`, `run`, `verify`, `reconcile`, `audit`) |
| `internal/schedule/` | 24-hour / 7-day diurnal traffic curve (10%–85% of pilot-qualified capacity, jitter, bursts, >0 RPS floor) |
| `internal/journeys/` | Customer Journeys A–H (Auth, CRUD, Multi-Tenant RLS + negative attacks, persistent SSE + reconnects + sync, Durable Jobs/Workflows/Outbox, File & Multipart Storage + orphan GC, pgvector + `EXPLAIN (ANALYZE, BUFFERS)`) |
| `internal/telemetry/` | 60-second PostgreSQL (`pg_stat_*`, WAL, slots/standbys marked `NOT_CONFIGURED` when absent), Ruxbase ops, and host disk/FD collector |
| `internal/state/` | Durable checkpointing (never resets the 168h clock on restart), expected-results ledger, interruption & alert logs, SHA-256 manifest, Prometheus `/metrics` |
| `internal/safety/` | Fail-closed emergency stop guardrails & shared-production isolation check |
| `internal/verifier/` | Periodic integrity verifier, Phase 11 168-hour reconciler (5% memory drift gate), and strictly read-only A11 auditor |
| `scripts/deploy-staging.sh` | Isolation-checked persistent staging deployer |
| `scripts/backup-verify.sh` | Online `pg_dump` under active writes -> idempotent cluster RLS role provisioning + isolated `pg_restore` -> ownership/grants/policies/tenant-isolation/checksum verification |
| `scripts/fault-inject.sh` | Scheduled Hour 24 (worker `SIGKILL`), Hour 72 (bounded staging `LISTEN`/WAL `pg_terminate_backend`), and Hour 120 (online backup/restore + `CheckReleaseBlockers`) drills |
| `scripts/run-pilot-and-launch.sh` | End-to-end gated operator launcher (Preflight -> 60m Pilot -> Exit Gate -> Candidate Freeze -> 168h systemd launch) |

---

## 3. Operator Execution Sequence (Dedicated Staging VPS)

Run on an authorized, dedicated staging VPS (recommended >= 4 vCPU, 8 GiB RAM, >= 100 GB SSD, Docker + Compose v2 + Go 1.27 + systemd):

```bash
# 1. Clone frozen candidate checkout into /srv/ruxbase-soak/repo
git clone https://github.com/AbdullahZaher/ruxbase.git /srv/ruxbase-soak/repo
cd /srv/ruxbase-soak/repo

# 2. Deploy persistent staging + monitoring stack (enforces host isolation)
./bench/soak/scripts/deploy-staging.sh

# 3. Execute genuine 60-minute pilot, backup rehearsal, candidate freeze, and launch 168-hour systemd campaign
./bench/soak/scripts/run-pilot-and-launch.sh
```

After **168 consecutive wall-clock hours** have elapsed:

```bash
# 4. A01 Final Reconciliation & Cryptographic Evidence Manifest
/srv/ruxbase-soak/soak reconcile \
  --evidence-dir "/srv/ruxbase-soak/evidence/<CAMPAIGN_ID>" \
  --mode=soak \
  --required-seconds=604800

# 5. Strictly Read-Only Independent A11 Operational Certification
/srv/ruxbase-soak/soak audit \
  --evidence-dir "/srv/ruxbase-soak/evidence/<CAMPAIGN_ID>" \
  --mode=soak \
  --required-seconds=604800
```

For short non-qualifying engineering smoke runs, pass `--dev-non-qualifying` on `soak run` / `soak pilot` (recorded as `DEV_NON_QUALIFYING` / `DEV_COMPLETED`, never accepted by formal pilot or W11-05 qualification gates).

## 4. Non-Negotiable Qualification Rules

- Pilot time **never** counts toward the 168-hour qualification clock, and `PILOT_VERIFIED` never produces `W11-05_VERIFIED`.
- Exact duration gates (`3600s` active workload for pilot, `604800s` active workload for 168h soak; no initialization or drain padding and no floating-point rounding).
- Restarting `soak run` **never** resets `officialStartUtc` or `earliestValidEndUtc`; every restart or gap is logged to `interruptions.jsonl`.
- Any historical or final integrity failure, `INTEGRITY_VERIFICATION_INCOMPLETE`, cross-tenant exposure, storage checksum corruption, or committed data loss fails reconciliation (`W11-05_FAILED` / `PILOT_FAILED`).
- Any missing mandatory evidence or unverified/mismatched `SHA256SUMS.txt` is rejected (`INCOMPLETE` / `W11-05_INCOMPLETE_EVIDENCE` / `W11-05_FAILED`), never silently passed.
- Production remains **`PRODUCTION NO-GO`** until both `W11-05` (`W11-05_VERIFIED`) and independent human owner authorization (`W11-08`) are complete.

## 5. Verified Backup & Restore Scope Boundary

- **`scripts/backup-verify.sh` scope (`DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS`):** Executes online custom-format `pg_dump` against PostgreSQL under active writes, automatically provisions least-privilege cluster-global RLS roles (`ruxbase_anon`, `ruxbase_authenticated`, `ruxbase_api` as `NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT` and non-superuser `ruxbase_app` with `WITH INHERIT FALSE, SET TRUE`) on fresh restore targets, restores into an isolated database, transfers ownership of all restored schemas/tables/sequences/functions (including `SECURITY DEFINER` `ruxbase_rls.*` functions) to `ruxbase_app`, restores least-privilege grants, and fails closed unless role attributes, ownership, grants, RLS policies, multi-tenant SQL isolation (`SET LOCAL ROLE ruxbase_api`), row checksums, and `_storage_objects` SQL metadata rows all pass.
- **Storage-object payloads:** `pg_dump`/`pg_restore` restores `_storage_objects` SQL metadata rows (`storagePayloadsRestored: false`), **not** the binary file bytes residing on the Ruxbase storage volume (`/app/ruxbase_data/storage`). Full payload recovery requires `ruxbase backup create` / `ruxbase restore` (which packages both `data.dump` and storage files) or consistent filesystem/S3 volume snapshots.
- **Incomplete restoration proof:** Both `state.BackupRecord.ValidateComplete()` and `verifier` reject `passed: true` backup entries that omit mandatory restoration verification booleans (`rolesVerified`, `ownershipVerified`, `grantsVerified`, `policiesVerified`, `tenantIsolationVerified`, `dataIntegrityVerified`, `storageMetadataVerified`, `rlsEnabled`, `databaseRestored`) or PostgreSQL/runtime telemetry metrics.
- **Ephemeral `soak-engine` service discovery:** `docker-compose.staging.yml` configures `monitoring_internal.aliases: [soak-engine]`, and `run-pilot-and-launch.sh` launches ephemeral `soak-engine` runs with `--use-aliases` so Prometheus scrapes `soak-engine:9108` reliably in both pilot/dev runs and 168-hour supervised runs.

## Formal qualification profile (W11-05-FORMAL-REALTIME-V1)

A qualifying (non-`--dev-non-qualifying`) campaign is bound to the profile compiled into the tool: `freeze` records it
in the candidate manifest, `pilot`/`run` record it in the checkpoint and **refuse to start** without
`--sse-recovery-evidence` and `--sse-recovery-trust-file`, and `reconcile`/`audit` enforce it independent of any flag:
SSE coverage, signed schema-V2 recovery evidence (replay and recovery outcomes from independently reconciled runtime
evidence) and process-restart continuity must all be evaluated and satisfied. `--require-sse-recovery-evidence` has no
effect on a formal campaign; it only matters for diagnostic reconciliation. Supply the external trust file to
`reconcile`, `audit` and `freeze --pilot-dir`. Restart continuity restores replay cursors from `sse-recovery-state.json`
only when its anchor is an ancestor of the verified signed ledger; otherwise the evidence is invalid.

Prefer `--sse-recovery-key-file` when launching a runner under a service account. Mount an owner-only (`0400` or `0600`)
regular file containing the base64 Ed25519 private key, read-only for the runner, outside the checkout and evidence tree.
Do not also set the signing-key environment variable. Keep the public `--sse-recovery-trust-file` in a separate external
location writable by the producer for its first publication; the verifier needs only this public trust file, not the key.

### Independent evidence producer (`--sse-formal-evidence`)

The SSEPool itself produces the signed schema-V2 outcomes; a formal campaign always enables it (it cannot be omitted), and
a disposable `--dev-non-qualifying` diagnostic can enable it with `--sse-recovery-evidence --sse-formal-evidence` to obtain
a V2 ledger. After every subscribed connection the pool reconciles, from inputs that are not the stream being verified:

* the server's qualification observation of the connection (`RUXBASE_REALTIME_QUALIFICATION_OBSERVER=true` on the app,
  read with the superuser token; keep it off outside qualification);
* the journal inventory and the authorization facts of each journal row, read directly from PostgreSQL with `--db`
  (a row is allowed when its record, or the snapshot of its delete row, belongs to the subscriber's tenant);
* for a recovery after `PB_RESYNC_REQUIRED`, the paginated REST baseline (read only after the bind response), the
  independently read authorized end state, and whether the principal's membership is active and its credential unrotated.

It records `replay_reconciled` (a chain of the previous and the current connection) and `recovery_verified` (a fresh
connection without a cursor) with the verdict of the reconciliation, never a verdict the reconciler could not establish.
The pool advances its checkpoint cursor only for a complete frame on a binding the subscribe POST acknowledged.
A frame without confirmed receipt at a planned close is preserved as a gap, including whether the server wrote it.
It earns credit only if the immediate successor replays the exact authorized journal event on the same topic, under the
same principal, tenant and recovery generation, and the client confirms receipt. A missing or unverified successor leaves
it unresolved. A subscriber that resynchronized stays on fresh connections (no replay cursor) for the rest of the process.
The runner retains credential-free JSON for chains with a close gap or a non-complete verdict. `RUXBASE_SOAK_FORMAL_DUMP_DIR`
overrides the output directory. The observer bounds frames per connection
(`RealtimeObserverConfig.MaxFramesPerConnection`); a truncated observation makes the outcome ambiguous.

See `AUDIT10-SSE-RESYNC-CONTAINMENT.md` for the evidence contract, measured limits and the remaining blockers.

### Fault-tolerance lab (`scripts/audit10-fault-lab.sh`, disposable environments only)

Two real cluster-mode application containers (non-root, read-only, restricted database role) share one disposable
PostgreSQL. `faultlab lb` is a fault-injecting HTTP balancer in front of the clients (failover, partitions, a one-shot
kill armed on a matching request), `faultlab pgproxy` a TCP proxy in front of each node's database connection (pause or
reset), and `faultlab drive` generates tenant traffic and runs an **independent oracle**: every authorized journal row
read from PostgreSQL after a subscriber's bind must have been parsed by that subscriber (unless its record is gone), the
state rebuilt from a keyset-paginated baseline plus the stream must converge to the database, no record of another tenant
may arrive, and nothing created after a revocation may reach the revoked subscriber. A difference is "explained" only
by a write that was never acknowledged (a node killed mid-request) and is reported separately; everything else fails.
Scenarios: `s1` SIGKILL during live delivery with restart, `s2` SIGKILL while the first bind (replay) reaches the node,
`s3` SIGKILL during baseline recovery after a forced resynchronization, `s4` PostgreSQL connection partitions per node,
`s5` client partitions, `s6` revocation while the serving node cannot reach PostgreSQL, `s8` a stalled journal insert (commit, rollback,
lost backend), `s10` backend termination, `s7`/`s9`/`s11` the signed V2 campaign through the balancer with node kills,
a forced resynchronization with a kill during the baseline recovery, and the approved LISTEN-backend drill, and `n1` a
negative control (writes that bypass the application must be reported as unexplained). It does not prove PostgreSQL
failover, exactly-once delivery or any formal budget. `scripts/audit10-upgrade-check.sh` rehearses the migration, a
legacy cursor, the rollback of the binary and the return to the candidate on one database.
