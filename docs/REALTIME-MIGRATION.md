# Realtime client migration guide

## Who needs to act

Act if your application keeps a copy of records and updates it from realtime
events or from delta sync (`GET /api/realtime/sync`). The official PocketBase
JavaScript SDK does not handle the new resync request by itself. Operators of
more than one instance must upgrade all of them together. See also the security
advisories and [Realtime events](REALTIME.md).

## What changed

When the server cannot establish that a subscriber could read a deleted record,
it no longer sends the `delete` event.

- Live delivery sends `PB_RESYNC_REQUIRED` with `code` `delete_unverifiable`,
  `message` and `collection` (the collection name). It has no record data. It is
  normally sent once per subscription and deleting transaction, so one client can
  get several. The stream stays open.
- Delta sync answers HTTP `409` without a new `syncedAt`.

In delete events, `expand` on the deleting server normally holds records read with
the data committed before the delete. Elsewhere they are read with the current
data. Both use the view rule of the related collection.

`PB_RESYNC_REQUIRED` has other codes, without `collection`: `invalid_cursor`,
`cursor_expired`, `replay_window_exceeded`, `replay_unverifiable` and
`replay_unavailable`. When stored history was pruned before the server could
deliver it, the server closes the stream after the message.

## Client requirements

- Listen for `PB_RESYNC_REQUIRED` with any code. Reload the named collection, or
  every subscribed collection if there is no name.
- Reload on every `PB_CONNECT`. The JavaScript SDK reconnects without
  `Last-Event-ID`, so events sent while disconnected are not replayed.
- Treat a delta sync `409` as "take a full baseline".
- Make reload cheap: run one at a time, and wait a random delay first. One
  delete can ask many clients to reload at the same moment.
- Subscribe before you load, and keep the events that arrive during a load.

## Example client

This module keeps one collection in a `Map`. Pass an authenticated `PocketBase`
instance and the collection **name**. The collection needs an `updated` autodate
field: without it an older version of a record can replace a newer one until the
next event.

```js
const PAGE = 500;

// pages by id, so that deletes during the load can't shift records between pages
export async function listAll(pb, name) {
  const all = [];
  for (let last = ""; ; last = all[all.length - 1].id) {
    const { items } = await pb.collection(name).getList(1, PAGE, {
      filter: pb.filter("id > {:last}", { last }),
      sort: "id",
      skipTotal: true,
      requestKey: null,
    });
    all.push(...items);
    if (items.length < PAGE) return all;
  }
}

export async function syncCollection(pb, name, { jitterMs = 2000, onChange = () => {} } = {}) {
  const records = new Map();
  let pending = null; // events received while a load is in flight
  let timer, running = false, dirty = false, stopped = false, failures = 0;

  function apply(map, { action, record }) {
    if (action === "delete") map.delete(record.id);
    // never replace a record with an older version of it
    else if (!(map.get(record.id)?.updated > record.updated)) map.set(record.id, record);
  }

  function reload(delay = Math.random() * jitterMs) {
    dirty = true;
    if (!running && !timer && !stopped) timer = setTimeout(load, delay);
  }

  async function load() {
    timer = undefined;
    running = true;
    dirty = false;
    pending = [];
    let retryDelay;
    try {
      const fresh = new Map((await listAll(pb, name)).map((r) => [r.id, r]));
      pending.forEach((event) => apply(fresh, event));
      records.clear(); // records that are gone disappear here
      fresh.forEach((record, id) => records.set(id, record));
      failures = 0;
      onChange(records);
    } catch (err) {
      console.warn("reload failed, retrying", err);
      dirty = true;
      retryDelay = Math.min(30000, 1000 * 2 ** failures++) + Math.random() * jitterMs;
    }
    running = false;
    pending = null;
    if (dirty) reload(retryDelay);
  }

  const unsubscribe = [
    await pb.collection(name).subscribe("*", (event) => {
      pending?.push(event);
      apply(records, event);
      onChange(records);
    }),
    await pb.realtime.subscribe("PB_RESYNC_REQUIRED", (e) => {
      if (!e.collection || e.collection === name) reload();
    }),
    await pb.realtime.subscribe("PB_CONNECT", () => reload()), // also every reconnect
  ];
  reload(0); // load only after subscribing

  async function close() {
    stopped = true;
    clearTimeout(timer);
    await Promise.all(unsubscribe.map((off) => off()));
  }

  return { records, reload, close };
}
```

## Delta sync and 409

`GET /api/realtime/sync` takes `collection` and an optional `since` (RFC 3339).
It returns `records`, `deleted` (ids) and `syncedAt`. A `409` means the changes
since your cursor cannot be listed: the cursor is older than 5 minutes, there
are more than 500 changes, or a delete cannot be verified. Keep nothing from it.

