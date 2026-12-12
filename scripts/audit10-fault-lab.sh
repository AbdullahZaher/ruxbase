#!/usr/bin/env bash
# AUDIT-10 fault-tolerance lab (DISPOSABLE environments only; never run it against a shared or real database).
#
# Two real cluster-mode application containers (non-root, read-only, restricted database role) share one
# PostgreSQL container. A fault-injecting HTTP balancer (faultlab lb) sits in front of the clients and a TCP
# proxy (faultlab pgproxy) in front of each node's database connection. `faultlab drive` generates tenant
# traffic and runs an independent oracle (database journal and tenant state versus what the subscribers
# parsed). Faults: SIGKILL of a node during live delivery, replay and baseline recovery, restart of the
# interrupted node, PostgreSQL connection partitions per node, client partitions, a revocation during a partition.
#
#   PG_CONTAINER=<postgres container> PG_PORT=<host port> BIN=<linux ruxbase> FAULTLAB=<host faultlab> \
#   IMAGE=<postgres image used as the runtime base> OUT=<dir> scripts/audit10-fault-lab.sh s1 s2 ...
set -uo pipefail
umask 077
: "${PG_CONTAINER:?}" "${PG_PORT:?}" "${BIN:?}" "${FAULTLAB:?}" "${IMAGE:?}" "${OUT:?}"
SCEN=("$@"); ((${#SCEN[@]})) || SCEN=(s1 s2 s3 s4 s5 s6)
# LAB_SLOT (0, 1, ...) shifts every port and container name so two labs (for example PostgreSQL 17 and 18) can run side by side
SLOT=${LAB_SLOT:-0}; O=$((SLOT * 100)); SUF=$([[ $SLOT == 0 ]] && echo "" || echo "-$SLOT")
LBP=$((28090 + O)) LBA=$((28091 + O)) PORTA=$((28081 + O)) PORTB=$((28082 + O)) PXA=$((28071 + O)) PXAA=$((28072 + O)) PXB=$((28073 + O)) PXBA=$((28074 + O))
NA=fl-a$SUF NB=fl-b$SUF NI=fl-init$SUF
EMAIL=faultlab@example.invalid
PASS=$(openssl rand -hex 16)
PIDS=()
mkdir -p "$OUT"

psql_() { docker exec "$PG_CONTAINER" psql -q -At -U postgres -v ON_ERROR_STOP=1 "$@"; }
now() { date +%s; }
say() { printf '%s %s\n' "$(date -u +%H:%M:%S)" "$*" | tee -a "$OUT/lab.log"; }
admin() { curl -fsS "http://127.0.0.1:$1" >/dev/null; }

cleanup() {
  for p in "${PIDS[@]:-}"; do [[ -n "$p" ]] && kill "$p" 2>/dev/null; done
  for p in "${PIDS[@]:-}"; do [[ -n "$p" ]] && wait "$p" 2>/dev/null; done
  PIDS=()
  docker rm -f $NA $NB $NI >/dev/null 2>&1
  [[ -n "${DB:-}" ]] && psql_ -c "DROP DATABASE IF EXISTS $DB WITH (FORCE)" >/dev/null 2>&1
  DB=
}
trap 'cleanup' EXIT

node_run() { # name hostport proxyport extra...
  local name=$1 hport=$2 pport=$3; shift 3
  # Only the hosted S2/S7 diagnostics opt in. Keep each node's archive on a
  # private host mount, separate from the stopped process and /tmp tmpfs.
  if [[ -n ${ARCHIVE_ROOT:-} && "$name" != "$NI" ]]; then
    set -- --mount "type=bind,src=$ARCHIVE_ROOT/$name,dst=/qualification-archive" \
      -e RUXBASE_REALTIME_QUALIFICATION_ARCHIVE_DIR=/qualification-archive "$@"
  fi
  docker run -d --name "$name" --read-only --user 10001:10001 --cap-drop ALL --security-opt no-new-privileges \
    --memory 768m --pids-limit 128 --tmpfs /tmp:rw,nosuid,nodev,size=128m,mode=1777 --add-host host.docker.internal:host-gateway \
    --mount "type=bind,src=$BIN,dst=/srv/ruxbase,readonly" -p "127.0.0.1:$hport:8090" \
    -e "DATABASE_URL=postgres://ruxbase_app@host.docker.internal:$pport/$DB?sslmode=disable" \
    -e RUXBASE_REALTIME_QUALIFICATION_OBSERVER=true -e RUXBASE_DB_MAX_CONNS=20 "$@" \
    --entrypoint /srv/ruxbase "$IMAGE" serve --dev=false --dir=/tmp/ruxbase-data --http=0.0.0.0:8090 >/dev/null
}
# Export only fixed diagnostic categories and SQLSTATEs, not unrestricted
# logs which could contain fixture credentials or generated bootstrap tokens.
startup_reason() {
  local name=$1 raw category=unclassified
  raw=$(docker logs --tail 80 "$name" 2>&1) || true
  case "$raw" in
    *"can't create or use the RLS roles"*|*"requires separately provisioned RLS roles"*) category=rls-provisioning ;;
    *"pgcrypto extension is required"*) category=missing-pgcrypto ;;
    *"connection refused"*|*"failed to connect"*|*"no pg_hba.conf entry"*) category=database-connectivity ;;
    *"permission denied"*|*"read-only file system"*) category=permission-denied ;;
    *"unknown flag"*) category=invalid-cli-flag ;;
    *"cluster mode"*|*"S3"*) category=cluster-settings ;;
  esac
  startup_status "$name" reason "$category"
  local states
  states=$(printf '%s\n' "$raw" | grep -Eo 'SQLSTATE [0-9A-Z]{5}' | sort -u | paste -sd, -) || true
  [[ -z "$states" ]] || startup_status "$name" sqlstate "$states"
  return 0
}
startup_status() {
  printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$LAB_REPORT/startup-status.tsv"
}
wait_ready() { # host port, expected container
  local port=$1 name=$2 status
  for _ in $(seq 1 120); do
    status=$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$name" 2>/dev/null) || { startup_status "$name" ready missing; return 1; }
    case "$status" in
      running\ *) ;;
      exited\ *|dead\ *|created\ *) startup_status "$name" ready "$status"; startup_reason "$name"; return 1 ;;
      *) ;;
    esac
    if curl --max-time 2 -fsS "http://127.0.0.1:$port/api/health?ready" >/dev/null 2>&1; then startup_status "$name" ready pass; return 0; fi
    sleep .5
  done
  startup_status "$name" ready timeout
  startup_reason "$name"
  return 1
}

