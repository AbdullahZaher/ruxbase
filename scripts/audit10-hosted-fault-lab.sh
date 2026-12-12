#!/usr/bin/env bash
# Hosted engineering diagnostics only. Never target a supplied server or database.
set -euo pipefail
umask 077
[[ "${GITHUB_ACTIONS:-}" == true && "${RUNNER_ENVIRONMENT:-}" == github-hosted ]] || { echo "GitHub-hosted disposable runner required" >&2; exit 1; }
[[ $# == 3 && "$1" =~ ^[0-9a-f]{40}$ && "$2" =~ ^[0-9a-f]{40}$ && "$3" =~ ^(17|18)$ ]] || exit 2
head=$1; base=$2; major=$3
# Retain an admission failure report even if the first check fails. Until all
# admission checks pass, do not install the trap which removes lab containers.
: "${RUNNER_TEMP:?hosted runner temporary directory required}"
export OUT="$RUNNER_TEMP/audit10-faultlab-pg$major"
mkdir -p "$OUT/export"
stage=admission
admission_exit() {
  local rc=$?
  printf 'classification=DIAGNOSTIC_ONLY\nphase=%s\nexit=%s\nproduction_authorized=false\n' "$stage" "$rc" >"$OUT/export/status.txt"
  printf 'head=%s\nbase=%s\npostgres=%s\n' "$head" "$base" "$major" >"$OUT/export/identity.txt"
  if command -v sha256sum >/dev/null; then
    (cd "$OUT/export" && find . -type f ! -name EXPORT-SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > EXPORT-SHA256SUMS.txt && sha256sum -c EXPORT-SHA256SUMS.txt)
  fi
}
trap admission_exit EXIT
die() { printf 'BLOCKED [%s]: %s\n' "$stage" "$*" | tee "$OUT/export/admission-error.txt" >&2; exit 1; }
stage=tools
# rg was only used for an informational log summary, not the runtime. Use
# portable grep there instead of requiring an extra runner package.
for command in docker git go jq openssl curl grep timeout sha256sum python3 sudo; do
  command -v "$command" >/dev/null || die "missing required command: $command"
done
stage=checkout
root=$(git rev-parse --show-toplevel) || die "cannot resolve checkout"
cd "$root"
actual=$(git rev-parse HEAD) || die "cannot read HEAD"
[[ "$actual" == "$head" ]] || die "candidate identity mismatch"
checkout_status=$(git status --porcelain --untracked-files=all) || die "cannot inspect checkout"
[[ -z "$checkout_status" ]] || die "checkout is not clean"
git merge-base --is-ancestor "$base" "$head" || die "base is not an ancestor"
stage=docker
[[ -z ${DOCKER_HOST:-} && -z ${DOCKER_CONTEXT:-} ]] || die "external Docker endpoint overrides are forbidden"
context=$(docker context show) || die "cannot inspect Docker context"
endpoint=$(docker context inspect --format '{{.Endpoints.docker.Host}}' "$context") || die "cannot inspect Docker endpoint"
[[ "$endpoint" == unix:///var/run/docker.sock ]] || die "local Docker socket required"
running=$(docker ps -q) || die "cannot list running containers"
[[ -z "$running" ]] || die "other running containers detected"
stage=environment
for var in $(compgen -e); do
  case "$var" in RUXBASE_*|PG*|PB_*|DATABASE_URL|GOFLAGS|GOWORK) unset "$var";; esac
done
scratch=$(mktemp -d) || die "cannot allocate scratch directory"
printf 'Admission PASS: local Docker, clean exact-head checkout, required commands available\n'
rm -f "$OUT/export/status.txt" "$OUT/export/identity.txt" "$OUT/export/EXPORT-SHA256SUMS.txt" "$OUT/export/admission-error.txt"
container=
upgrade_proxy=
finish() {
  local rc=$?
  trap - EXIT
  set +e
  if [[ -n "$upgrade_proxy" ]]; then kill "$upgrade_proxy" 2>/dev/null; wait "$upgrade_proxy" 2>/dev/null; fi
  # Fixed names belong only to this disposable runner; no external Docker endpoint.
  for name in fl-a fl-b fl-init fl-up; do
    if docker inspect "$name" >/dev/null 2>&1; then docker rm -f -v "$name" >/dev/null || rc=1; fi
  done
  if [[ -n "$container" ]]; then docker rm -f -v "$container" >/dev/null || rc=1; fi
  if [[ -d "$scratch/base" ]]; then git worktree remove --force "$scratch/base" || rc=1; fi
  mkdir -p "$OUT/export"
  cp "$OUT/identity.txt" "$OUT/export/" || rc=1
  # Structured evidence and public trust only, never private keys or raw app logs.
  while IFS= read -r -d '' file; do
    rel=${file#"$OUT/"}; mkdir -p "$OUT/export/$(dirname "$rel")"; cp "$file" "$OUT/export/$rel" || rc=1
  done < <(find "$OUT" -mindepth 2 -maxdepth 2 -type f \( -name report.json -o -name runner.exit -o -name verification.exit -o -name v2-evidence-gate.txt -o -name audit.json -o -name ledger-summary.json -o -name termination-counts.tsv -o -name startup-status.tsv -o -name 'archive-*-start.json' -o -name 'archive-*-witness.json' -o -name 'archive-*-prefix.json' -o -name archive-lifecycle.json -o -name archive-chain-comparison.json -o -name s2-replay-proof.json -o -name archive-status.tsv -o -name exit \) -print0)
  # Preserve fault injection and binding chronology, excluding raw error text.
  for trace in "$OUT"/s*/lb.jsonl; do
    [[ -f "$trace" ]] || continue
    dest="$OUT/export/$(basename "$(dirname "$trace")")"
    mkdir -p "$dest"
    jq -c '{t,ev,backend,ms,status,sse,resume,mode,on,streams,container,match,after,delay,kill,killSucceeded:(if .ev == "killed" then .err == "<nil>" else null end)}' "$trace" >"$dest/lb-events.jsonl" || rc=1
  done
  for scenario in "$OUT"/s*/campaign; do
    [[ -d "$scenario" ]] || continue
    dest="$OUT/export/$(basename "$(dirname "$scenario")")"
    mkdir -p "$dest"
    for file in final-reconciliation.json SHA256SUMS.txt sse-recovery.jsonl; do
      [[ ! -f "$scenario/$file" ]] || cp "$scenario/$file" "$dest/$file" || rc=1
    done
    # Export only bounded synthetic mutation metadata for confirmed missing
    # entities. Never export raw payloads, errors, auth tokens or signing keys.
    # Preserve the failed check even when a later check passed.
    if [[ -f "$scenario/integrity.jsonl" && -f "$scenario/ledger.jsonl" ]]; then
      if [[ $(wc -c <"$scenario/integrity.jsonl") -le 4194304 && $(wc -c <"$scenario/ledger.jsonl") -le 33554432 ]]; then
        jq -s 'map(select(.confirmedMissingRows > 0) | {timestampUtc,ledgerSnapshotSeq,confirmedMissingRows,confirmedMissingEntityIds:(.confirmedMissingEntityIds // []),directSqlVisibility,statusLabel})' "$scenario/integrity.jsonl" >"$dest/missing-integrity-checks.json" || rc=1
        jq -s --slurpfile checks "$dest/missing-integrity-checks.json" '
          ($checks[0] | map(.confirmedMissingEntityIds[]) | unique) as $ids
          | (map(select(.entityId as $id | $ids | index($id) != null)) | map(.opId) | unique) as $ops
          | map(select(.opId as $op | $ops | index($op) != null)
              | {seq,opId,phase,timestampUtc,kind,tenantId,collection,entityId,httpStatus,committed,deleted,errorPresent:((.error // "") != "")})
          | if length > 4096 then error("targeted mutation evidence exceeds bound") else . end
        ' "$scenario/ledger.jsonl" >"$dest/missing-mutation-evidence.json" || rc=1
      else
        printf '%s\n' 'BOUNDED_EXPORT_UNAVAILABLE' >"$dest/missing-mutation-evidence-status.txt"
        rc=1
      fi
    fi
    # These chains contain typed synthetic record IDs, journal metadata and
    # projected digests, not raw record payloads, auth headers or signing keys.
    # Preserve non-complete chains even when the diagnostic gate fails.
    if [[ -d "$scenario/sse-nonconforming-chains" ]]; then
      mkdir -p "$dest/sse-nonconforming-chains"
      for chain in "$scenario"/sse-nonconforming-chains/chain-*.json; do
        [[ -f "$chain" ]] || continue
        cp "$chain" "$dest/sse-nonconforming-chains/" || rc=1
      done
    fi
    if [[ -d "$(dirname "$scenario")/external-trust" ]]; then
      cp -R "$(dirname "$scenario")/external-trust" "$dest/" || rc=1
    fi
  done
  [[ ! -f "$OUT/scenario-status.tsv" ]] || cp "$OUT/scenario-status.tsv" "$OUT/export/" || rc=1
  # DEV state-recovery acceptance (diagnostic only): never changes rc or a gate.
  if [[ -d "$OUT/export/s7-soak-evidence" && -n "${root:-}" ]]; then
    python3 -B "$root/scripts/finalize-audit10-state-recovery-acceptance.py" "$OUT/export" \
      >"$OUT/export/s7-soak-evidence/state-recovery-acceptance.json" 2>/dev/null || true
  fi
  for archive_dir in "$scratch"/s7-archive.????????; do
    [[ -d "$archive_dir" && ! -L "$archive_dir" ]] || continue
    sudo -n rm -rf -- "$archive_dir" || rc=1
  done
  rm -rf -- "$scratch" || rc=1
  printf 'classification=DIAGNOSTIC_ONLY\nphase=%s\nexit=%s\nproduction_authorized=false\n' "$stage" "$rc" >"$OUT/export/status.txt"
  (cd "$OUT/export" && find . -type f ! -name EXPORT-SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > EXPORT-SHA256SUMS.txt && sha256sum -c EXPORT-SHA256SUMS.txt) || rc=1
  exit "$rc"
}
trap finish EXIT
trap 'printf "Diagnostic failed in phase %s (line %s)\n" "$stage" "$LINENO" >&2' ERR
stage=image
printf 'head=%s\ntree=%s\nbase=%s\npostgres=%s\nclassification=DIAGNOSTIC_ONLY\n' "$head" "$(git rev-parse HEAD^{tree})" "$base" "$major" >"$OUT/identity.txt"
tag="pgvector/pgvector:0.8.7-pg$major-trixie"
case "$major" in
17) IMAGE=sha256:89947206f52eac3a9df9b663df7e76987cbdc623be6576b3a524953d568700d7;;
18) IMAGE=sha256:ab49524d18df7200b74ac9a475e1db6297fc1eb57da4c214c63d10ecc4b754fa;;
esac
export IMAGE
docker pull "$tag"
[[ $(docker image inspect --format '{{.Id}}' "$tag") == "$IMAGE" ]]
printf 'image=%s\n' "$IMAGE" >>"$OUT/identity.txt"
stage=build
export CGO_ENABLED=0
export BIN="$scratch/ruxbase" FAULTLAB="$scratch/faultlab" SOAK="$scratch/soak" TOOLING="$root" SCRATCH="$scratch"
go build -o "$BIN" ./examples/base
go build -o "$FAULTLAB" ./bench/soak/cmd/faultlab
go build -o "$SOAK" ./bench/soak/cmd/soak
git worktree add --detach "$scratch/base" "$base"
export OLD_BIN="$scratch/old-ruxbase" NEW_BIN="$BIN"
(cd "$scratch/base" && go build -o "$OLD_BIN" ./examples/base)
# Go honors umask 077 and otherwise creates owner-only executables. The
# read-only bind mounts are executed by UID 10001, not the runner's UID.
# Only public app binaries need execute permission; keep scratch, evidence
# and signing keys private.
chmod 0555 "$BIN" "$OLD_BIN"
stage=runtime-binary-probe
for binary in "$BIN" "$OLD_BIN"; do
  printf '%s mode=%s\n' "$(basename "$binary")" "$(stat -c %a "$binary")" >>"$OUT/identity.txt"
  docker run --rm --pull=never --network none --read-only --user 10001:10001 \
    --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$binary,dst=/srv/ruxbase,readonly" \
    --entrypoint /srv/ruxbase "$IMAGE" --version >>"$OUT/identity.txt" || die "non-root runtime binary probe failed"
done
[[ -z $(git status --porcelain --untracked-files=all) ]]
sha256sum "$BIN" "$FAULTLAB" "$SOAK" "$OLD_BIN" >>"$OUT/identity.txt"
stage=postgres
# Trust authentication is confined to this throwaway loopback-published fixture.
container=$(docker run --pull=never -d -p 127.0.0.1::5432 -e POSTGRES_HOST_AUTH_METHOD=trust "$IMAGE" postgres -c wal_level=logical -c fsync=on -c synchronous_commit=on -c full_page_writes=on)
export PG_CONTAINER="$container"
for _ in $(seq 1 90); do docker exec "$container" pg_isready -U postgres -q && break; sleep 1; done
docker exec "$container" pg_isready -U postgres -q
address=$(docker port "$container" 5432/tcp)
[[ "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]]
export PG_PORT="${address##*:}"
# The ordinary owner-capable migration path requires the external RLS roles.
# Provision them using the disposable administrator, not by granting CREATEROLE
# to the application. Match the contract in core/rls_sync.go.
docker exec -i "$container" psql -X -U postgres -v ON_ERROR_STOP=1 <<'SQL'
CREATE ROLE ruxbase_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE ruxbase_anon NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT;
CREATE ROLE ruxbase_authenticated NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT;
CREATE ROLE ruxbase_api NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT;
GRANT ruxbase_anon, ruxbase_authenticated, ruxbase_api TO ruxbase_app WITH INHERIT FALSE, SET TRUE;
SQL
# Verify direct and inherited privileges and role usability as the actual app
# identity before launching any migration. Do not grant ADMIN OPTION.
stage=rls-provisioning
roles_ok=$(docker exec -i "$container" psql -X -qAt -U ruxbase_app -d postgres -v ON_ERROR_STOP=1 <<'SQL'
SELECT current_user = 'ruxbase_app'
  AND NOT EXISTS (
    SELECT 1 FROM pg_roles r
    WHERE (r.rolname = current_user OR pg_has_role(current_user,r.oid,'MEMBER'))
      AND (r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls)
  )
  AND (
    SELECT count(*) = 3 FROM pg_roles r
    WHERE r.rolname IN ('ruxbase_anon','ruxbase_authenticated','ruxbase_api')
      AND NOT (r.rolcanlogin OR r.rolinherit)
      AND pg_has_role(current_user,r.oid,'SET')
      AND NOT pg_has_role(current_user,r.oid,'USAGE')
  )
  AND NOT EXISTS (
    SELECT 1 FROM pg_auth_members m
    JOIN pg_roles r ON r.oid=m.member
    WHERE r.rolname=current_user AND m.admin_option
  );
SQL
) || die "RLS role admission query failed"
[[ "$roles_ok" == t ]] || die "RLS role admission rejected"
printf 'rls_roles_preprovisioned=true\n' >>"$OUT/identity.txt"
echo "RLS role admission PASS (non-administrative application identity)"
docker exec "$container" psql -X -U postgres -At -c 'SHOW server_version' >>"$OUT/identity.txt"
# A failed shared bootstrap is not twelve distinct fault-test failures.
# Prove both actual application nodes are ready before starting the matrix.
stage=bootstrap
export AUDIT10_HOSTED_ARCHIVE_DIAGNOSTIC=YES
bootstrap_rc=0
timeout --kill-after=30s 3m bash scripts/audit10-fault-lab.sh bootstrap >"$OUT/bootstrap.console" 2>&1 || bootstrap_rc=$?
printf 'bootstrap\t%s\n' "$bootstrap_rc" | tee -a "$OUT/scenario-status.tsv"
[[ ! -f "$OUT/bootstrap/startup-status.tsv" ]] || cat "$OUT/bootstrap/startup-status.tsv"
[[ "$bootstrap_rc" == 0 ]] || die "shared cluster bootstrap failed; fault scenarios NOT RUN"
rc=0
for scenario in s1 s2 s3 s4 s5 s6 s8 s10 n1 s7 s9 s11; do
  stage="scenario-$scenario"
  printf "Starting %s (PG%s)\n" "$scenario" "$major"
  result=0
  timeout --kill-after=30s 6m bash scripts/audit10-fault-lab.sh "$scenario" >"$OUT/$scenario.console" 2>&1 || result=$?
  printf '%s\t%s\n' "$scenario" "$result" | tee -a "$OUT/scenario-status.tsv"
  # Print only fixed-format startup stages, never unrestricted application logs.
  for report in "$OUT"/"$scenario"-*/startup-status.tsv; do
    [[ ! -f "$report" ]] || cat "$report"
  done
  (( result == 0 )) || rc=1
  for name in fl-a fl-b fl-init; do
    if docker inspect "$name" >/dev/null 2>&1; then docker rm -f -v "$name" >/dev/null || exit 1; fi
  done
done
stage=upgrade
result=0
mkdir -p "$OUT/upgrade"
# The app container cannot reach the host's loopback-only PG port directly.
# Reuse the lab proxy for the upgrade path and keep its control port local.
"$FAULTLAB" pgproxy -listen 0.0.0.0:28171 -admin 127.0.0.1:28172 -target "127.0.0.1:$PG_PORT" >"$OUT/upgrade/proxy.log" 2>&1 &
upgrade_proxy=$!
sleep 1
kill -0 "$upgrade_proxy"
PG_PORT=28171 OUT="$OUT/upgrade" timeout --kill-after=30s 5m bash scripts/audit10-upgrade-check.sh >"$OUT/upgrade.console" 2>&1 || result=$?
printf 'upgrade\t%s\n' "$result" | tee -a "$OUT/scenario-status.tsv"
[[ ! -f "$OUT/upgrade/startup-status.tsv" ]] || cat "$OUT/upgrade/startup-status.tsv"
(( result == 0 )) || rc=1
exit "$rc"
