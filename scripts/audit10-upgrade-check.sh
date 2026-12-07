#!/usr/bin/env bash
# AUDIT-10 migration and upgrade compatibility check (DISPOSABLE PostgreSQL only).
# An older binary (the PR base) creates data and journal rows; the candidate binary migrates the same database
# (migration 1762500000, journal commit order), serves a legacy cursor and live events; the older binary is then
# started again on the migrated schema (rollback of the binary); finally the candidate is started once more.
#
#   PG_CONTAINER=... PG_PORT=... IMAGE=... OLD_BIN=... NEW_BIN=... FAULTLAB=... OUT=... scripts/audit10-upgrade-check.sh
set -euo pipefail
umask 077
: "${PG_CONTAINER:?}" "${PG_PORT:?}" "${IMAGE:?}" "${OLD_BIN:?}" "${NEW_BIN:?}" "${FAULTLAB:?}" "${OUT:?}"
mkdir -p "$OUT"
DB="up_$(date +%s)_$RANDOM"; PORT=28101; fails=0
psql_() { docker exec "$PG_CONTAINER" psql -q -At -U postgres -v ON_ERROR_STOP=1 "$@"; }
say() { printf '%s %s\n' "$(date -u +%H:%M:%S)" "$*" | tee -a "$OUT/upgrade.log"; }
check() { if eval "$2"; then say "PASS  $1"; else say "FAIL  $1"; fails=$((fails + 1)); fi; }
cleanup() { docker rm -f fl-up >/dev/null 2>&1; psql_ -c "DROP DATABASE IF EXISTS $DB WITH (FORCE)" >/dev/null 2>&1; }
trap cleanup EXIT

start() { # label binary
  docker rm -f fl-up >/dev/null 2>&1
  docker run -d --name fl-up --read-only --user 10001:10001 --cap-drop ALL --security-opt no-new-privileges --memory 768m \
    --tmpfs /tmp:rw,nosuid,nodev,size=128m,mode=1777 --add-host host.docker.internal:host-gateway --mount "type=bind,src=$2,dst=/srv/ruxbase,readonly" \
    -p 127.0.0.1:$PORT:8090 -e "DATABASE_URL=postgres://ruxbase_app@host.docker.internal:$PG_PORT/$DB?sslmode=disable" -e RUXBASE_DB_MAX_CONNS=10 \
    --entrypoint /srv/ruxbase "$IMAGE" serve --dev=false --dir=/tmp/ruxbase-data --http=0.0.0.0:8090 >/dev/null || { printf '%s\tlaunch\tfailed\n' "$1" >>"$OUT/startup-status.tsv"; return 1; }
  printf '%s\tlaunch\tpass\n' "$1" >>"$OUT/startup-status.tsv"
  local status
  for _ in $(seq 1 120); do
    status=$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' fl-up 2>/dev/null) || { printf '%s\tready\tmissing\n' "$1" >>"$OUT/startup-status.tsv"; return 1; }
    case "$status" in
      exited\ *|dead\ *|created\ *) printf '%s\tready\t%s\n' "$1" "$status" >>"$OUT/startup-status.tsv"; return 1 ;;
    esac
    if curl --max-time 2 -fsS "http://127.0.0.1:$PORT/api/health?ready" >/dev/null 2>&1; then printf '%s\tready\tpass\n' "$1" >>"$OUT/startup-status.tsv"; say "$1 ready"; return 0; fi
    sleep .5
  done
  printf '%s\tready\ttimeout\n' "$1" >>"$OUT/startup-status.tsv"
  say "$1 NOT READY"; return 1
}
api() { curl -fsS -H 'Content-Type: application/json' "$@"; }
xid0_rows() { psql_ -d "$DB" -c "SELECT count(*) FROM public._realtime_events WHERE commit_xid = '0'::xid8"; }
fenced_rows() { psql_ -d "$DB" -c "SELECT count(*) FROM public._realtime_events WHERE commit_xid > '0'::xid8"; }
journal_rows() { psql_ -d "$DB" -c "SELECT count(*) FROM public._realtime_events WHERE source='hooks'"; }
frames() { "$FAULTLAB" sse -base "http://127.0.0.1:$PORT" -collection up_items "$@"; }
create() { api -X POST "http://127.0.0.1:$PORT/api/collections/up_items/records" -d "{\"title\":\"$1\"}" | jq -er '.id | strings | select(length > 0)'; }

# The exact expected record and action must be present, not just an arbitrary frame.
has_create_frame() {
  jq -e -s --arg id "$2" 'any(.[]; .event == "up_items" and ((.data | fromjson?) | .action == "create" and .record.id == $id))' "$1" >/dev/null
}
# An explicit resync is not completion: compare the complete REST baseline to
# an independent inventory of the bounded upgrade fixture.
verify_resync_baseline() {
  local expected actual page
  expected=$(psql_ -d "$DB" -c "SELECT coalesce(json_agg(json_build_object('id', id, 'title', title) ORDER BY id), '[]'::json) FROM public.up_items") || return 1
  page=$(api "http://127.0.0.1:$PORT/api/collections/up_items/records?page=1&perPage=100&sort=id") || return 1
  actual=$(jq -ce 'select(.page == 1 and .totalPages == 1 and .totalItems == (.items | length)) | [.items[] | {id,title}]' <<<"$page") || return 1
  jq -en --argjson expected "$expected" --argjson actual "$actual" --arg id "$1" '
    ($expected | sort_by(.id)) == ($actual | sort_by(.id))
    and any($actual[]; .id == $id)
  ' >/dev/null
}
verify_legacy_resume() {
  if jq -e -s 'any(.[]; .event == "PB_RESYNC_REQUIRED")' "$1" >/dev/null; then
    verify_resync_baseline "$2"
  else
    has_create_frame "$1" "$2"
  fi
}