```js
export async function pull(pb, name, state) {
  const { records, since } = state;
  try {
    const query = since ? { collection: name, since } : { collection: name };
    const res = await pb.send("/api/realtime/sync", { query, requestKey: null });
    const next = new Map(since ? records : []);
    res.deleted.forEach((id) => next.delete(id));
    res.records.forEach((r) => next.set(r.id, r));
    return { records: next, since: res.syncedAt };
  } catch (err) {
    if (err.status !== 409) throw err;
    // full baseline; start the new cursor a little before the load
    const startedAt = new Date(Date.now() - 30000).toISOString();
    const all = await listAll(pb, name); // from the example above
    return { records: new Map(all.map((r) => [r.id, r])), since: startedAt };
  }
}
```

The client clock must be roughly correct. A future `since` gets `400`. Because of
the 30 second margin, the next call can answer `409` again, so do not call in a
tight loop. Send the `X-Tenant-Id` header for tenant collections.

## Upgrading several servers

This fix does not support mixed-version operation.

1. Back up the database and files.
2. Stop **all** instances.
3. Start this release on all of them. A system migration replaces the realtime
   capture trigger function. If you apply migrations in a separate privileged
   step, run it first.

Rows captured before the upgrade have no change mark. They stay in the replay
window for about 5 minutes. There is no down migration. If you roll back, the
replaced function stays; older versions ignore the mark and do not have the fix.

## Unsupported or needing care

- Mixed versions on one database: not supported.
- Instances with different `RUXBASE_REALTIME_SOURCE` values: not supported.
- Rules or filters with `//` comments: such deletes cannot be verified from the
  captured record.
- Hooks that change **other** records that rules read, in the deleting
  transaction: the deleting server reads the data committed before the delete,
  other servers and replay do not detect these changes. Avoid such hooks.
- Enrich hooks of a delete event see the data committed before the delete on the
  deleting server. Where that data is not available, such as on other servers and
  on replay, the delete event of a collection with enrich hooks has only `id`,
  `collectionId` and `collectionName`. So does it on every server when the
  deleting transaction changed the record first and the collection has enrich
  hooks or is an auth collection. Remove records by `id` and don't rely on other
  fields of a delete event, such as `tenant_id`.
- Hooks of a delete run outside of the deleting transaction. They should not
  write; a write stays even if the delete is rolled back.
- Create and update events of auth collections and of collections with enrich
  hooks carry the current stored record. A version that was already replaced or
  deleted is not sent, so several quick updates can arrive with the same content.
- Hook authors: read with `e.App`, hide by default, reveal only on positive
  evidence, and return errors instead of ignoring them. Don't write and don't be
  slow: hooks delay a delete while it holds its locks, up to 10 seconds
  per check for each subscriber in turn. Then that subscriber and the remaining
  ones of that record are disconnected. Make fields that must stay
  secret `hidden` fields, because a client filter is evaluated on stored values.
- Virtual generated columns added directly in PostgreSQL are not captured. A
  rule or filter that reads one can require a resync. Use stored columns.
- Operator-prepared publications on PostgreSQL 18 need
  `publish_generated_columns = stored`.

## Remaining limitations

- Rules that can require a resync: relations, back relations (`_via_`),
  `@collection`, and `@request.auth` values that follow a relation, including
  multi-value auth relations such as `@request.auth.groups.id ?= project`.
- On the server that runs the delete (`hooks` source), such a delete is usually
  checked before removal and delivered. Other servers, replay, the
  `replication` source and changes made outside the app judge the captured
  record, so they can ask for a resync. So can a record that the deleting
  transaction changed first. Delta sync can answer `409` even with one server,
  to all clients of the collection (of the tenant, for tenant collections) for up
  to about 5 minutes.
- A filter that crosses a relation can also cause a resync.
- A resync tells a subscriber that something was deleted (on a record topic,
  that this record was), even if it could not read it.
- A record moved to another tenant gives the old tenant no event.
- A record whose tenant was cleared and which was then deleted gives no live
  event, except to superusers.
- Deletes are judged with the current collection rules and tenant membership.
  Relaxing a rule can expose records deleted up to 5 minutes earlier through
  replay or delta sync.
- Records captured before the upgrade can be judged as unchanged for up to about
  5 minutes after it.
- Replay is limited to 5 minutes and 100 events.

## Checklist

- [ ] `PB_RESYNC_REQUIRED` reloads the data.
- [ ] Every `PB_CONNECT` reloads the data.
- [ ] A reload removes records that are gone and keeps events received meanwhile.
- [ ] Reloads are coalesced, delayed randomly and retried after errors.
- [ ] Delta sync `409` leads to a full baseline.
- [ ] All instances are stopped and upgraded together, after a backup.
- [ ] Prepared publications publish stored generated columns (PostgreSQL 18).