lab_up() { # scenario dir
  local dir=$1
  mkdir -p "$dir"
  LAB_REPORT=$dir
  ARCHIVE_ROOT=
  ARCHIVE_INCOMPLETE=0
  if [[ "${AUDIT10_HOSTED_ARCHIVE_DIAGNOSTIC:-}" == YES && ( "$(basename "$dir")" == s7-soak-evidence || "$(basename "$dir")" == s2-kill-replay ) ]]; then
    [[ "${GITHUB_ACTIONS:-}" == true && "${RUNNER_ENVIRONMENT:-}" == github-hosted ]] || return 1
    : "${SCRATCH:?}" "${TOOLING:?}"
    ARCHIVE_ROOT=$(mktemp -d "$SCRATCH/s7-archive.XXXXXXXX") || return 1
    mkdir -m 0700 "$ARCHIVE_ROOT/retained" || return 1
    [[ "${ARCHIVE_CAMPAIGN:-}" =~ ^DEV-ONLY-FAULTLAB-(s7-soak-evidence|s2-kill-replay)-[0-9]+$ ]] || return 1
    for node in "$NA" "$NB"; do
      # Only these fresh, private directories are assigned to the container UID.
      mkdir -m 0700 "$ARCHIVE_ROOT/$node" || return 1
      sudo -n chown 10001:10001 "$ARCHIVE_ROOT/$node" || return 1
    done
  fi
  DB="fl${SLOT}_$(date +%s)_$RANDOM"
  psql_ -c "CREATE DATABASE $DB OWNER ruxbase_app" || return 1
  psql_ -d "$DB" -c 'CREATE EXTENSION vector; CREATE EXTENSION pgcrypto' || return 1
  "$FAULTLAB" pgproxy -listen 0.0.0.0:$PXA -admin 127.0.0.1:$PXAA -target 127.0.0.1:"$PG_PORT" >"$dir/pgproxy-a.log" 2>&1 & PIDS+=($!)
  "$FAULTLAB" pgproxy -listen 0.0.0.0:$PXB -admin 127.0.0.1:$PXBA -target 127.0.0.1:"$PG_PORT" >"$dir/pgproxy-b.log" 2>&1 & PIDS+=($!)
  sleep 1
  # one non-cluster instance prepares the superuser and enables the S3 settings that cluster mode requires (never used)
  node_run $NI $PORTA $PXA || { startup_status "$NI" launch failed; return 1; }
  startup_status "$NI" launch pass
  wait_ready $PORTA "$NI" || { say "init node not ready"; return 1; }
  docker exec $NI /srv/ruxbase superuser upsert "$EMAIL" "$PASS" --dir=/tmp/ruxbase-data >/dev/null || { startup_status "$NI" superuser failed; return 1; }
  startup_status "$NI" superuser pass
  local tok
  tok=$(printf '{"identity":"%s","password":"%s"}' "$EMAIL" "$PASS" | curl -fsS -H 'Content-Type: application/json' --data-binary @- "http://127.0.0.1:$PORTA/api/collections/_superusers/auth-with-password" | jq -er .token) || { startup_status "$NI" auth failed; return 1; }
  startup_status "$NI" auth pass
  printf 'Authorization: %s\n' "$tok" | curl -fsS -X PATCH -H @- -H 'Content-Type: application/json' "http://127.0.0.1:$PORTA/api/settings" \
    -d '{"s3":{"enabled":true,"bucket":"faultlab","region":"us-east-1","endpoint":"http://127.0.0.1:9","accessKey":"unused","secret":"unused","forcePathStyle":true}}' >/dev/null || { startup_status "$NI" s3-settings failed; say "enabling the S3 settings failed"; return 1; }
  startup_status "$NI" s3-settings pass
  docker rm -f $NI >/dev/null || return 1
  node_run $NA $PORTA $PXA -e RUXBASE_CLUSTER=true || { startup_status "$NA" launch failed; return 1; }
  startup_status "$NA" launch pass
  node_run $NB $PORTB $PXB -e RUXBASE_CLUSTER=true || { startup_status "$NB" launch failed; return 1; }
  startup_status "$NB" launch pass
  wait_ready $PORTA "$NA" && wait_ready $PORTB "$NB" || { say "cluster nodes not ready"; return 1; }
  startup_status "$NA" cluster-ready pass
  startup_status "$NB" cluster-ready pass
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    archive_started "$NA" 1 || return 1
    archive_started "$NB" 1 || return 1
  fi
  "$FAULTLAB" lb -listen 127.0.0.1:$LBP -admin 127.0.0.1:$LBA -backends a=127.0.0.1:$PORTA,b=127.0.0.1:$PORTB -log "$dir/lb.jsonl" >"$dir/lb.out" 2>&1 & PIDS+=($!)
  sleep 1
  say "lab up: db=$DB nodes $NA,$NB (cluster), lb :$LBP"
}
scenario_bootstrap() {
  lab_up "$OUT/bootstrap" || return 1
  # Both nodes have completed migrations / readiness with the provisioned roles.
  # This proves only startup, not a fault or campaign result.
  startup_status "$NA" bootstrap pass
  startup_status "$NB" bootstrap pass
}

