#!/usr/bin/env bash
# AUDIT-10 Batch 11-D.3: opt-in dedicated-host diagnostic evidence only.
# No production database URL, automatic deployment, or acceptance decision.
set -euo pipefail
umask 077
die() { echo "BLOCKED: $*" >&2; exit 1; }
[[ $# == 2 ]] || die "usage: bash scripts/audit10-vps-diagnostics.sh EXACT_HEAD 17|18"
expected=$1
major=$2
profile=${AUDIT10_PROFILE:-preflight}
case "$profile" in
  preflight) transactions=256; events=64 ;;
  extended) transactions=16384; events=2048 ;;
  *) die "unknown diagnostic profile" ;;
esac
[[ "$expected" =~ ^[0-9a-f]{40}$ && "$major" =~ ^(17|18)$ ]] || die "invalid candidate or PostgreSQL major"
[[ ${AUDIT10_DISPOSABLE_HOST:-} == YES ]] || die "explicit dedicated disposable host confirmation required"
for command in git go docker jq sha256sum flock timeout lscpu free df python3; do
  command -v "$command" >/dev/null || die "missing $command"
done
root=$(git rev-parse --show-toplevel)
cd "$root"
[[ $(git rev-parse HEAD) == "$expected" ]] || die "candidate HEAD mismatch"
checkout_status=$(git status --porcelain --untracked-files=all) || die "cannot inspect checkout"
[[ -z "$checkout_status" ]] || die "checkout is not clean"
baseline=80fdc2be8cd00cbc3ccab199bed691284ce72285
git cat-file -e "$baseline^{commit}" || die "fetch the historical baseline into this clone before execution"
git merge-base --is-ancestor "$baseline" "$expected" || die "baseline is not an ancestor"
[[ -z ${DOCKER_HOST:-} && -z ${DOCKER_CONTEXT:-} ]] || die "external Docker endpoint overrides are forbidden"
[[ $(docker context inspect --format '{{.Endpoints.docker.Host}}' "$(docker context show)") == unix:///var/run/docker.sock ]] || die "local Docker socket required"
[[ $(docker info --format '{{.CgroupVersion}}') == 2 ]] || die "cgroup v2 required"
[[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || die "Linux x86_64 required for pinned images"
[[ $(id -u) != 0 ]] || die "run as a dedicated non-root operator"
exec 9>"$HOME/.ruxbase-audit10-vps.lock"
flock -n 9 || die "another local audit10 campaign is active"
running=$(docker ps -q) || die "cannot inspect running containers"
[[ -z "$running" ]] || die "other running containers detected"
# The guard above is not proof of exclusive host use. Operator must verify
# no non-container workloads, contention, or other concurrent campaigns.
unset DATABASE_URL RUXBASE_TEST_URL RUXBASE_TEST_WAL_URL RUXBASE_RLS_STRICT
unset RUXBASE_REALTIME_SOURCE RUXBASE_TEST_MATCHED_FANOUT RUXBASE_TEST_MATCHED_FANOUT_EVENTS
unset RUXBASE_TEST_MATCHED_PERF_MAJOR RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS
unset RUXBASE_TEST_PHYSICAL_CRASH_MAJOR RUXBASE_TEST_STANDBY_PROMOTION_MAJOR
# Strip inherited test/PG/Go configuration before launching any fixture.
for var in $(compgen -e); do
  case "$var" in
    RUXBASE_*|PG*|PB_*|GOFLAGS|GOENV|GOTOOLCHAIN|GOWORK|PYTHON*) unset "$var" ;;
  esac
done
export GOENV=off GOWORK=off
evidence=$(mktemp -d "$HOME/audit10-vps-pg$major.XXXXXX")
export RUXBASE_AUDIT10_RUN_ID="$(basename "$evidence")"
label="io.ruxbase.audit10=$RUXBASE_AUDIT10_RUN_ID"
scratch=$(mktemp -d)
container=
finish() {
  local rc=$?
  trap - EXIT
  set +e
  if [[ -n "$container" ]]; then
    docker logs "$container" > "$evidence/postgres.log" 2>&1
    docker rm -f -v "$container" >> "$evidence/cleanup.txt" 2>&1 || rc=1
  fi
  if [[ -d "$scratch/baseline" ]]; then
    git worktree remove --force "$scratch/baseline" >> "$evidence/cleanup.txt" 2>&1 || rc=1
  fi
  # Only remove resources with the unique label assigned by this invocation.
  local ids networks resource
  if ids=$(docker ps -aq --filter "label=$label"); then
    for resource in $ids; do
      docker rm -f -v "$resource" >> "$evidence/cleanup.txt" 2>&1 || rc=1
    done
  else rc=1; fi
  if networks=$(docker network ls -q --filter "label=$label"); then
    for resource in $networks; do
      docker network rm "$resource" >> "$evidence/cleanup.txt" 2>&1 || rc=1
    done
  else rc=1; fi
  rm -rf -- "$scratch"
  if [[ "$rc" != 0 ]]; then rm -f -- "$evidence/observations.json"; fi
  printf 'exit_code=%s\nclassification=DIAGNOSTIC_ONLY\nproduction_authorized=false\n' "$rc" > "$evidence/status.txt"
  if ! (cd "$evidence" && find . -maxdepth 1 -type f ! -name SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS.txt && sha256sum --strict -c SHA256SUMS.txt); then
    rc=1
    printf 'exit_code=1\nclassification=INVALID_EVIDENCE\nproduction_authorized=false\n' > "$evidence/status.txt"
    rm -f -- "$evidence/SHA256SUMS.txt" "$evidence/observations.json"
  fi
  echo "Evidence: $evidence; exit=$rc; NOT a qualification verdict"
  exit "$rc"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
echo "Evidence: $evidence"
{
  printf 'candidate=%s\ncandidate_tree=%s\nbaseline=%s\nbaseline_tree=%s\n' "$expected" "$(git rev-parse HEAD^{tree})" "$baseline" "$(git rev-parse "$baseline^{tree}")"
  printf 'major=%s\nprofile=%s\ncapture_transactions_per_phase=%s\nfanout_events_per_arm=%s\nclassification=DIAGNOSTIC_ONLY\n' "$major" "$profile" "$transactions" "$events"
  date -u +%FT%TZ
  go version
  uname -srm
  lscpu
  free -b
  df -B1 "$root" "$evidence"
  docker version
  docker info --format 'cgroup={{.CgroupVersion}} CPUs={{.NCPU}} memory={{.MemTotal}}'
  sha256sum apis/realtime_matched_fanout_test.go core/sync_journal_matched_perf_test.go
} > "$evidence/environment.txt"
image="pgvector/pgvector:0.8.7-pg$major-trixie"
docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image"
case "$major" in
  17) pinned=sha256:89947206f52eac3a9df9b663df7e76987cbdc623be6576b3a524953d568700d7 ;;
  18) pinned=sha256:ab49524d18df7200b74ac9a475e1db6297fc1eb57da4c214c63d10ecc4b754fa ;;
esac
[[ $(docker image inspect --format '{{.Id}}' "$image") == "$pinned" ]] || die "image identity differs from verified CI image"
export RUXBASE_AUDIT10_IMAGE_ID="$pinned"
image="$pinned"
docker image inspect --format 'imageID={{.Id}} repoDigests={{json .RepoDigests}}' "$image" >> "$evidence/environment.txt"
run_test() {
  local name=$1 path=$2 package=$3 test=$4
  local output="$evidence/$name.jsonl" status=0
  (cd "$path" && timeout --kill-after=30s 40m go test -count=1 -timeout 35m -json -run "^$test$" "$package") > "$output" || status=$?
  bash "$root/scripts/check-recovered-panics.sh" "$output" || status=1
  jq -e -s --arg test "$test" 'any(.[]; .Action == "pass" and .Test == $test)' "$output" >/dev/null || status=1
  jq -r --arg test "$test" 'select(.Action == "output" and .Test == $test) | .Output' "$output" || status=1
  [[ "$status" == 0 ]] || die "failed or incomplete $name"
}
export RUXBASE_TEST_MATCHED_PERF_MAJOR="$major" RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS="$transactions"
run_test capture "$root" ./core TestPostgreSQL_SyncJournalMatchedPerformance
unset RUXBASE_TEST_MATCHED_PERF_MAJOR RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS
export RUXBASE_TEST_PHYSICAL_CRASH_MAJOR="$major"
run_test crash "$root" ./core TestPostgreSQL_SyncJournalPhysicalCrash
unset RUXBASE_TEST_PHYSICAL_CRASH_MAJOR
export RUXBASE_TEST_STANDBY_PROMOTION_MAJOR="$major"
run_test promotion "$root" ./core TestPostgreSQL_SyncJournalStandbyPromotion
unset RUXBASE_TEST_STANDBY_PROMOTION_MAJOR
running=$(docker ps -q) || die "cannot inspect running containers"
[[ -z "$running" ]] || die "unexpected running container after recovery tests"
git worktree add --detach "$scratch/baseline" "$baseline"
test "$(git -C "$scratch/baseline" rev-parse HEAD)" = "$baseline"
fixture=apis/realtime_matched_fanout_test.go
test ! -e "$scratch/baseline/$fixture"
cp "$fixture" "$scratch/baseline/$fixture"
cmp "$fixture" "$scratch/baseline/$fixture"
container=$(docker run --pull=never --label "$label" -d -p 127.0.0.1::5432 \
  -e POSTGRES_PASSWORD=audit10-disposable-admin "$image" \
  postgres -c wal_level=logical -c fsync=on -c synchronous_commit=on -c full_page_writes=on)
for _ in $(seq 1 90); do
  docker exec "$container" pg_isready -h 127.0.0.1 -U postgres -q && break
  sleep 1
done
docker exec "$container" pg_isready -h 127.0.0.1 -U postgres -q
docker exec -i "$container" psql -X -U postgres -v ON_ERROR_STOP=1 \
  -v app_password=audit10-disposable-app < scripts/ci-db-setup.sql
address=$(docker port "$container" 5432/tcp)
[[ "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]] || die "non-loopback mapping"
export RUXBASE_TEST_URL="postgres://ruxbase_app:audit10-disposable-app@$address/ruxbase_test?sslmode=disable"
export RUXBASE_TEST_MATCHED_FANOUT=1 RUXBASE_TEST_MATCHED_FANOUT_EVENTS="$events"
run_test fanout-baseline-1 "$scratch/baseline" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-candidate-1 "$root" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-candidate-2 "$root" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-baseline-2 "$scratch/baseline" ./apis TestRealtimeMatchedAuthenticatedFanout
export RUXBASE_AUDIT10_CONCURRENT_PROFILE="$profile"
run_test concurrent-fanout "$root" ./apis TestRealtimeConcurrentTenantFanout
# Require exactly the intended measured phases, not only a passing Go test.
python3 -I "$root/scripts/verify-audit10-vps-evidence.py" "$evidence" "$transactions" "$events"
echo "Diagnostic observations complete; no formal acceptance budgets evaluated."
