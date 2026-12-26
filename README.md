<p align="center">
    <img src="assets/brand/ruxbase.png" alt="Ruxbase" width="320" />
</p>

<p align="center">
  <a href="https://github.com/ruxbase/ruxbase/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/ruxbase/ruxbase/actions/workflows/ci.yml/badge.svg?branch=main" /></a>
  <a href="LICENSE.md"><img alt="MIT License" src="https://img.shields.io/badge/license-MIT-blue" /></a>
  <a href="https://ruxbase.github.io/ruxbase/">Documentation</a>
  · <a href="https://ruxbase.github.io/ruxbase/getting-started/quickstart/">Quickstart</a>
  · <a href="https://ruxbase.github.io/ruxbase/reference/api/">API Reference</a>
  · <a href="https://github.com/ruxbase/ruxbase/releases">Releases</a>
  · <a href="UPSTREAM.md">Upstream policy</a>
  · <a href="docs/COMPATIBILITY.md">Compatibility</a>
</p>

# Ruxbase — Self-hosted PostgreSQL backend for Go and JavaScript

**Ruxbase is an open-source backend as a service (BaaS) that runs as one Go application with PostgreSQL.** Define a collection in the built-in admin dashboard, set access rules and query records over REST. The same app handles authentication, file storage and realtime updates.