psql_ -c "CREATE DATABASE $DB OWNER ruxbase_app"
psql_ -d "$DB" -c 'CREATE EXTENSION vector; CREATE EXTENSION pgcrypto'

say "== 1. older binary: schema, data and journal rows"
start old "$OLD_BIN" || exit 1
pass=$(openssl rand -hex 12); docker exec fl-up /srv/ruxbase superuser upsert up@example.invalid "$pass" --dir=/tmp/ruxbase-data >/dev/null
tok=$(printf '{"identity":"up@example.invalid","password":"%s"}' "$pass" | api --data-binary @- "http://127.0.0.1:$PORT/api/collections/_superusers/auth-with-password" | jq -er .token)
printf 'Authorization: %s\n' "$tok" | api -H @- -X POST "http://127.0.0.1:$PORT/api/collections" \
  -d '{"name":"up_items","type":"base","listRule":"","viewRule":"","createRule":"","updateRule":"","deleteRule":"","fields":[{"name":"title","type":"text"}]}' >/dev/null
for i in 1 2 3 4 5; do create "old-$i" >/dev/null; done
frames -for 6s >"$OUT/old-frames.jsonl" & fp=$!
sleep 2; create old-live-a >/dev/null; create old-live-b >/dev/null
wait $fp || exit 1
old_cursor=$(jq -rs '[.[]|select(.event=="up_items")|.id]|last // empty' "$OUT/old-frames.jsonl")
[[ -n "$old_cursor" ]] || { say "missing old cursor"; exit 1; }
say "older binary: cursor captured from a live frame: ${old_cursor:-<none>}; journal rows: $(journal_rows)"
check "older binary wrote journal rows and delivered live frames" '[[ -n "$old_cursor" ]] && [[ $(journal_rows) -ge 5 ]]'
old_rows=$(journal_rows)
docker stop -t 5 fl-up >/dev/null

say "== 2. candidate binary migrates the same database"
start new "$NEW_BIN" || exit 1
check "migration 1762500000 applied" '[[ $(psql_ -d "$DB" -c "SELECT count(*) FROM public._migrations WHERE file LIKE '"'"'1762500000%'"'"'") == 1 ]]'
check "journal rows written before the migration are kept with commit_xid 0" '[[ $(xid0_rows) -ge $old_rows ]]'
check "the older data is intact" '[[ $(psql_ -d "$DB" -c "SELECT count(*) FROM public.up_items") == 7 ]]'

say "== 3. legacy cursor against the candidate (resume or explicit resynchronization, never a silent skip)"
before=$(create after-upgrade-1) || exit 1
frames -cursor "$old_cursor" -for 5s >"$OUT/legacy-resume.jsonl" || exit 1
jq -r 'select(.event=="up_items" or .event=="PB_RESYNC_REQUIRED")|"\(.event) \(.id) \(.data)"' "$OUT/legacy-resume.jsonl" | sed -E 's/\{.*"title":"([^"]*)".*/ title=\1/' | tee -a "$OUT/upgrade.log"
check "legacy cursor: exact record replayed or complete resync baseline verified" 'verify_legacy_resume "$OUT/legacy-resume.jsonl" "$before"'
frames -for 5s >"$OUT/new-live.jsonl" & fp=$!
sleep 2; live=$(create new-live-1); wait $fp || exit 1
check "candidate delivers a live frame carrying a journal anchor" 'jq -e -s --arg id "$live" "any(.[]; .event==\"up_items\" and (.id|test(\"_j\\\\.rt\\\\.\")) and (.data|contains(\$id)))" "$OUT/new-live.jsonl" >/dev/null'
check "new journal rows carry a commit fence" '[[ $(fenced_rows) -ge 1 ]]'
docker stop -t 5 fl-up >/dev/null

say "== 4. rollback of the binary: the older binary on the migrated schema"
start old-again "$OLD_BIN" || exit 1
frames -for 5s >"$OUT/old-again-live.jsonl" & fp=$!
sleep 2; live2=$(create old-again-1); wait $fp || exit 1
check "older binary serves writes and live frames on the migrated schema" 'jq -e -s --arg id "$live2" "any(.[]; .event==\"up_items\" and (.data|contains(\$id)))" "$OUT/old-again-live.jsonl" >/dev/null'
docker stop -t 5 fl-up >/dev/null

say "== 5. candidate again"
start new-again "$NEW_BIN" || exit 1
frames -for 5s >"$OUT/new-again-live.jsonl" & fp=$!
sleep 2; live3=$(create new-again-1); wait $fp || exit 1
check "candidate serves live frames again after the rollback" 'jq -e -s --arg id "$live3" "any(.[]; .event==\"up_items\" and (.data|contains(\$id)))" "$OUT/new-again-live.jsonl" >/dev/null'
check "no application errors were logged" '! docker logs fl-up 2>&1 | grep -E "\"level\":\"(ERROR|FATAL)\"|panic:" | head -1 | grep -q .'
say "upgrade check finished: $fails failure(s)"
exit "$fails"