lb() { curl -fsS "http://127.0.0.1:$LBA/$1" >/dev/null; }
pga() { curl -fsS "http://127.0.0.1:$PXAA/mode?m=$1" >/dev/null; }
pgb() { curl -fsS "http://127.0.0.1:$PXBA/mode?m=$1" >/dev/null; }
# Host-owned start/stop records identify each process generation. The
# archive's hash chain is not an external signature or a delivery verdict.
archive_inspect() {
  docker inspect --format '{"Id":{{json .Id}},"State":{{json .State}}}' "$1"
}
archive_started() {
  local node=$1 generation=$2 current head
  current=$(archive_inspect "$node") || return 1
  head=$(git -C "$TOOLING" rev-parse HEAD) || return 1
  jq -en --argjson state "$current" --arg node "$node" --arg campaign "$ARCHIVE_CAMPAIGN" \
    --arg head "$head" --argjson generation "$generation" '
    select(($state.Id | test("^[0-9a-f]{64}$")) and
      $state.State.Running == true and $state.State.Pid > 0 and
      $state.State.StartedAt != "0001-01-01T00:00:00Z") |
    {classification:"DIAGNOSTIC_ONLY",campaign:$campaign,head:$head,node:$node,
     generation:$generation,containerId:$state.Id,pid:$state.State.Pid,
     startedAt:$state.State.StartedAt}' >"$LAB_REPORT/archive-$node-g$generation-start.json" || return 1
}
archive_witness() {
  local node=$1 generation=$2 mode=$3 before=$4 after=$5
  local stem="$LAB_REPORT/archive-$1-g$2" dir="$ARCHIVE_ROOT/$1" list file retained
  # Match the process observed at readiness, not simply whichever process
  # happens to be running when the fault is issued.
  jq -en --slurpfile start "$stem-start.json" --argjson before "$before" --argjson after "$after" --arg mode "$mode" '
    select(($start | length) == 1 and
     $start[0].containerId == $before.Id and $start[0].pid == $before.State.Pid and
     $start[0].startedAt == $before.State.StartedAt and
     $before.Id == $after.Id and $before.State.Running == true and
     $before.State.Pid > 0 and $before.State.StartedAt == $after.State.StartedAt and
     $after.State.Running == false and $after.State.Pid == 0 and
     $after.State.OOMKilled == false and
     $after.State.FinishedAt != "0001-01-01T00:00:00Z" and
     (if $mode == "SIGKILL" then $after.State.ExitCode == 137 else
       $mode == "POST_CAMPAIGN_STOP" and $after.State.ExitCode == 0 end)) |
    $start[0] + {finishedAt:$after.State.FinishedAt,exitCode:$after.State.ExitCode,
     oomKilled:$after.State.OOMKilled,observedTermination:true,terminationMode:$mode,
     recoveryCredit:false,qualificationPass:false}' >"$stem-witness.json" || return 1
  # Move the stopped generation's only regular archive outside both writable
  # mounts before restarting. The next process cannot modify that file.
  list=$(sudo -n find "$dir" -mindepth 1 -maxdepth 1 -printf '%f\n') || return 1
  [[ "$list" =~ ^realtime-observation-[0-9]+\.jsonl$ ]] || return 1
  file="$dir/$list"
  sudo -n test -f "$file" && ! sudo -n test -L "$file" || return 1
  retained="$ARCHIVE_ROOT/retained/$node-g$generation.jsonl"
  [[ ! -e "$retained" && ! -L "$retained" ]] || return 1
  sudo -n mv -- "$file" "$retained" || return 1
  sudo -n chown -- "$(id -u):$(id -g)" "$retained" || return 1
  chmod 0600 "$retained" || return 1
  if ! python3 "$TOOLING/scripts/verify-audit10-observer-archive.py" <"$retained" >"$stem-prefix.tmp"; then
    rm -f "$stem-prefix.tmp"
    return 1
  fi
  # Tie the summary to the host witness in a single exported record.
  jq -en --slurpfile prefix "$stem-prefix.tmp" --slurpfile witness "$stem-witness.json" '
    select(($prefix|length)==1 and ($witness|length)==1) |
    $prefix[0] + {witness:$witness[0]}' >"$stem-prefix.json" || return 1
  rm -f "$stem-prefix.tmp"
  jq -e --arg mode "$mode" '.prefixIntegrityVerified == true and
    .recoveryCredit == false and .qualificationPass == false and
    (if $mode == "SIGKILL" then .archiveEndObserved == false and
      .kinds.bind > 0 and .kinds.queue_intent > 0 and .kinds.write_result > 0
     else .archiveEndObserved == true end)' "$stem-prefix.json" >/dev/null
}
archive_collect() {
  local node=$1 generation=$2 mode=$3 before=$4 after=$5
  if archive_witness "$node" "$generation" "$mode" "$before" "$after"; then
    printf '%s\t%s\tPREFIX_VERIFIED_ONLY\n' "$node" "$generation" >>"$LAB_REPORT/archive-status.tsv" || return 1
  else
    printf '%s\t%s\tINCOMPLETE\n' "$node" "$generation" >>"$LAB_REPORT/archive-status.tsv" || return 1
    ARCHIVE_INCOMPLETE=1
  fi
}
kill_node() {
  local node=$1 before= after=
  say "SIGKILL $node"
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    before=$(archive_inspect "$node") || return 1
  fi
  docker kill "$node" >/dev/null || return 1
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    after=$(archive_inspect "$node") || return 1
    archive_collect "$node" 1 SIGKILL "$before" "$after" || return 1
  fi
}
start_node() {
  say "start $1"
  [[ $(docker inspect -f '{{.State.Running}}' "$1") == false ]] || return 1
  docker start "$1" >/dev/null || return 1
  wait_ready "$2" "$1" || { say "$1 NOT READY"; return 1; }
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    archive_started "$1" "${3:-2}" || return 1
  fi
  say "$1 ready"
}
archive_finish_campaign() {
  local node before after head final_generation=${1:-2}
  for node in "$NA" "$NB"; do
    before=$(archive_inspect "$node") || return 1
    # Only after the existing runner has terminated: not an extra fault
    # inside the measured campaign.
    docker stop --time 15 "$node" >/dev/null || return 1
    after=$(archive_inspect "$node") || return 1
    archive_collect "$node" "$final_generation" POST_CAMPAIGN_STOP "$before" "$after" || return 1
  done
  head=$(git -C "$TOOLING" rev-parse HEAD) || return 1
  python3 "$TOOLING/scripts/verify-audit10-archive-lifecycle.py" \
    "$LAB_REPORT" "$ARCHIVE_CAMPAIGN" "$head" "$NA" "$NB" >"$LAB_REPORT/archive-lifecycle.json" || return 1
  if [[ "$final_generation" == 3 ]]; then
    python3 -B "$TOOLING/scripts/verify-audit10-s2-replay.py" \
      "$LAB_REPORT/archive-lifecycle.json" "$ARCHIVE_ROOT/retained" "$LAB_REPORT/report.json" \
      >"$LAB_REPORT/s2-replay-proof.json" || return 1
  else
    python3 -B "$TOOLING/scripts/compare-audit10-archive-chains.py" \
      "$LAB_REPORT/archive-lifecycle.json" "$ARCHIVE_ROOT/retained" "$LAB_REPORT/campaign/sse-nonconforming-chains" \
      "$LAB_REPORT/campaign/final-reconciliation.json" >"$LAB_REPORT/archive-chain-comparison.json" || return 1
  fi
}
gap_watermark() { psql_ -d "$DB" -c "INSERT INTO public._realtime_replay_gaps (collection_id, gap_at) SELECT id, clock_timestamp() + interval '2 seconds' FROM public._collections WHERE name='soak_items' ON CONFLICT (collection_id) DO UPDATE SET gap_at = greatest(_realtime_replay_gaps.gap_at, EXCLUDED.gap_at)" >/dev/null; }
arm() { if [[ -n ${2:-} ]]; then curl -fsS -G --data-urlencode "pre=$2" "http://127.0.0.1:$LBA/arm?$1" >/dev/null; else curl -fsS "http://127.0.0.1:$LBA/arm?$1" >/dev/null; fi; }