[Run locally](#quickstart-with-docker-compose) · [Explore features](#current-capabilities) · [Compare performance](#benchmarks) · [Build with AI](#ai-and-api-reference) · [Migrate from PocketBase](#migrating-from-pocketbase)

> **Development preview.** The Docker quickstart is for local use. Review the [deployment constraints](docs/OPERATIONS.md) before planning a production rollout.

## What is Ruxbase?

Choose Ruxbase if you want a collection-based API and admin UI while keeping your data in PostgreSQL 17 or later. Start with two containers using [Docker Compose](compose.yaml). For a larger deployment, [run multiple application instances](docs/CLUSTER.md) behind a load balancer.

- **Building a web app?** Start with [React or Next.js](#create-a-react-or-nextjs-project) and use the [REST API](https://ruxbase.github.io/ruxbase/reference/api/) from any HTTP client.
- **Building search?** Combine [PostgreSQL full-text search](docs/SEARCH.md) with [pgvector similarity search](docs/VECTOR.md).
- **Extending the backend?** Add a [Go route](#use-as-a-go-framework) or write [JavaScript hooks](https://ruxbase.github.io/ruxbase/extend-js/overview/).

### How does Ruxbase compare with PocketBase and Supabase?

Ruxbase adapts PocketBase’s Go application and collection model to PostgreSQL in place of SQLite. Check the [upstream lock](UPSTREAM.lock.json) for the tracked revision and the [compatibility guide](docs/COMPATIBILITY.md) for API and SDK differences.

If you are evaluating a self-hosted Supabase alternative, compare the [service layouts and measured workloads](#benchmarks). Ruxbase exposes a collection API, so an existing Supabase client needs integration changes.

## Quickstart with Docker Compose

Use a fresh checkout and Docker Compose v2 to run Ruxbase with PostgreSQL 18 and pgvector locally. In a fresh directory without an existing `.env.quickstart`, generate a private random password and start the services.

```sh
umask 077
printf 'POSTGRES_USER=ruxbase_local\nPOSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 24)" > .env.quickstart
docker compose --env-file .env.quickstart up -d --build --wait
```

Create the first superuser with the one-time `/_/#/pbinstall/...` link from `docker compose --env-file .env.quickstart logs ruxbase` (it points at `127.0.0.1:8090`). The app binds to host loopback and PostgreSQL is private to the Compose network. See [Quickstart](https://ruxbase.github.io/ruxbase/getting-started/quickstart/) for persistence, cleanup, troubleshooting and the Go + embedded PostgreSQL alternative. This local development stack is not production-certified.

## Read-only local developer diagnostic

```sh
node scripts/ruxbase-doctor.mjs --json
```

Checks local Ruxbase readiness and `posts` accessibility (not rules, accounts or realtime; `ruxbase check` covers the database, and `ruxbase deploy` only prints guidance) without starting containers, requiring credentials, changing application state or contacting external URLs. See the [developer tooling guide](https://ruxbase.github.io/ruxbase/getting-started/developer-tooling/).

## Create a React or Next.js project

Use the two [tested starter templates](https://ruxbase.github.io/ruxbase/getting-started/create-app/) or generate a copy from the repository root:

```sh
node scripts/create-ruxbase-app.mjs react my-react-app
node scripts/create-ruxbase-app.mjs nextjs my-next-app
```

For one path from an empty backend to two synchronized browser windows, follow [Create an application](https://ruxbase.github.io/ruxbase/getting-started/create-app/) ([source](docs/public/getting-started/create-app.md)). Start Ruxbase first using the above Docker Compose Quickstart, then run `npm ci && npm run dev` in the generated project. The starter source is in `starters/react/` and `starters/nextjs/` with Compose overlays for in-repository development. Both use the SDK as an ordinary user and the approved monochrome Ruxbase identity. The templates and generator are development examples, not certified production applications.

Developer tooling delivery and exact-commit verification are documented in the [Developer Experience status report](docs/architecture/developer-experience-status.md). This completed documentation/tooling scope does not certify the broader Wave 04 milestone or a production release.

## Benchmarks

In a November 2026 public API benchmark run with a clean harness source revision (`66d34926`; the measured images were built from `feaa7451`, see the configuration notes), three Ruxbase nodes handled **7,347 inserts/s** at concurrency 200, **5.36×** the **1,372 inserts/s** of Supabase Self-Hosted v0.8.4 in its default configuration. Each stack had 5 CPUs and 6 GiB of RAM. A single Ruxbase instance handled 4,707 inserts/s under the same limits.

![Insert and mixed read throughput at concurrency 200, Ruxbase compared with default-configured Supabase Self-Hosted](assets/benchmarks/ruxbase-throughput.svg)

At concurrency 200, three Ruxbase nodes also served 6,543 mixed reads/s, compared with 1,940 reads/s for default-configured Supabase. The table lists the p95 latency for both concurrency levels.

<details>
<summary>View p95 latency by workload</summary>

![P95 latency at concurrency 200, Ruxbase compared with default-configured Supabase Self-Hosted](assets/benchmarks/ruxbase-latency.svg)

</details>

| Stack | Concurrency | Inserts/s ↑ | Reads/s ↑ | Insert p95 (ms) ↓ | Read p95 (ms) ↓ |
|---|---:|---:|---:|---:|---:|
| Ruxbase (3 nodes) | 200 | 7,347.26 | 6,542.97 | 65.44 | 72.38 |
| Ruxbase (1 node) | 200 | 4,707.24 | 5,618.25 | 102.57 | 96.82 |
| Supabase Self-Hosted (default) | 200 | 1,371.71 | 1,939.66 | 251.58 | 121.60 |
| Ruxbase (3 nodes) | 50 | 7,135.85 | 5,141.56 | 30.26 | 35.72 |
| Ruxbase (1 node) | 50 | 4,809.43 | 6,248.65 | 25.77 | 21.48 |
| Supabase Self-Hosted (default) | 50 | 1,860.71 | 1,969.38 | 63.23 | 63.38 |

Supplementary, not used for headline claims: a tuned Supabase configuration moved CPU from the database (1.75 to 1.25 CPUs) to PostgREST (1.0 to 2.0 CPUs) within the same budget. Its harness run recorded uncommitted source changes (`sourceClean=false`) that cannot be traced to the measured source, so these numbers are excluded from the comparison above. The tuned run showed Supabase with lower p95 read latency than three Ruxbase nodes: 63.27 ms versus 72.38 ms at concurrency 200, and 16.50 ms versus 35.72 ms at concurrency 50.

| Stack (tuned, `sourceClean=false`, supplementary) | Concurrency | Inserts/s | Reads/s | Insert p95 (ms) | Read p95 (ms) |
|---|---:|---:|---:|---:|---:|
| Supabase Self-Hosted (tuned) | 200 | 2,822.51 | 3,478.11 | 124.66 | 63.27 |
| Supabase Self-Hosted (tuned) | 50 | 3,468.14 | 3,538.64 | 16.63 | 16.50 |

**Configuration differences and limits.**

- Ruxbase ran from harness source `66d34926`. The containers used image `ruxbase:qual-feaa7451`, built from commit `feaa7451`. Relative to the harness source `66d34926`, that commit removes 39 lines from `ruxbase.go` and `ruxbase_test.go`: two accessor methods (`DatabaseURL`, `LogsDatabaseURL`) that forward database URLs to the restore command, and a test for them. The benchmark measured REST reads and writes. Supabase Self-Hosted v0.8.4 ran its default Compose distribution with the Envoy gateway; the three-node Ruxbase setup also used Envoy.
- PostgreSQL settings were not equalized. Ruxbase used `shared_buffers=1GB` and `max_connections=400`; default Supabase used `shared_buffers=128MB` and `max_connections=100`. Both stacks had the same CPU and memory ceilings.
- The load generator ran on the same 6-vCPU host as the stacks under test, so it competed for CPU with the systems being measured.
- Reads split evenly between key lookups and filtered, sorted lists. Inserts returned the full record. Each cell averages three 20-second trials with 10,000 seed records after a 5-second warmup. All trials reported zero request errors.
- The runs cover unauthenticated public access on November 22, 2026. They were a single campaign, have not been repeated on later revisions, and have not been independently reproduced.

These measurements do not establish current release performance, authenticated workloads, sustained capacity, behavior at other concurrency levels, or a ranking against other platforms.

[Method and configuration](docs/architecture/W11-06-MATCHED-SUPABASE-BENCHMARK.md) · [Raw trials, default Supabase](bench/results/20261122-122216-matched-supabase.jsonl) · [Raw trials, tuned Supabase (`sourceClean=false`)](bench/results/20261122-124102-matched-supabase-tuned.jsonl)

[Benchmark methodology and limitations](docs/BENCHMARKS.md) · [Ongoing benchmark development](https://github.com/ruxbase/benchmarks)

## AI and API reference

For coding assistants, begin with the [documentation index](https://ruxbase.github.io/ruxbase/llms.txt). Use the [integration guide](https://ruxbase.github.io/ruxbase/llms-integrations.txt) for client examples and the [OpenAPI contract](https://ruxbase.github.io/ruxbase/openapi.json) for request and response shapes. Check [API coverage](https://ruxbase.github.io/ruxbase/api-coverage.json) before generating a client.

To connect an AI tool to collection data, review the opt-in [Model Context Protocol (MCP) server](docs/MCP.md) and the collection access rules. Reading the documentation requires no server access.

## Documentation

**Engineering direction:** [12-wave Master Roadmap](MASTER-ROADMAP.md) · [Evidence-based Master Checklist](MASTER-CHECKLIST.md) · [AI execution and handoff protocol](docs/roadmap/AI-EXECUTION-PROTOCOL.md). These repository files are planning/coordination references, not evidence of production certification.

[SDKs and integrations](https://ruxbase.github.io/ruxbase/integrations/overview/) — [JavaScript](https://ruxbase.github.io/ruxbase/integrations/javascript/), [REST](https://ruxbase.github.io/ruxbase/integrations/rest/), [integration context for AI](https://ruxbase.github.io/ruxbase/llms-integrations.txt).

The [public documentation](https://ruxbase.github.io/ruxbase/) describes the published development snapshot; it is not a stable release. Check [build identity](https://ruxbase.github.io/ruxbase/version.json) against your checkout before relying on version-specific behavior.

- [Quickstart](https://ruxbase.github.io/ruxbase/getting-started/quickstart/) and [API reference](https://ruxbase.github.io/ruxbase/reference/api/)
- [Using Ruxbase with AI](https://ruxbase.github.io/ruxbase/ai/using-ruxbase-with-ai/) — [llms.txt](https://ruxbase.github.io/ruxbase/llms.txt) and [full Markdown context](https://ruxbase.github.io/ruxbase/llms-full.txt)
- [OpenAPI](https://ruxbase.github.io/ruxbase/openapi.json), [API coverage](https://ruxbase.github.io/ruxbase/api-coverage.json), [feature manifest](https://ruxbase.github.io/ruxbase/feature-manifest.json), [CLI reference](https://ruxbase.github.io/ruxbase/cli-reference.json), and [configuration reference](https://ruxbase.github.io/ruxbase/configuration-reference.json)

The checked-out sources and tests remain authoritative when they differ from a previously published snapshot. API contracts are scoped, and MCP is documented separately.

For application design and server extensions, see [core concepts](https://ruxbase.github.io/ruxbase/concepts/collections/), [local tutorial](https://ruxbase.github.io/ruxbase/tutorials/posts-app/), [Go extensions](https://ruxbase.github.io/ruxbase/extend-go/overview/) and [JavaScript extensions](https://ruxbase.github.io/ruxbase/extend-js/overview/).

## Current capabilities

| Capability | Description |
| --- | --- |
| Data API | Collection-based REST API, filtering and relations |
| Authentication | PocketBase-compatible authentication and auth collections |
| Administration | Integrated dashboard for data, users and configuration |
| PostgreSQL | PostgreSQL 17+, connection pooling and SQL tooling |
| Clustering | Multiple instances behind a load balancer, coordinated through PostgreSQL ([guide](docs/CLUSTER.md)) |
| Authorization | Collection API rules and supported PostgreSQL RLS policy compilation ([scope and limitations](docs/RLS.md)) |
| Realtime | SSE with an optional PostgreSQL logical replication source ([guide](docs/REALTIME.md)) |
| Search | Full-text search and pgvector similarity search ([text](docs/SEARCH.md), [vector](docs/VECTOR.md)) |
| File storage | Local and S3-compatible storage |
| AI integration | Built-in, opt-in MCP server using collection API rules ([guide](docs/MCP.md)) |
| Extensibility | Go framework, JavaScript hooks, custom routes and migrations |
| Development | Embedded PostgreSQL for local development ([guide](docs/DEV.md)) |
| Operations | Readiness checks, connection pools, logical backups and restore tooling ([guide](docs/OPERATIONS.md)) |

The server is built as a single Go binary, with PostgreSQL as an external
service in normal deployments. SQLite is reserved for the separate import
tool. Compatibility with the official [JavaScript](https://github.com/pocketbase/js-sdk)
and [Dart](https://github.com/pocketbase/dart-sdk) SDKs is a goal bounded by the
documented contracts and tested behavior; see [compatibility](docs/COMPATIBILITY.md).

## Project direction

The roadmap prioritizes secure PostgreSQL-native data access, consistent
authorization, safer schema migration, durable background jobs, expanded
realtime, improved developer tooling and simpler self-hosted operations.
Multi-project administration and additional AI capabilities are future
directions, not claims of implemented functionality.

Ruxbase is under active development. Do not treat a passing CI run as a
production security or reliability certification. Review the documented RLS,
cluster, realtime and recovery constraints before deploying sensitive workloads.

## Other ways to run Ruxbase

### Docker

```sh
docker build -t ruxbase .

docker run -d -p 8090:8090 \
  -e DATABASE_URL="postgres://user:pass@db-host:5432/ruxbase" \
  -v ruxbase_data:/app/ruxbase_data \
  ruxbase
```

To create the first superuser, open the `/_/#/pbinstall/...` link printed in
`docker logs` of the container (use the port you published). The image
includes the Postgres client tools for the backups and the `ruxbase-import`
command. The server runs as the non-root user `ruxbase` (uid 10001): a bind
mounted data directory must be writable by it.

### Binary

Release archives are provided for Linux (amd64, arm64, armv7, ppc64le, s390x), macOS and Windows (amd64, arm64). Download the archive for your platform from the [latest release](https://github.com/ruxbase/ruxbase/releases/latest) and follow [release verification](.github/SECURITY.md#verifying-a-release), or build it from the checked-out source with `go build -o ruxbase ./examples/base`. Then run:

```sh
DATABASE_URL="postgres://user:pass@localhost:5432/ruxbase" ./ruxbase serve
```

To upgrade, read the release notes, take a backup, stop all instances and start
them with the new version; mixed versions are not supported. Realtime clients
need the [migration guide](docs/REALTIME-MIGRATION.md).

The database needs the `pgcrypto` extension (and `vector` for vector
fields). The Docker and binary commands above illustrate **development or
legacy auto-bootstrap**, not a production least-privilege deployment. In the
legacy path, creating RLS roles may require elevated provisioning authority;
this is **not** a reason to grant `CREATEROLE`, `SUPERUSER`, `BYPASSRLS`
or database/object ownership to the restricted serving role.

For separated-role deployments, an authorized operator must prepare roles,
extensions and schema outside the serving process, then validate the proposed
runtime identity and reviewed grants before admitting traffic. See the
[RLS role boundaries](docs/RLS.md), [Wave 01 operator runbook](docs/architecture/W01-M01-PROVISIONING-READINESS.md)
and [release-gate decision](docs/architecture/W11-08-PRODUCTION-GO-NOGO.md).
Target-environment qualification (`W01-M01-08`) remains open; these quick
start examples do not authorize production serving.

### Development

```sh
./ruxbase serve --dev
```

Without a `DATABASE_URL`, the dev mode downloads and starts an embedded Postgres
in `ruxbase_data/.pg`.

## Migrating from PocketBase

```sh
DATABASE_URL="postgres://..." ruxbase-import -dir ./ruxbase_data ./pb_data
```

The importer is designed to migrate collections, records, settings, logs and files. Its report lists items requiring manual changes, such as SQLite-specific view queries. Validate data integrity, authentication and client compatibility in a disposable staging environment before cutover. See [MIGRATING.md](docs/MIGRATING.md).

## Use as a Go framework

Ruxbase is a Go library with familiar PocketBase extension APIs (hooks, routes,
migrations and the JS VM plugin), subject to the documented compatibility differences:

```go
package main

import (
    "log"

    "github.com/AbdullahZaher/ruxbase"
    "github.com/AbdullahZaher/ruxbase/core"
)

func main() {
    app := ruxbase.New()

    app.OnServe().BindFunc(func(se *core.ServeEvent) error {
        se.Router.GET("/hello", func(re *core.RequestEvent) error {
            return re.String(200, "Hello world!")
        })

        return se.Next()
    })

    if err := app.Start(); err != nil {
        log.Fatal(err)
    }
}
```

The raw SQL of the hooks and migrations must be Postgres SQL (see
[COMPATIBILITY.md](docs/COMPATIBILITY.md)).

## Development of Ruxbase

```sh
# Postgres 18 + pgvector for development (credentials in .env)
docker compose -f docker-compose.dev.yml up -d

# the test suite (RUXBASE_TEST_URL is the template database of the tests)
RUXBASE_TEST_URL="postgres://user:pass@localhost:5433/ruxbase_test" go test ./...

# the JS SDK compatibility tests against a server built from the sources
DATABASE_URL="postgres://..." ./scripts/sdk-test.sh

# the dashboard UI (Node 25+)
npm --prefix ui ci && npm --prefix ui run build
```

## Upstream and contributing

PocketBase is the only ongoing upstream. The reference tag and commit, integration status and review requirements are tracked in [UPSTREAM.lock.json](UPSTREAM.lock.json). Changes are selectively reviewed and adapted to PostgreSQL before integration; automatic upstream merges are not supported. See [UPSTREAM.md](UPSTREAM.md), [CONTRIBUTING.md](CONTRIBUTING.md) and the [ancestry recovery runbook](docs/UPSTREAM-ANCESTRY.md).

## License

Ruxbase is distributed under the MIT license, the same as PocketBase. PocketBase
is created and maintained by Gani Georgiev; Ruxbase is not affiliated with the
PocketBase project.
