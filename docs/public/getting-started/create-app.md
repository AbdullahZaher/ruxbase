---
title: Create an application
description: Generate a runnable Ruxbase React or Next.js frontend with a safe local proxy and a black-and-white starter UI.
---

> Development documentation. These examples target a disposable local Ruxbase backend, not a certified production release.

## From an empty backend to two synchronized windows

1. Start the backend from the repository root: the [Docker Compose Quickstart](/ruxbase/getting-started/quickstart/), or [development mode](/ruxbase/getting-started/development/) with `go run ./examples/base serve --dev`.
2. Open http://127.0.0.1:8090/_/, create the administrator with the [setup link from the server log](/ruxbase/getting-started/quickstart/), then create the `posts` collection with its rules and one ordinary user in `users` as described in [Example app](/ruxbase/integrations/example-app/).
3. Check the setup with `node scripts/ruxbase-doctor.mjs --json`.
4. [Generate a project](#generate-a-project), run `npm ci` and `npm run dev` in it.
5. Open the app in two browser windows and sign in as the ordinary user in both. Each window keeps its own in-memory session, and drafts are visible only to their author.
6. Create a draft in one window. It appears in the other without a refresh.

What the checks cover:

| Command | Checks | Does not check |
| --- | --- | --- |
| `node scripts/ruxbase-doctor.mjs` | A local server is ready and a guest can call the `posts` list endpoint | Rules, user accounts, realtime, production settings |
| `ruxbase check` | Database connection, PostgreSQL version, extensions and migration status | The running HTTP server or your collections |
| `ruxbase deploy` | Prints deployment guidance | It deploys nothing and verifies nothing |

## How the post list stays current

Both starters use the same `src/liveList.js`. It reloads the 20 newest posts that the signed-in user may read whenever a record event arrives, after every reconnect and on `PB_RESYNC_REQUIRED`, with one request at a time. Signing in or out clears the list before the next identity's records are loaded. If the realtime connection fails or does not open within 1.5 seconds, the page still loads, and after a failure **Refresh** reconnects. The server sends no event to a user who has just lost access to a record, for example when its author unpublishes it, so such a post can stay on screen until the next event, reconnect or **Refresh**. A password change or other revocation ends the session at the next request: the list is cleared and the page returns to the signed-out state. While signed in, the page also reloads the list once a minute, so an idle window notices within about that time (longer if the browser throttles a background tab). It does not keep a full local copy; for that see the [realtime migration guide](https://github.com/ruxbase/ruxbase/blob/main/docs/REALTIME-MIGRATION.md).

## Where to look in the dashboard

The dashboard at `/_/` already has a collections overview with an entity diagram, per-collection **API Preview** examples, **Backups** (including schedules), **Crons** and **Operations**. Scheduled backups are configured only in Backups; do not add a second job for them.

## Generate a project

Start the [Ruxbase Docker Compose Quickstart](/ruxbase/getting-started/quickstart/) first (API on `127.0.0.1:8090`), and configure the `posts` collection and ordinary users in [Example app](/ruxbase/integrations/example-app/).

The checked-in generator copies complete source templates. It does not execute generated code, access a database, require an AI account, or invent credentials. It refuses an existing destination or unsafe npm project name.

**React + Vite:**

```sh
node scripts/create-ruxbase-app.mjs react my-react-app
cd my-react-app
npm ci
npm run dev
```

Open http://127.0.0.1:5173. The Vite development server forwards same-origin `/api` to the local Ruxbase backend. The React starter uses an in-memory SDK auth store and a simple login/draft/list flow.

**Next.js App Router:**

```sh
node scripts/create-ruxbase-app.mjs nextjs my-next-app
cd my-next-app
npm ci
npm run dev
```

Open http://127.0.0.1:3000. The Next.js configuration proxies `/api` through a server-side rewrite to the trusted backend origin. The example uses a client component (not an authenticated server component) and does not share user auth between SSR requests.

Both starters use `pocketbase@0.28.1`, sample posts owner rules, the approved Ruxbase black/white SVG master assets, a true-black dark theme and a white light theme. No database URL, superuser token or password is embedded in the frontend.

## Run both services with Docker Compose

For an in-repository Docker developer environment, use the root backend stack plus the selected starter overlay from **repository root**:

React:
```sh
docker compose --env-file .env.quickstart -f compose.yaml -f starters/react/compose.yaml up -d --build --wait react
```

Next.js:
```sh
docker compose --env-file .env.quickstart -f compose.yaml -f starters/nextjs/compose.yaml up -d --build --wait nextjs
```

The overlays require the root checked-out Ruxbase source and are **not** standalone generated project Compose files. Generated applications run with npm against the already-started backend. All published host ports are bound to loopback; PostgreSQL remains private.

## Reproducible project builds and protected server sessions

Both starter templates include exact `package-lock.json` dependency graphs with integrity data. The generator copies the lockfile and renames its root package consistently. Run `npm ci` instead of resolving new versions with `npm install`. CI exercises the generated project, real Ruxbase/PostgreSQL and Chromium.

Next.js includes a **separate protected server session example** with routes `/api/session/login`, `/api/session/me`, `/api/session/posts`, `/api/session/logout` and the authenticated server-rendered `/protected` page. It uses HttpOnly cookies, a fresh SDK instance per request, backend auth-refresh validation and explicit same-origin JSON mutation checks. For real security boundaries and limitations see [protected Next.js sessions](/ruxbase/tutorials/nextjs-protected-sessions/).

For safe CLI flags, machine-readable output, setup checks and the opt-in AI evaluation see [Developer tooling](/ruxbase/getting-started/developer-tooling/).

## What to do when setup fails

| Error | Check |
| --- | --- |
| Backend not connected or 502 | Verify `docker compose --env-file .env.quickstart ps` and `curl 'http://127.0.0.1:8090/api/health?ready'`. |
| Posts collection missing (404) | Create `posts` and the documented list/view/create ownership rules before running the app. |
| Login rejected (400) | Use an ordinary `users` auth account; never an administrator token in browser JavaScript. |
| Port already in use | Stop old dev servers or change host port mapping. |
| App runs but drafts hidden | Recheck the `author` relation, published flag and owner rules. |
| "Your session is no longer valid" | The token expired or was revoked. Sign in again. The token is kept in memory only, so reloading the page also signs you out. |
| "Live updates are off" | Check that `/api/realtime` reaches the backend through your proxy, then use **Refresh**. |
| Next.js rewrite fails | Set `RUXBASE_INTERNAL_URL` only to the trusted backend origin; do not use a request-controlled URL. |

## For AI development tools

Use the deterministic tool command rather than asking an AI assistant to invent integration APIs:

```text
Read https://ruxbase.github.io/ruxbase/llms-integrations.txt and the current repo docs.
Generate a React or Next.js project using scripts/create-ruxbase-app.mjs.
Start Ruxbase separately with the documented Docker Compose Quickstart.
Use the ordinary users/posts example schema, not a superuser client.
Build the generated app and verify /api/health and owner-only draft access.
Do not claim production readiness or real user session security from this starter.
```

See the checked-in [AI project tasks](https://github.com/ruxbase/ruxbase/blob/main/starters/ai-tasks.json) and [Developer Experience delivery status](https://github.com/ruxbase/ruxbase/blob/main/docs/architecture/developer-experience-status.md). The CI tests deterministically generated project build, browser login, draft isolation, theme rendering and API proxy integration using a disposable Ruxbase/PostgreSQL setup. It is an executable scaffold acceptance proxy, **not** a measurement of open-ended LLM answer quality or tool-use reliability.
