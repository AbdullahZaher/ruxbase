# Row level security

ruxbase compiles the collection API rules to Postgres row level security (RLS)
policies, so that the same rules apply to the clients connected directly to the
database (BI tools, other services, ETL).

In the **legacy owner-capable/automatic-bootstrap path**, the app connection
may own the tables (or be a superuser) and thus bypass their policies. This
describes that historical compatibility mode, **not** the restricted Wave 01
serving-role contract. A restricted runtime must not own application objects,
hold elevated PostgreSQL attributes or execute provisioning/migrations.
Role creation, migration and approved object ownership belong to separately
authorized operator/migrator identities. This documentation does not establish
production readiness; see [the operator runbook](https://github.com/AbdullahZaher/ruxbase/blob/main/docs/architecture/W01-M01-PROVISIONING-READINESS.md)
and the open `W01-M01-08` qualification gate.

## Roles

The legacy system migration can create three roles if they do not exist (they
are server-wide and shared by all ruxbase databases of the server).
In a separated-role deployment, an authorized operator prepares them offline:

| Role                    | Used by                                 | Privileges                                      |
| ----------------------- | --------------------------------------- | ----------------------------------------------- |
| `ruxbase_anon`          | external clients without an auth record | the collection policies, the non-hidden columns |
| `ruxbase_authenticated` | external clients with an auth record    | the collection policies, the non-hidden columns |
| `ruxbase_api`           | the API in strict mode (see below)      | the collection policies, all columns            |

The roles are `NOLOGIN`, without `SUPERUSER` or `BYPASSRLS`. The historical
app connection is granted `SET` on them (without inheriting their privileges).

Creating roles requires elevated authority (for example, `CREATEROLE`) on the
**provisioner**, never on a restricted serving identity. In the legacy
migration path, if the roles are missing and creation is not permitted, the
migration can report SQL for a database administrator to review and execute
separately:

```sql
CREATE ROLE ruxbase_anon NOLOGIN NOINHERIT;
CREATE ROLE ruxbase_authenticated NOLOGIN NOINHERIT;
CREATE ROLE ruxbase_api NOLOGIN NOINHERIT;
GRANT ruxbase_anon, ruxbase_authenticated, ruxbase_api TO <app role> WITH INHERIT FALSE, SET TRUE;
```

The placeholder `<app role>` above refers to a legacy app identity or an
explicitly reviewed and authorized role; it is not blanket permission to grant
privileges to `ruxbase_app`. Any role memberships and effective grants for a
restricted runtime must be justified in a deployment-specific manifest.
`ruxbase-role-check` performs conservative read-only authority checks and
does not create roles or certify production serving. Keep operator and
migration credentials out of the serving process.

## Connecting as an external client

Create a login role for the client and grant it one of the external roles:

```sql
CREATE ROLE reporting LOGIN PASSWORD '...';
GRANT ruxbase_authenticated TO reporting;
```

Limit the connections and the timeouts of the external login roles (see
[Untrusted database roles](CLUSTER.md#untrusted-database-roles)).

Then get an RLS token of the auth record from the API (with its auth token, eg.
obtained with `authWithPassword`):

```sh
curl -X POST https://example.com/api/rls/token \
  -H "Authorization: <auth token>" \
  -H "Content-Type: application/json" \
  -d '{"duration": 3600}'   # optional, in seconds (default 900, from 60 to 86400)
# {"token":"<RLS token>"}
```

and set it in the client session (preferably as a query parameter):

```sql
SET ROLE ruxbase_authenticated;
SELECT ruxbase_rls.set_claims($1);       -- session; set_claims($1, true) for the current transaction only
SELECT id, title FROM posts;             -- only the records allowed by the list rule
```

- The RLS token is accepted only by `ruxbase_rls.set_claims` and the API auth
  tokens are rejected there. The API rejects the RLS tokens, so a token that
  leaks from a database session (eg. `pg_stat_activity` or the server logs)
  can't be used against the API.
- `ruxbase_rls.set_claims` raises an error for an invalid or expired token. The
  token is stored in the `ruxbase.token` setting and it is verified again on
  every query by `ruxbase_rls.auth()` (HS256 signature with the record token key
  and the collection secret, token type and expiration with the clock time, so
  it expires also inside a long transaction). The policies that need a join
  (eg. a relation rule) verify the token once per statement and sign the result
  with a key that only the owner of the functions can read
  (`ruxbase_rls.snapshot_key`; every dump and clone contains that key, see
  [OPERATIONS.md](OPERATIONS.md#rls-policy-functions-upgrade-rollback-and-restore)). Each row checks the signature, the backend, the
  transaction, the statement, the database snapshot, the setting and the token
  expiration, and verifies the token again if anything differs, so calling a
  policy function directly can't choose the identity. Don't grant extra privileges
  on the `ruxbase_rls` schema (the next install revokes them). Changing the setting directly with
  `SET` doesn't bypass the verification. A token is rejected after its record
  token key changes (eg. after a password change), the same as in the API.
- Backups taken before the snapshot functions were added restore with the current
  binary. An older binary can't restore over a database that has them: run
  `DROP SCHEMA ruxbase_rls CASCADE` first. This removes the RLS functions, the
  policies and their grants. Take a backup of the current state before. If the
  restore then fails, the next start does not repair it: restore the backup you
  took before the drop instead, and don't start the app first. See
  [RLS policy functions: upgrade, rollback and restore](OPERATIONS.md#rls-policy-functions-upgrade-rollback-and-restore).
- With a pooler in transaction mode (eg. PgBouncer), set the token for each
  transaction (`set_claims($1, true)`): a session setting could be used by the
  next client of the server connection.
- The roles are shared by all ruxbase databases of the server: revoke the
  `CONNECT` privilege of the other databases from the client login roles (see
  [Multiple ruxbase databases on one server](OPERATIONS.md#multiple-ruxbase-databases-on-one-server)).

## Rules to policies

| Rule                     | Policy                                                                                                            |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------- |
| list                     | `ruxbase_list`, `FOR SELECT`                                                                                      |
| view                     | `ruxbase_view`, `FOR SELECT`, only for the strict mode role `ruxbase_api`                                         |
| create                   | `ruxbase_create`, `FOR INSERT WITH CHECK`                                                                         |
| update                   | `ruxbase_update`, `FOR UPDATE USING (...) WITH CHECK (true)` (the API checks the rule against the current record) |
| delete                   | `ruxbase_delete`, `FOR DELETE USING`                                                                              |
| `null` (superusers only) | no policy (denied)                                                                                                |
| `""` (public)            | `true`                                                                                                            |

An external `SELECT` returns only the records allowed by the **list** rule. The
view rule allows a single record by its id in the API (eg. a record shared by a
secret link), and a `SELECT` could read all records allowed by it, so its policy
applies only to the strict mode API role. A collection with a view rule but
without a list rule can't be read by the external roles.

The rules without relations are compiled to inline policy expressions (they use
the table indexes). The rules with relations, back relations, `@collection` or
auth record fields other than `id`, `collectionId` and `collectionName` are
evaluated by a `SECURITY DEFINER` function with the tables owner privileges, the
same as the API rules (the related collections are not filtered by their own
rules). These functions are called for each row, so they are slower for large
tables.

The policies are regenerated when any collection is created, updated or deleted.
The dashboard shows the generated SQL and the status of each rule in the
collection "RLS" tab.

### Rules that can't be translated

The request data that exists only in the API can't be used outside of it:

- `@request.body.*`, `@request.query.*`, `@request.headers.*`, `@request.method`
  and `@request.context`;
- the `:isset` and `:changed` modifiers.

The policy of a rule that uses them denies all records (`false`) and the
dashboard shows a warning.

## Privileges

- `SELECT` of the non-hidden columns if the list rule is not `null`. For the
  auth collections the `email` column is excluded too (the API checks the email
  visibility per record).
- `INSERT`, `UPDATE` (non-hidden columns, except `id`) and `DELETE` only for the
  base collections with a non-`null` rule. The auth records are managed only
  through the API (password hashes, token keys and verification).
- Views are created with `WITH (security_invoker = true)`: when queried via the
  API in strict mode (`ruxbase_api`), PostgreSQL enforces the underlying base tables'
  RLS policies and permissions against the invoking role, preventing definer privilege
  escalation. External direct roles do not receive permissions on view collections
  or system collections (`_superusers`, `_externalAuths`, `_mfas`, `_otps`, `_authOrigins`)
  and other system tables (`_collections`, `_params`, `_realtime_events`, etc.).
- Privileged routines (`ruxbase_rls.auth()`, policy helper functions) are created
  with `SET search_path = pg_catalog, <schema>, pg_temp` to prevent search_path
  injection attacks.

The external writes don't execute the app hooks and the fields validations.

## Strict mode

With `RUXBASE_RLS_STRICT=true` the main record query of the API list and view
requests of the non-superusers is executed as the `ruxbase_api` role, with a
short-lived RLS token of the auth record and without the rule in the query: the
rule is enforced by the RLS policy (the `ruxbase.rule` setting selects the list
or the view policy). It is an extra safeguard against a bug in the API rules
filtering.

- It applies only to the rules that can be translated (the others are enforced
  only by the API, as without strict mode).
- Create, update and delete don't change: the create rule check doesn't read the
  table, and an RLS `UPDATE`/`DELETE` also requires the `SELECT` policy, which
  would change the API behavior.
- The expand, the hooks and the realtime events are executed as the app
  connection role (see below for the expand with tenant scoped collections).

## Tenant scoped collections

A **base** collection can be isolated per tenant with its `tenantScoped` option
(set it with the collections API or a migration; the dashboard has no toggle
yet):

```json
{
  "name": "projects",
  "type": "base",
  "tenantScoped": true,
  "fields": [
    { "name": "tenant_id", "type": "text", "max": 15 },
    { "name": "doc", "type": "file", "protected": true }
  ]
}
```

It requires a `tenant_id` text field (that can't be replaced afterwards) and
only protected file fields. **Fill `tenant_id` of the existing records first:**
a record without it is visible only to the superusers.

The tenants and memberships are in `_tenants` and `_tenant_memberships` (managed
from Go, eg. `CreateTenant` and `AddTenantMember`). A non-superuser request must
send in `X-Tenant-Id` an active tenant where its auth record is an active
member, otherwise the records APIs of the collection return 403.

- List, view, create, update, delete, vector search, sync and the SQL table
  gateway read and write only that tenant. A record of another tenant is
  reported as missing.
- Create sets `tenant_id`. A different value is rejected and it can't be changed.
- Relations, expand, filters and rules reach only the records of the request
  tenant (none without the header). Linking a record of another tenant fails
  with the same error as a missing record.
- Protected files and realtime messages don't need the header: they require an
  active membership in the tenant of the record.
- The superusers are not restricted.
- A public sign up can't reuse the id of an existing membership (eg. of a
  deleted record).

The isolation is enforced twice:

1. the API adds the tenant condition to its queries and relation joins;
2. PostgreSQL: the restrictive `ruxbase_tenant` policy verifies the membership
   of the RLS token and applies to the API record reads and to the external
   roles, and the `ruxbase_tenant_guard` trigger rejects the writes of another
   tenant during an API create, update or delete of a scoped record.

An external client also has to select the tenant in its transaction:
`SELECT set_config('ruxbase.tenant_id', '<tenant id>', true)`.

Once any collection is scoped, the record reads of the non-superusers for all
non-system collections run in a transaction as `ruxbase_api` (the permissive
`ruxbase_tenant_scope` policy lets it read the not scoped tables, whose rules
are still checked by the API).

Limitations:

- Deferred constraint triggers added by extensions run at commit, after a
  top-level RLS or tenant scoped transaction has reset its role and settings.
  PostgreSQL 18 still runs such a trigger as the role that queued the row
  (`ruxbase_api` for a write made under an RLS rule); PostgreSQL 17 runs it as
  the role current at commit.
- The Go and JS code (hooks, custom routes, cron jobs) is trusted and not
  restricted, except for the writes made during the API requests above.
- The SQL RPC functions run with the app role and are not restricted.
- Guests and service accounts get no scoped records.
- The memberships are identified only by the record id, not by its auth
  collection.
- `tenant_id` has no foreign key to `_tenants`.
- A non-superuser delete of an unscoped record is rejected atomically if its
  cascade or relation cleanup would modify any scoped record, including through
  intermediate unscoped records. Superuser administration remains unrestricted.
- A create, update or delete rule that joins a view over scoped tables sees all
  tenants.
- API rules and views that read system collections can fail for the
  non-superusers.
- A rule of another collection that checks scoped records sees only the request
  tenant, so a negated condition can pass without the header.

## Limitations

- The policies use the collection rules of the database where they were
  generated. A rule that references another collection is regenerated when that
  collection changes.
- In the legacy owner-capable/automatic-bootstrap path, compiled policies
  do not constrain the app connection when it owns the tables (or is a
  superuser). This historical exception does not authorize a restricted Wave 01
  serving identity to bypass RLS: do not grant that role object ownership,
  `SUPERUSER` or `BYPASSRLS`. Independently verify effective permissions,
  policy behavior and deployment-specific role manifests before serving.

### Legacy tenant RLS authority

`EnableTenantRLS` no longer grants table-wide external privileges. Collection
exposure supplies only the permitted public column privileges; an unexposed
native table gets no external grants. Upgrade migration
`1762600000_ruxbase_verified_tenant_authority.go` replaces both old legacy policy
generations, preserves rows, and restores collection-derived grants.

An external restricted SQL login cannot establish membership by setting
`ruxbase.tenant_id`: user access requires a valid RLS token and active membership.
The legacy tokenless exception is limited to `current_user =
ruxbase_authenticated` in a PostgreSQL session whose `session_user` is the actual
table owner, such as trusted server-side service transactions. The anonymous
role cannot activate the exception even in an owner session. `SET ROLE` cannot manufacture this session identity. Giving an
external caller the table owner's database credential gives it application
owner authority and is outside this restricted-role boundary.

The SQL gateway additionally rechecks persisted service status, expiration,
tenant authority and `records:read` / `records:write` scopes. Services can use
only public collection rules; conditional user rules fail closed. This does
not add service access to `tenantScoped` collections. Revoked services and
services without the corresponding scope are denied. These changes intentionally
remove the earlier tokenless external tenant-setting behavior. The security
migration has no reverse operation that restores the unsafe policy; use a
reviewed database backup and coordinated application transition for recovery.