# run_drive <dir> <extra drive flags...>: starts the drive in the background and waits until the writers started
run_drive() {
  local dir=$1; shift
  "$FAULTLAB" drive -base "http://127.0.0.1:$LBP" -db "postgres://ruxbase_app@127.0.0.1:$PG_PORT/$DB?sslmode=disable" \
    -super-email "$EMAIL" -super-pass "$PASS" -out "$dir/report.json" "$@" >"$dir/drive.out" 2>"$dir/drive.log" &
  DRIVE=$!; PIDS+=("$DRIVE")
  for _ in $(seq 1 240); do
    if grep -q 'writers start' "$dir/drive.log" 2>/dev/null; then T0=$(now); return 0; fi
    kill -0 "$DRIVE" 2>/dev/null || return 1
    sleep .5
  done
  say "writers did not start"; return 1
}
at() { local t=$((T0 + $1)); local d=$((t - $(now))); ((d > 0)) && sleep "$d"; }
finish() { # dir
  local dir=$1 rc=0
  wait $DRIVE || rc=$?
  docker logs $NA >"$dir/node-a.log" 2>&1; docker logs $NB >"$dir/node-b.log" 2>&1
  say "drive exit=$rc; $(jq -c '{pass,writeLatencyMs:.acknowledgedWriteLatencyMs,acknowledgedWrites,unacknowledgedOrFailedWrites,recordsWithUnacknowledgedWrites,journalRowsRead}' "$dir/report.json" 2>/dev/null)"
  jq -c '.subscribers[]|{subscriber,connects,cursorReconnects,resyncs,baselines,baselinePageRetries,bindRetries,events,duplicateDeliveries,owedJournalRows,missing:(.missingJournalRows//[]|length),explainedByUnacked:.stateDiffsExplainedByUnacknowledgedWrites,explainedWithoutJournalRow:.explainedDiffsWithoutAnyJournalRow,unexplained:(.stateDiffsUnexplained//[]|length),isolation:.isolationViolations,afterRevoke:(.deliveriesAfterRevocation//0)}' "$dir/report.json" 2>/dev/null | tee -a "$OUT/lab.log"
  jq -c '.failures' "$dir/report.json" 2>/dev/null | tee -a "$OUT/lab.log"
  if [[ "$rc" == 0 ]]; then
    jq -e '.pass == true and .acknowledgedWrites > 0 and .journalRowsRead > 0 and (.subscribers | length == 4) and any(.subscribers[]; .revoked != true and .owedJournalRows > 0 and .events > 0)' "$dir/report.json" >/dev/null || rc=1
  fi
  echo "$rc" >"$dir/exit"
  return "$rc"
}

