# ruxbase server image.
#
#   docker build -t ruxbase:local .
#   docker run --rm -p 8090:8090 -e DATABASE_URL=postgres://... ruxbase:local
#
# The image includes the Postgres 18 client tools (pg_dump/pg_restore) used by the backups
# and the PocketBase importer (ruxbase-import, see docs/MIGRATING.md).
#
# The server runs as the non-root user "ruxbase" (uid/gid 10001), so a bind mounted
# data directory must be writable by it (eg. chown -R 10001:10001 ./ruxbase_data).
#
# The base images are pinned by digest (updated by Dependabot).

FROM golang:1.27.4-trixie@sha256:430985542100b871e108ccc00e8dcc5eef08ca14ee5825e98ebf563d8ffec4ee AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o /out/ruxbase ./examples/base \
    && CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o /out/ruxbase-import ./cmd/ruxbase-import

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

# Distribution builds pass manifest-derived labels (see the release process).
# Local builds need no arguments; both binaries read the embedded manifest.
ARG VERSION
ARG RUXBASE_BASE_VERSION
ARG RUXBASE_MAINTENANCE_REVISION
ARG RUXBASE_UPSTREAM_VERSION
ARG RUXBASE_SOURCE_REVISION

LABEL org.opencontainers.image.title="Ruxbase" \
      org.opencontainers.image.source="https://github.com/AbdullahZaher/ruxbase" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${RUXBASE_SOURCE_REVISION}" \
      io.ruxbase.base-version="${RUXBASE_BASE_VERSION}" \
      io.ruxbase.maintenance-revision="${RUXBASE_MAINTENANCE_REVISION}" \
      io.ruxbase.upstream.pocketbase.version="${RUXBASE_UPSTREAM_VERSION}"

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates postgresql-common \
    && /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y \
    && apt-get install -y --no-install-recommends postgresql-client-18 \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid 10001 ruxbase \
    && useradd --system --uid 10001 --gid ruxbase --home-dir /app --shell /usr/sbin/nologin ruxbase \
    && mkdir -p /app/ruxbase_data \
    && chown -R ruxbase:ruxbase /app

ENV RUXBASE_PG_DUMP=/usr/lib/postgresql/18/bin/pg_dump \
    RUXBASE_PG_RESTORE=/usr/lib/postgresql/18/bin/pg_restore

COPY --from=build /out/ruxbase /out/ruxbase-import /usr/local/bin/
COPY LICENSE.md NOTICE.md /usr/share/doc/ruxbase/
COPY THIRD-PARTY-LICENSES/ /usr/share/doc/ruxbase/THIRD-PARTY-LICENSES/

WORKDIR /app

USER 10001:10001

EXPOSE 8090

ENTRYPOINT ["ruxbase"]
CMD ["serve", "--http=0.0.0.0:8090", "--dir=/app/ruxbase_data"]
