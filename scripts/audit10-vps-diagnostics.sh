#!/usr/bin/env bash
# AUDIT-10 Batch 11-D.3: opt-in dedicated-host diagnostic evidence only.
# No production database URL, automatic deployment, or acceptance decision.
set -euo pipefail
umask 077
die() { echo "BLOCKED: $*" >&2; exit 1; }
[[ $# == 2 ]] || die "usage: bash scripts/audit10-vps-diagnostics.sh EXACT_HEAD 17|18"
expected=$1
major=$2
[[ "$expected" =~ ^[0-9a-f]{40}$ && "$major" =~ ^(17|18)$ ]] || die "invalid candidate or PostgreSQL major"
[[ ${AUDIT10_DISPOSABLE_HOST:-} == YES ]] || die "explicit dedicated disposable host confirmation required"
for command in git go docker jq sha256sum flock timeout lscpu free df python3; do
  command -v "$command" >/dev/null || die "missing $command"
done
root=$(git rev-parse --show-toplevel)
cd "$root"
[[ $(git rev-parse HEAD) == "$expected" ]] || die "candidate HEAD mismatch"
[[ -z $(git status --porcelain --untracked-files=all) ]] || die "checkout is not clean"
baseline=80fdc2be8cd00cbc3ccab199bed691284ce72285
git cat-file -e "$baseline^{commit}" || die "fetch the historical baseline into this clone before execution"
git merge-base --is-ancestor "$baseline" "$expected" || die "baseline is not an ancestor"
[[ -z ${DOCKER_HOST:-} && -z ${DOCKER_CONTEXT:-} ]] || die "external Docker endpoint overrides are forbidden"
[[ $(docker context inspect --format '{{.Endpoints.docker.Host}}' "$(docker context show)") == unix:///var/run/docker.sock ]] || die "local Docker socket required"
[[ $(docker info --format '{{.CgroupVersion}}') == 2 ]] || die "cgroup v2 required"
exec 9>/tmp/ruxbase-audit10-vps.lock
flock -n 9 || die "another local audit10 campaign is active"
[[ -z $(docker ps -q) ]] || die "other running containers detected"
# The guard above is not proof of exclusive host use. Operator must verify
# no non-container workloads, contention, or other concurrent campaigns.
unset DATABASE_URL RUXBASE_TEST_URL RUXBASE_TEST_WAL_URL RUXBASE_RLS_STRICT
unset RUXBASE_REALTIME_SOURCE RUXBASE_TEST_MATCHED_FANOUT RUXBASE_TEST_MATCHED_FANOUT_EVENTS
unset RUXBASE_TEST_MATCHED_PERF_MAJOR RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS
unset RUXBASE_TEST_PHYSICAL_CRASH_MAJOR RUXBASE_TEST_STANDBY_PROMOTION_MAJOR
evidence=$(mktemp -d "$HOME/audit10-vps-pg$major.XXXXXX")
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
  rm -rf -- "$scratch"
  printf 'exit_code=%s\nclassification=DIAGNOSTIC_ONLY\nproduction_authorized=false\n' "$rc" > "$evidence/status.txt"
  (cd "$evidence" && find . -maxdepth 1 -type f ! -name SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS.txt && sha256sum --strict -c SHA256SUMS.txt) || rc=1
  echo "Evidence: $evidence; exit=$rc; NOT a qualification verdict"
  exit "$rc"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
echo "Evidence: $evidence"
{
  printf 'candidate=%s\ncandidate_tree=%s\nbaseline=%s\nbaseline_tree=%s\n' "$expected" "$(git rev-parse HEAD^{tree})" "$baseline" "$(git rev-parse "$baseline^{tree}")"
  printf 'major=%s\ncapture_transactions_per_phase=16384\nfanout_events_per_arm=2048\nclassification=DIAGNOSTIC_ONLY\n' "$major"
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
docker image inspect --format 'imageID={{.Id}} repoDigests={{json .RepoDigests}}' "$image" >> "$evidence/environment.txt"
run_test() {
  local name=$1 path=$2 package=$3 test=$4
  local output="$evidence/$name.jsonl" status=0
  (cd "$path" && timeout 12m go test -count=1 -timeout 10m -json -run "^$test$" "$package") > "$output" || status=$?
  bash "$root/scripts/check-recovered-panics.sh" "$output" || status=1
  jq -e -s --arg test "$test" 'any(.[]; .Action == "pass" and .Test == $test)' "$output" >/dev/null || status=1
  jq -r --arg test "$test" 'select(.Action == "output" and .Test == $test) | .Output' "$output" || status=1
  [[ "$status" == 0 ]] || die "failed or incomplete $name"
}
export RUXBASE_TEST_MATCHED_PERF_MAJOR="$major" RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS=16384
run_test capture "$root" ./core TestPostgreSQL_SyncJournalMatchedPerformance
unset RUXBASE_TEST_MATCHED_PERF_MAJOR RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS
export RUXBASE_TEST_PHYSICAL_CRASH_MAJOR="$major"
run_test crash "$root" ./core TestPostgreSQL_SyncJournalPhysicalCrash
unset RUXBASE_TEST_PHYSICAL_CRASH_MAJOR
export RUXBASE_TEST_STANDBY_PROMOTION_MAJOR="$major"
run_test promotion "$root" ./core TestPostgreSQL_SyncJournalStandbyPromotion
unset RUXBASE_TEST_STANDBY_PROMOTION_MAJOR
[[ -z $(docker ps -q) ]] || die "unexpected running container after recovery tests"
git worktree add --detach "$scratch/baseline" "$baseline"
test "$(git -C "$scratch/baseline" rev-parse HEAD)" = "$baseline"
fixture=apis/realtime_matched_fanout_test.go
test ! -e "$scratch/baseline/$fixture"
cp "$fixture" "$scratch/baseline/$fixture"
cmp "$fixture" "$scratch/baseline/$fixture"
container=$(docker run --pull=never -d -p 127.0.0.1::5432 \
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
export RUXBASE_TEST_MATCHED_FANOUT=1 RUXBASE_TEST_MATCHED_FANOUT_EVENTS=2048
run_test fanout-baseline-1 "$scratch/baseline" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-candidate-1 "$root" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-candidate-2 "$root" ./apis TestRealtimeMatchedAuthenticatedFanout
run_test fanout-baseline-2 "$scratch/baseline" ./apis TestRealtimeMatchedAuthenticatedFanout
# Require exactly the intended measured phases, not only a passing Go test.
python3 - "$evidence" <<'PY'
import json
import pathlib
import sys

root = pathlib.Path(sys.argv[1])

def metrics(name, marker):
    result = []
    for line in (root / (name + ".jsonl")).read_text().splitlines():
        row = json.loads(line)
        if row.get("Action") == "output" and marker in row.get("Output", ""):
            fields = row["Output"].split(marker, 1)[1].strip().split()
            result.append(dict(part.split("=", 1) for part in fields))
    return result

capture = metrics("capture", "matched_perf_metric ")
expected = {(str(c), str(r), a) for c in (1, 8) for r in (1, 2) for a in ("control", "capture")}
assert len(capture) == 8 and {(x["workers"], x["round"], x["arm"]) for x in capture} == expected
for x in capture:
    assert x["samples"] == "16384" and x["errors"] == "0" and x["source_rows"] == "16400"
    assert x["journal_rows"] == ("16400" if x["arm"] == "capture" else "0")
fanout = {}
for arm in ("baseline", "candidate"):
    for round_ in (1, 2):
        name = f"fanout-{arm}-{round_}"
        rows = metrics(name, "matched_fanout_metric ")
        assert len(rows) == 1
        x = rows[0]
        assert x["events"] == "2048" and x["delivered"] == "32768"
        assert x["missing"] == x["unexpected"] == "0"
        fanout[name] = x
crash = metrics("crash", "physical_crash_observation ")
promotion = metrics("promotion", "standby_promotion_observation ")
assert len(crash) == len(promotion) == 1
for x in crash + promotion:
    assert x["acknowledged_source_losses"] == x["uncommitted_source_survivors"] == "0"
assert promotion[0]["old_primary_removed"] == promotion[0]["epoch_rotated"] == "true"
(root / "observations.json").write_text(json.dumps({
    "classification": "DIAGNOSTIC_ONLY", "capture": capture, "fanout": fanout,
    "crash": crash, "promotion": promotion, "approved_budgets": None,
    "qualification_pass": False
}, indent=2) + "\n")
PY
echo "Diagnostic observations complete; no formal acceptance budgets evaluated."