scenario_s1() { # SIGKILL during live delivery, restart of the interrupted node
  local d=$OUT/s1-kill-live; lab_up "$d" || return 1
  run_drive "$d" -duration 90s || return 1
  at 20; kill_node $NA || return 1; at 40; start_node $NA $PORTA || return 1
  at 55; kill_node $NB || return 1; at 70; start_node $NB $PORTB || return 1
  finish "$d"
}
scenario_s2() { # SIGKILL during replay: a backlog builds while new streams are held, the node dies as the first bind reaches it
  local d=$OUT/s2-kill-replay
  ARCHIVE_CAMPAIGN="DEV-ONLY-FAULTLAB-s2-kill-replay-$(date +%s)"
  lab_up "$d" || return 1
  run_drive "$d" -duration 100s -rate 4 || return 1
  for round in 1 2 3 4; do
    local victim=$NA idx=0 port=$PORTA t=$((12 + (round - 1) * 22))
    local generation=$(((round + 1) / 2)) before= after=
    ((round % 2 == 0)) && victim=$NB idx=1 port=$PORTB
    at $t; lb "mode?m=hold" || return 1; lb reset || return 1; say "round $round: streams held, backlog building"
    at $((t + 2))
    if [[ -n ${ARCHIVE_ROOT:-} ]]; then
      before=$(archive_inspect "$victim") || return 1
    fi
    arm "match=/api/realtime&method=POST&backend=$idx&after=1&delay=0s&kill=$victim" || return 1; lb "mode?m=pass" || return 1
    at $((t + 12))
    if [[ -n ${ARCHIVE_ROOT:-} ]]; then
      after=$(archive_inspect "$victim") || return 1
      archive_collect "$victim" "$generation" SIGKILL "$before" "$after" || return 1
    fi
    start_node "$victim" "$port" "$((generation + 1))" || return 1
  done
  local drive_rc=0
  finish "$d" || drive_rc=$?
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    archive_finish_campaign 3 || ARCHIVE_INCOMPLETE=1
    [[ "${ARCHIVE_INCOMPLETE:-0}" == 0 ]] || return 1
  fi
  # Keep the strict existing verdict. Independent adjudication of the
  # candidate proof requires review, and does not rewrite the raw report.
  [[ "$drive_rc" == 0 ]] || return "$drive_rc"
  jq -e -s '([.[] | select(.ev == "killed" and .err == "<nil>")] | length) == 4' "$d/lb.jsonl" >/dev/null
}
scenario_s3() { # SIGKILL while a baseline page request is in flight (the node's database link is paused so the request stalls, then the node dies)
  local d=$OUT/s3-kill-baseline; lab_up "$d" || return 1
  run_drive "$d" -duration 100s -seed 300 -per-page 20 -baseline-delay 120ms || return 1
  for round in 1 2; do
    local victim=$NA idx=0 port=$PORTA t=$((15 + (round - 1) * 40)) pause="http://127.0.0.1:$PXAA/mode?m=blackhole" heal=pga
    ((round == 2)) && victim=$NB idx=1 port=$PORTB pause="http://127.0.0.1:$PXBA/mode?m=blackhole" heal=pgb
    at $t; gap_watermark || return 1; arm "match=/api/collections/soak_items/records&backend=$idx&after=2&delay=300ms&kill=$victim" "$pause" || return 1; lb reset || return 1; say "round $round: resynchronization forced"
    at $((t + 20)); $heal pass || return 1; start_node $victim $port || return 1
  done
  finish "$d" || return 1
  jq -e -s '([.[] | select(.ev == "killed" and .err == "<nil>")] | length) == 2' "$d/lb.jsonl" >/dev/null
}
scenario_s4() { # PostgreSQL connection partitions of one node at a time (pause, then reset)
  local d=$OUT/s4-pg-partition; lab_up "$d" || return 1
  run_drive "$d" -duration 90s || return 1
  at 20; say "partition: node a <-> PostgreSQL paused"; pga blackhole || return 1; at 38; pga pass || return 1; say "healed"
  at 50; say "partition: node b <-> PostgreSQL reset"; pgb reset || return 1; at 60; pgb pass || return 1; say "healed"
  finish "$d"
}
scenario_s5() { # client partitions: one node, then every client
  local d=$OUT/s5-client-partition; lab_up "$d" || return 1
  run_drive "$d" -duration 90s || return 1
  at 20; say "partition: clients <-> node a"; lb "cut?i=0&on=1" || return 1; at 35; lb "cut?i=0&on=0" || return 1; say "healed"
  at 50; say "partition: every client"; lb "mode?m=blackhole" || return 1; at 58; lb "mode?m=pass" || return 1; say "healed"
  finish "$d"
}
scenario_s6() { # a membership is revoked while the node serving the subscribers cannot reach PostgreSQL
  local d=$OUT/s6-revocation-partition; lab_up "$d" || return 1
  run_drive "$d" -duration 80s -revoke-at 25s || return 1
  at 16; lb "cut?i=1&on=1" || return 1; lb reset || return 1; at 20; say "partition: node a <-> PostgreSQL; every client on node a"; pga blackhole || return 1
  at 42; pga pass || return 1; say "healed"; at 46; lb "cut?i=1&on=0" || return 1
  finish "$d" || return 1
  jq -e 'any(.subscribers[]; .revoked == true)' "$d/report.json" >/dev/null || { say "revocation was not observed"; return 1; }
}

