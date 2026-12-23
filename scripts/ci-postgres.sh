#!/usr/bin/env bash
# Start a disposable CI PostgreSQL on port 5432 and prepare the test databases.
# Usage: ci-postgres.sh <major> [client-tools]. Needs PGPASSWORD and APP_PASSWORD.
set -euo pipefail

major=${1:?postgres major version}

# GitHub Actions services can't pass -c flags to postgres
docker run -d --name ruxbase_ci -p 5432:5432 -e POSTGRES_PASSWORD="$PGPASSWORD" \
  "pgvector/pgvector:0.8.7-pg${major}-trixie" \
  postgres -c wal_level=logical -c max_replication_slots=10 \
  -c max_wal_senders=10 -c max_slot_wal_keep_size=1GB
# check over TCP: the temporary server of the first initialization listens on the socket only
for _ in $(seq 1 90); do
  docker exec ruxbase_ci pg_isready -h 127.0.0.1 -U postgres -q && break
  sleep 1
done
docker exec ruxbase_ci pg_isready -h 127.0.0.1 -U postgres

docker cp "$(dirname "$0")/ci-db-setup.sql" ruxbase_ci:/tmp/ci-db-setup.sql
docker exec ruxbase_ci psql -U postgres -v ON_ERROR_STOP=1 -v app_password="$APP_PASSWORD" -f /tmp/ci-db-setup.sql
docker exec -i ruxbase_ci psql -U postgres -v ON_ERROR_STOP=1 <<'SQL'
CREATE ROLE ruxbase_ci_wal LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD 'ci-ruxbase-wal';
SQL

if [[ "${2:-}" == client-tools ]]; then
  # pg_dump/pg_restore for the backups, same or newer major version than the server
  sudo apt-get update
  sudo apt-get install -y --no-install-recommends postgresql-common
  sudo /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
  sudo apt-get install -y --no-install-recommends postgresql-client-18
  {
    echo "RUXBASE_PG_DUMP=/usr/lib/postgresql/18/bin/pg_dump"
    echo "RUXBASE_PG_RESTORE=/usr/lib/postgresql/18/bin/pg_restore"
  } >> "$GITHUB_ENV"
fi
