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

FROM golang:1.27-trixie@sha256:7b072c590a326b9d2a43b165ae247f6e8eafff32e1ad154ab97139e89f053be9 AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=""
ARG RUXBASE_BASE_VERSION=v0.42.3
ARG RUXBASE_UPSTREAM_VERSION=v0.42.3
RUN set -eu; \
    RESOLVED_VERSION="${VERSION}"; \
    if [ -z "${RESOLVED_VERSION}" ] || [ "${RESOLVED_VERSION}" = "dev" ]; then \
        DISPLAY_VER="$(sed -n 's/.*"ruxbase_display_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' upstream/pocketbase.json)"; \
        QUAL_STATUS="$(sed -n 's/.*"release_qualification_status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' upstream/pocketbase.json)"; \
        PUB_VER="$(sed -n 's/.*"published_ruxbase_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' upstream/pocketbase.json)"; \
        if [ "${QUAL_STATUS}" = "published" ] && [ "${PUB_VER}" = "${DISPLAY_VER}" ]; then \
            RESOLVED_VERSION="${DISPLAY_VER}"; \
        else \
            RESOLVED_VERSION="${DISPLAY_VER}-dev"; \
        fi; \
    fi; \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X github.com/AbdullahZaher/ruxbase.Version=${RESOLVED_VERSION} -X github.com/AbdullahZaher/ruxbase/apis.MCPVersion=${RESOLVED_VERSION}" \
        -o /out/ruxbase ./examples/base; \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=${RESOLVED_VERSION} -X main.baseVersion=${RUXBASE_BASE_VERSION} -X main.upstreamBaseline=${RUXBASE_UPSTREAM_VERSION}" \
        -o /out/ruxbase-import ./cmd/ruxbase-import

FROM debian:trixie-slim@sha256:89c1ea91e897f0fe0a3731595330bc45b8bdef4047464a07116f891a94054b31

ARG VERSION=v0.42.3-dev
ARG RUXBASE_BASE_VERSION=v0.42.3
ARG RUXBASE_MAINTENANCE_REVISION=0
ARG RUXBASE_UPSTREAM_VERSION=v0.42.3

LABEL org.opencontainers.image.title="Ruxbase" \
      org.opencontainers.image.source="https://github.com/AbdullahZaher/ruxbase" \
      org.opencontainers.image.version="${VERSION}" \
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