scenario_s8() { # stalled journal insert: ended by commit, by rollback and by loss of the backend; delivery is held, then released in order
  local d=$OUT/s8-journal-stall; lab_up "$d" || return 1
  psql_ -d "$DB" -c "CREATE FUNCTION fl_journal_gate() RETURNS trigger LANGUAGE plpgsql AS \$\$ BEGIN PERFORM pg_advisory_xact_lock_shared(777); RETURN NEW; END \$\$; CREATE TRIGGER fl_journal_gate BEFORE INSERT ON public._realtime_events FOR EACH ROW WHEN (NEW.record_id <> 'stalledrecord00') EXECUTE FUNCTION fl_journal_gate()" >/dev/null || return 1
  run_drive "$d" -duration 80s -rate 4 || return 1
  local coll; coll=$(psql_ -d "$DB" -c "SELECT id FROM public._collections WHERE name='soak_items'") || return 1
  [[ -n "$coll" ]] || return 1
  at 12; say "stall 1: an application-written journal insert blocks for 8 s, then commits"
  psql_ -d "$DB" -c "SELECT pg_advisory_lock(777); SELECT pg_sleep(8); SELECT pg_advisory_unlock(777)" >/dev/null &
  local stall=$!; PIDS+=("$stall")
  wait "$stall" || return 1
  at 32; say "stall 2: an uncommitted journal row holds the horizon for 8 s, then rolls back"
  psql_ -d "$DB" -c "BEGIN; INSERT INTO public._realtime_events (id, source, op, collection_id, record_id) VALUES ('rt.stallrollback001','hooks','create','$coll','stalledrecord00'); SELECT pg_sleep(8); ROLLBACK" >/dev/null &
  stall=$!; PIDS+=("$stall")
  wait "$stall" || return 1
  at 52; say "stall 3: an uncommitted journal row holds the horizon, its backend is terminated after 6 s"
  psql_ -d "$DB" -c "BEGIN; SELECT set_config('application_name','fl_stall',false); INSERT INTO public._realtime_events (id, source, op, collection_id, record_id) VALUES ('rt.stallterminate01','hooks','create','$coll','stalledrecord00'); SELECT pg_sleep(30)" >/dev/null 2>&1 &
  stall=$!; PIDS+=("$stall")
  sleep 6; terminate_selected "$d" stalled-journal "application_name='fl_stall'" || return 1
  if wait "$stall"; then say "stalled transaction was not interrupted"; return 1; fi
  finish "$d"; local rc=$?
  say "persisted stall warnings (applications log table): $(psql_ -d "$DB" -c "SELECT count(*) FROM _aux._logs WHERE message LIKE 'Realtime delivery is held%'" 2>&1 | tail -1)"
  return $rc
}

# Record successful termination, not merely the number of matched backends.
terminate_selected() {
  local dir=$1 tag=$2 predicate=$3 count
  count=$(psql_ -d "$DB" -c "WITH terminated AS MATERIALIZED (SELECT pg_terminate_backend(pid) AS ok FROM pg_stat_activity WHERE datname='$DB' AND pid <> pg_backend_pid() AND ($predicate)) SELECT count(*) FROM terminated WHERE ok") || return 1
  printf '%s\t%s\n' "$tag" "$count" | tee -a "$dir/termination-counts.tsv"
  [[ "$count" =~ ^[0-9]+$ ]] && (( count > 0 ))
}

scenario_s10() { # the scheduled staging fault: terminate the LISTEN backends; then every application backend (both nodes)
  local d=$OUT/s10-backend-termination; lab_up "$d" || return 1
  run_drive "$d" -duration 80s || return 1
  at 20; say "pg_terminate_backend: the LISTEN backends of both nodes"
  terminate_selected "$d" listen-1 "usename='ruxbase_app' AND query ILIKE 'listen%'" || return 1
  at 45; say "pg_terminate_backend: every application backend of both nodes"
  terminate_selected "$d" application-1 "usename='ruxbase_app'" || return 1
  at 55; say "pg_terminate_backend: every application backend again"
  terminate_selected "$d" application-2 "usename='ruxbase_app'" || return 1
  finish "$d"
}

