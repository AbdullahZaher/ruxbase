# NOTICE

**ruxbase** is a fork of [PocketBase](https://ganigeorgiev.com/pocketbase/pocketbase)
(historical ancestry v0.40.6 commit `9d281cc`, selectively synchronized through
v0.42.3 commit `c5003ce`), created and maintained by Gani Georgiev and its
contributors under the MIT License. The original copyright and license are kept
unchanged in [`LICENSE.md`](LICENSE.md).

ruxbase is an independent project. It is not affiliated with, endorsed by, or
supported by PocketBase or its author. Please do not report ruxbase issues to
the PocketBase project.

## What changes in this fork

- PostgreSQL 17+ is the only supported database. SQLite is removed from the main
  binary; it is used only by the separate `ruxbase-import` tool to read existing
  PocketBase data.
- Horizontal scaling (multiple instances sharing one database), API rules
  compiled to Postgres row level security, realtime through logical replication,
  an embedded Postgres for development, a vector field type (pgvector) and a
  built-in MCP server.
- The binary is named `ruxbase`, the Go module is
  `github.com/AbdullahZaher/ruxbase` and the default data directory is
  `ruxbase_data`.

The REST API and the official PocketBase SDKs are kept compatible.

PocketBase is the sole ongoing upstream for Ruxbase. The historical Git
ancestry reference is v0.40.6 (commit `9d281ccaba65f2686eb7b0b614ccda72d1116a1b`),
verified on canonical `main` through [Ruxbase PR #33](https://github.com/ruxbase/ruxbase/pull/33),
and selective synchronization is tracked through v0.42.3 (`c5003ce63deee71cc6821f338f0d4e1994b3db40`).
See [UPSTREAM.md](UPSTREAM.md) for the verification and selective-port policy.
All applicable inherited copyright and license notices must be retained.

## Bundled component notices

- The server embeds the Remix Icon 4.6.0 font. Its Apache 2.0 license is in
  `THIRD-PARTY-LICENSES/remixicon/4.6.0/LICENSE`, copied from the npm package
  whose font matches the embedded file. [Remix Icon package](https://www.npmjs.com/package/remixicon/v/4.6.0)
- The server embeds TinyMCE 6.8.6 editor assets. Its MIT license and upstream
  third-party notices are in `THIRD-PARTY-LICENSES/tinymce/6.8.6/`, copied from
  the [TinyMCE npm package](https://www.npmjs.com/package/tinymce/v/6.8.6).
  The inherited TinyMCE distribution includes modified assets.
- The standalone importer links `modernc.org/sqlite` v1.64.0. Its BSD 3-Clause
  license and upstream third-party notices are in
  `THIRD-PARTY-LICENSES/modernc-sqlite/v1.64.0/`, copied from the pinned Go
  module. [SQLite Go module](https://pkg.go.dev/modernc.org/sqlite@v1.64.0)

- The dashboard also embeds Leaflet, the PocketBase JavaScript SDK, uPlot,
  PrismJS, Shablon and the IBM Plex fonts. Their licenses are in
  `THIRD-PARTY-LICENSES/dashboard/`, copied from their npm packages.
- The licenses of the Go standard library and of the Go modules linked into the
  release binaries are in `THIRD-PARTY-LICENSES/go/`
  (`scripts/collect_third_party_licenses.py`). This includes its attribution of the ported
  .NET and Go code and the Unicode license
  for the character tables generated into `github.com/dlclark/regexp2`.

The server and importer archives include their respective notices. The runtime
container includes both binaries and both sets of notices.
