#!/usr/bin/env bash
# Hosted engineering diagnostics only. Never target a supplied server or database.
set -euo pipefail
umask 077
[[ "${GITHUB_ACTIONS:-}" == true && "${RUNNER_ENVIRONMENT:-}" == github-hosted ]] || { echo "GitHub-hosted disposable runner required" >&2; exit 1; }
[[ $# == 3 && "$1" =~ ^[0-9a-f]{40}$ && "$2" =~ ^[0-9a-f]{40}$ && "$3" =~ ^(17|18)$ ]] || exit 2
head=$1; base=$2; major=$3
root=$(git rev-parse --show-toplevel)
cd "$root"
[[ $(git rev-parse HEAD) == "$head" && -z $(git status --porcelain --untracked-files=all) ]]
git merge-base --is-ancestor "$base" "$head"
[[ -z ${DOCKER_HOST:-} && -z ${DOCKER_CONTEXT:-} && -z $(docker ps -q) ]]
[[ $(docker context inspect --format '{{.Endpoints.docker.Host}}' "$(docker context show)") == unix:///var/run/docker.sock ]]
for command in docker git go jq openssl rg timeout sha256sum; do command -v "$command" >/dev/null; done
for var in $(compgen -e); do
  case "$var" in RUXBASE_*|PG*|PB_*|DATABASE_URL|GOFLAGS|GOWORK) unset "$var";; esac
done
scratch=$(mktemp -d)
export OUT="$RUNNER_TEMP/audit10-faultlab-pg$major"
mkdir -p "$OUT"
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
  done < <(find "$OUT" -mindepth 2 -maxdepth 2 -type f \( -name report.json -o -name runner.exit -o -name verification.exit -o -name v2-evidence-gate.txt -o -name audit.json -o -name ledger-summary.json -o -name termination-counts.tsv -o -name exit \) -print0)
  for scenario in "$OUT"/s*/campaign; do
    [[ -d "$scenario" ]] || continue
    dest="$OUT/export/$(basename "$(dirname "$scenario")")"
    mkdir -p "$dest"
    for file in final-reconciliation.json SHA256SUMS.txt sse-recovery.jsonl; do
      [[ ! -f "$scenario/$file" ]] || cp "$scenario/$file" "$dest/$file" || rc=1
    done
    if [[ -d "$(dirname "$scenario")/external-trust" ]]; then
      cp -R "$(dirname "$scenario")/external-trust" "$dest/" || rc=1
    fi
  done
  [[ ! -f "$OUT/scenario-status.tsv" ]] || cp "$OUT/scenario-status.tsv" "$OUT/export/" || rc=1
  printf 'classification=DIAGNOSTIC_ONLY\nexit=%s\nproduction_authorized=false\n' "$rc" >"$OUT/export/status.txt"
  (cd "$OUT/export" && find . -type f ! -name EXPORT-SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > EXPORT-SHA256SUMS.txt && sha256sum -c EXPORT-SHA256SUMS.txt) || rc=1
  rm -rf -- "$scratch"
  exit "$rc"
}
trap finish EXIT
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
export CGO_ENABLED=0
export BIN="$scratch/ruxbase" FAULTLAB="$scratch/faultlab" SOAK="$scratch/soak" TOOLING="$root" SCRATCH="$scratch"
go build -o "$BIN" ./examples/base
go build -o "$FAULTLAB" ./bench/soak/cmd/faultlab
go build -o "$SOAK" ./bench/soak/cmd/soak
git worktree add --detach "$scratch/base" "$base"
export OLD_BIN="$scratch/old-ruxbase" NEW_BIN="$BIN"
(cd "$scratch/base" && go build -o "$OLD_BIN" ./examples/base)
[[ -z $(git status --porcelain --untracked-files=all) ]]
sha256sum "$BIN" "$FAULTLAB" "$SOAK" "$OLD_BIN" >>"$OUT/identity.txt"
# Trust authentication is confined to this throwaway loopback-published fixture.
container=$(docker run --pull=never -d -p 127.0.0.1::5432 -e POSTGRES_HOST_AUTH_METHOD=trust "$IMAGE" postgres -c wal_level=logical -c fsync=on -c synchronous_commit=on -c full_page_writes=on)
export PG_CONTAINER="$container"
for _ in $(seq 1 90); do docker exec "$container" pg_isready -U postgres -q && break; sleep 1; done
docker exec "$container" pg_isready -U postgres -q
address=$(docker port "$container" 5432/tcp)
[[ "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]]
export PG_PORT="${address##*:}"
docker exec "$container" psql -X -U postgres -v ON_ERROR_STOP=1 -c 'CREATE ROLE ruxbase_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS'
docker exec "$container" psql -X -U postgres -At -c 'SHOW server_version' >>"$OUT/identity.txt"
rc=0
for scenario in s1 s2 s3 s4 s5 s6 s8 s10 n1 s7 s9 s11; do
  result=0
  timeout --kill-after=30s 6m bash scripts/audit10-fault-lab.sh "$scenario" >"$OUT/$scenario.console" 2>&1 || result=$?
  printf '%s\t%s\n' "$scenario" "$result" | tee -a "$OUT/scenario-status.tsv"
  (( result == 0 )) || rc=1
  for name in fl-a fl-b fl-init; do
    if docker inspect "$name" >/dev/null 2>&1; then docker rm -f -v "$name" >/dev/null || exit 1; fi
  done
done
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
(( result == 0 )) || rc=1
exit "$rc"