scenario_n1() { # NEGATIVE CONTROL: writes that bypass the application (no journal row) must be reported as unexplained
  local d=$OUT/n1-negative-control; lab_up "$d" || return 1
  run_drive "$d" -duration 40s -settle 15s || return 1
  at 12; psql_ -d "$DB" -c "INSERT INTO public.soak_items (id, tenant_id, seq) SELECT 'negcontrol00001', tenant_id, 1 FROM public.soak_items LIMIT 1; UPDATE public.soak_items SET seq = seq + 100 WHERE id = (SELECT id FROM public.soak_items LIMIT 1 OFFSET 3)" >/dev/null || return 1
  say "bypass writes done"
  finish "$d" && { say "NEGATIVE CONTROL NOT DETECTED"; return 1; }
  jq -e '.failures|length>0 and (map(test("diverges"))|any)' "$d/report.json" >/dev/null && say "negative control detected as expected" || { say "negative control failed for the wrong reason"; return 1; }
  return 0
}

# soak_campaign <name> <fault function> [seconds]: the signed V2 campaign (actual SSEPool, independent evidence) through the balancer
soak_campaign() {
  : "${SOAK:?}" "${TOOLING:?}" "${SCRATCH:?}"
  local name=$1 faults=$2 secs=${3:-150}
  local d=$OUT/$name cid="DEV-ONLY-FAULTLAB-$name-$(date +%s)"
  ARCHIVE_CAMPAIGN=$cid
  lab_up "$d" || return 1
  local ev="$SCRATCH/evidence" key="$SCRATCH/secret-inputs-$name" trust="$d/external-trust"
  mkdir -p "$ev" "$key" "$trust" "$SCRATCH/runner-data-$name"
  "$SOAK" freeze --campaign-id="$cid" --repo-dir="$TOOLING" --evidence-dir="$ev" --binary="$BIN" --deployed-container=$NA \
    --deployed-binary-path=/srv/ruxbase --postgres-container="$PG_CONTAINER" --postgres-db="$DB" --allow-unisolated >"$d/freeze.log" 2>&1 || { say "freeze failed"; tail -3 "$d/freeze.log"; return 1; }
  openssl genpkey -algorithm ED25519 -out "$key/private.pem" || return 1
  { openssl pkey -in "$key/private.pem" -outform DER | tail -c 32; openssl pkey -in "$key/private.pem" -pubout -outform DER | tail -c 32; } | openssl base64 -A >"$key/signer.key" || return 1
  rm -f "$key/private.pem"; chmod 0400 "$key/signer.key" || return 1
  "$SOAK" run --dev-non-qualifying --campaign-id="$cid" --base-url="http://127.0.0.1:$LBP" \
    --db="postgres://ruxbase_app@127.0.0.1:$PG_PORT/$DB?sslmode=disable" --data-dir="$SCRATCH/runner-data-$name" --evidence-dir="$ev" \
    --superuser-email="$EMAIL" --superuser-password="$PASS" --duration=${secs}s --sample-interval=2s --verify-interval=10s --drain-timeout=20s \
    --capacity-rps=40 --tenants=2 --sse-clients=4 --sse-formal-evidence --sse-planned-reconnect-ttl=10s --metrics-addr='' \
    --sse-recovery-evidence --sse-recovery-key-file="$key/signer.key" --sse-recovery-trust-file="$trust/$cid.json" --tool-repo-dir="$TOOLING" \
    >"$d/runner.log" 2>&1 &
  local runner=$!; PIDS+=("$runner")
  for _ in $(seq 1 240); do grep -q 'tick=1 ' "$d/runner.log" 2>/dev/null && break; kill -0 $runner 2>/dev/null || break; sleep .5; done
  T0=$(now)
  grep -q 'tick=1 ' "$d/runner.log" || { say "campaign never started"; return 1; }
  "$faults" || return 1
  local rc=0; wait "$runner" || rc=$?
  printf "%s\n" "$rc" >"$d/runner.exit"
  docker logs $NA >"$d/node-a.log" 2>&1; docker logs $NB >"$d/node-b.log" 2>&1
  say "soak run exit=$rc"
  if [[ -n ${ARCHIVE_ROOT:-} && "${ARCHIVE_INCOMPLETE:-0}" != 0 ]]; then
    say "archive diagnostic incomplete (no recovery credit)"
  fi
  # Dev reconciliation/audit is non-qualifying. Inspect the structured
  # evidence rather than treating any nonzero exit as success.
  local reconcile_rc=0 audit_rc=0
  "$SOAK" reconcile --mode=dev --evidence-dir="$ev/$cid" --require-sse-recovery-evidence --sse-recovery-trust-file="$trust/$cid.json" >"$d/reconcile.log" 2>&1 || reconcile_rc=$?
  "$SOAK" audit --mode=dev --evidence-dir="$ev/$cid" --require-sse-recovery-evidence --sse-recovery-trust-file="$trust/$cid.json" >"$d/audit.log" 2>&1 || audit_rc=$?
  printf 'reconcile=%s\naudit=%s\n' "$reconcile_rc" "$audit_rc" >"$d/verification.exit"
  cp -Rp "$ev/$cid" "$d/campaign" || return 1
  rm -f "$key/signer.key"
  if [[ -n ${ARCHIVE_ROOT:-} ]]; then
    archive_finish_campaign || ARCHIVE_INCOMPLETE=1
  fi
  jq -e '.mode == "dev" and .nonQualifyingDevMode == true and .integrityViolations == 0 and .crossTenantLeaks == 0 and .sseRecoveryEvidence.schemaVersion == 2 and .sseRecoveryEvidence.evidenceValid == true and .sseRecoveryEvidence.finalized == true and .sseRecoveryEvidence.replayWindows > 0 and .sseRecoveryEvidence.replayFrames > 0 and (.sseRecoveryEvidence.unexplainedMissing // 0) == 0 and .sseRecoveryEvidence.replayCoverageEstablished == true and ((.sseRecoveryEvidence.unresolvedGenerations // []) | length == 0)' "$d/campaign/final-reconciliation.json" >"$d/v2-evidence-gate.txt" || { say "V2 evidence gate failed"; return 1; }
  # Read-only audit must verify the manifest and remain non-qualifying.
  sed -n '1,/^}$/p' "$d/audit.log" >"$d/audit.json"
  jq -e '.verdict == "DEV_NON_QUALIFYING" and .manifestVerified == true and .reconciliation.sseRecoveryEvidence.evidenceValid == true and .reconciliation.sseRecoveryEvidence.finalized == true' "$d/audit.json" >/dev/null || { say "V2 audit gate failed"; return 1; }
  if [[ "$name" == s9-* ]]; then
    jq -e -s 'any(.[]; .ev == "killed" and .err == "<nil>")' "$d/lb.jsonl" >/dev/null || { say "baseline kill was not observed"; return 1; }
    jq -e '.sseRecoveryEvidence.formalRecoveryCompleted == true and .sseRecoveryEvidence.verifiedGenerations > 0' "$d/campaign/final-reconciliation.json" >/dev/null || { say "full-record recovery evidence missing"; return 1; }
  fi
  [[ "$rc" == 0 ]] || { say "campaign process did not complete"; return 1; }
  [[ "${ARCHIVE_INCOMPLETE:-0}" == 0 ]] || { say "archive diagnostic incomplete"; return 1; }
  jq -s '{events:length, byType:(group_by(.eventType)|map({(.[0].eventType):length})|add), replayOutcomes:([.[]|select(.eventType=="replay_reconciled")|.outcome]|group_by(.)|map({(.[0]):length})|add), unexplainedMissing:([.[]|select(.eventType=="replay_reconciled")|.unexplainedMissing//0]|add), replayFrames:([.[]|select(.eventType=="replay_reconciled")|.replayFrames//0]|add), closeGaps:([.[]|.connectionCloseGaps//0]|add), closeGapsResolved:([.[]|.connectionCloseGapsResolved//0]|add), recoveryOutcomes:([.[]|select(.eventType=="recovery_verified")|.outcome]|group_by(.)|map({(.[0]):length})|add)}' "$ev/$cid/sse-recovery.jsonl" 2>/dev/null | tee "$d/ledger-summary.json" | tee -a "$OUT/lab.log"
  grep -Eo '"(evidenceValid|finalized|eventCount|replayWindows|replayFrames|unexplainedMissing|generationCount|verifiedGenerations|replayCoverageEstablished|formalRecoveryCompleted|integrityViolations)": [^,]*' "$d/reconcile.log" | tee -a "$OUT/lab.log"
  say "non-complete chain dumps: $(ls "$ev/$cid/sse-nonconforming-chains" 2>/dev/null | wc -l | tr -d ' ')"
  return 0
}
faults_s7() { # node kills, a database partition, a second node kill
  at 25; kill_node $NA || return 1; at 45; start_node $NA $PORTA || return 1
  at 65; say "partition: node b <-> PostgreSQL paused"; pgb blackhole || return 1; at 77; pgb pass || return 1; say "healed"
  at 92; kill_node $NB || return 1; at 110; start_node $NB $PORTB || return 1
}
faults_s9() { # forced resynchronization with a node kill during the baseline recovery, then a healthy recovery, then a paused partition
  # (a RESET partition makes the node answer 401 to authenticated requests; the soak verifier then stops the campaign by design, see s9a in the evidence)
  at 30; gap_watermark || return 1; arm "match=/api/collections/soak_items/records&backend=0&after=1&delay=0s&kill=$NA" || return 1; lb reset || return 1; say "forced resynchronization; node a will be killed during a baseline"
  at 50; start_node $NA $PORTA || return 1
  at 80; gap_watermark || return 1; lb reset || return 1; say "second forced resynchronization (both nodes healthy)"
  at 110; say "partition: node a <-> PostgreSQL paused"; pga blackhole || return 1; at 120; pga pass || return 1; say "healed"
}
faults_s11() { # the approved campaign drill (fault-inject.sh hour72_pg_disconnect): terminate the LISTEN backends, twice
  at 40; say "pg_terminate_backend: the LISTEN backends"
  terminate_selected "$d" listen-2 "usename='ruxbase_app' AND query ILIKE 'listen%'" || return 1
  at 85; say "pg_terminate_backend: the LISTEN backends again"
  terminate_selected "$d" listen-3 "usename='ruxbase_app' AND query ILIKE 'listen%'" || return 1
}
scenario_s11() { soak_campaign s11-soak-listen-drill faults_s11 120; }
scenario_s7() { soak_campaign s7-soak-evidence faults_s7 150; }
scenario_s9() { soak_campaign s9-soak-forced-resync faults_s9 150; }

rc=0
for s in "${SCEN[@]}"; do
  say "=== scenario $s ==="
  if ! "scenario_$s"; then rc=1; say "scenario $s: FAIL"; else say "scenario $s: PASS"; fi
  cleanup
done
exit "$rc"
