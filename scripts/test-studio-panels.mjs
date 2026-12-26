// Logic behind the dashboard's Operations panels. Run: node --test scripts/test-studio-panels.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createPanelLoader, createReplayer, jobsPath, panelState } from "../ui/src/settings/operations/panelLoader.js";
import { canInspect, matching, signature, tableDetail } from "../ui/src/settings/sql/dbObjects.js";
import { metricRows, overviewCounts } from "../ui/src/settings/operations/metricRows.js";

const failure = (status) => Object.assign(new Error("boom: SELECT secret"), { status });
const deferred = () => {
    let resolve, reject;
    const promise = new Promise((res, rej) => {
        resolve = res;
        reject = rej;
    });
    return { promise, resolve, reject };
};

function loader(fetcher, onAccessLost = () => {}) {
    const state = panelState();
    return { state, ...createPanelLoader({ state, fetcher, onAccessLost, message: "Could not load." }) };
}

test("one failing panel leaves the others loaded and hides raw errors", async () => {
    const jobs = loader(async () => ["job"]);
    const projects = loader(async () => {
        throw failure(500);
    });
    await Promise.all([jobs.load(), projects.load()]);
    assert.deepEqual(jobs.state.data, ["job"]);
    assert.equal(jobs.state.error, "");
    assert.equal(projects.state.data, null);
    assert.equal(projects.state.error, "Could not load.");
});

test("a failed refresh keeps the older data and reports it, a retry clears the error", async () => {
    let fail = false;
    const panel = loader(async () => {
        if (fail) throw failure(500);
        return ["a"];
    });
    await panel.load();
    const loadedAt = panel.state.loadedAt;
    fail = true;
    await panel.load();
    assert.deepEqual(panel.state.data, ["a"]);
    assert.equal(panel.state.error, "Could not load.");
    assert.equal(panel.state.loadedAt, loadedAt);
    fail = false;
    await panel.load();
    assert.equal(panel.state.error, "");
});

test("an older response cannot overwrite a newer one", async () => {
    const first = deferred();
    const second = deferred();
    const queue = [first, second];
    const panel = loader(() => queue.shift().promise);
    const a = panel.load();
    const b = panel.load();
    second.resolve(["new"]);
    await b;
    first.resolve(["old"]);
    await a;
    assert.deepEqual(panel.state.data, ["new"]);
    assert.equal(panel.state.isLoading, false);
});

test("losing access is reported and nothing is stored", async () => {
    for (const status of [401, 403]) {
        let lost = 0;
        const panel = loader(async () => {
            throw failure(status);
        }, () => lost++);
        await panel.load();
        assert.equal(lost, 1);
        assert.equal(panel.state.data, null);
    }
});

test("clear() drops data and ignores a pending response", async () => {
    const pending = deferred();
    const panel = loader(() => pending.promise);
    const run = panel.load();
    panel.clear();
    pending.resolve(["late"]);
    await run;
    assert.equal(panel.state.data, null);
});

test("job filters are encoded and empty ones are omitted", () => {
    assert.equal(jobsPath({ queue: "", status: "", limit: 25 }), "/api/studio/jobs?limit=25");
    assert.equal(
        jobsPath({ queue: "a b&limit=999", status: "dead", limit: 50 }),
        "/api/studio/jobs?limit=50&queue=a+b%26limit%3D999&status=dead",
    );
});

test("repeated replay clicks send one request and an unclear outcome is not retried", async () => {
    let sent = 0;
    const pending = deferred();
    const replay = createReplayer(() => {
        sent++;
        return pending.promise;
    });
    const first = replay("j1");
    assert.equal(await replay("j1"), null);
    assert.equal(await replay("j2"), null);
    pending.reject(failure(0));
    assert.deepEqual(await first, { ok: false, uncertain: true });
    assert.equal(sent, 1);

    const rejected = createReplayer(async () => {
        throw failure(400);
    });
    assert.deepEqual(await rejected("j1"), { ok: false, uncertain: false });
});

test("metric rows separate zero from unavailable and carry units", () => {
    const rows = Object.fromEntries(
        metricRows({
            dbPool: { maxOpenConnections: 120, inUse: 0, idle: 3, openConnections: 3, waitCount: 0, waitDurationMs: 0 },
            runtime: { heapAllocBytes: 5 * 1024 * 1024, goroutines: 12, rssBytes: 0 },
            cluster: { enabled: false, connected: false, realtimeSource: "hooks", retainedWALBytes: 0 },
            jobs: { outboxPending: 0, outboxFailed: 2 },
        }).map((row) => [row.label, row.value]),
    );
    assert.equal(rows["Connections in use"], "0");
    assert.equal(rows["Total wait for a connection"], "0 ms");
    assert.equal(rows["Process memory (RSS)"], "unavailable");
    assert.equal(rows["Heap in use"], "5.0 MiB");
    assert.equal(rows["Cluster"], "Single node");
    assert.equal(rows["Retained WAL"], "not used by the hooks source");
    assert.equal(rows["Outbox failed"], "2");

    const empty = metricRows(undefined);
    assert.ok(empty.every((row) => row.value === "unavailable"));
});

test("table details keep names, types and keys, and reject another object of the same name", () => {
    const summary = { schema: "public", name: "orders" };
    const response = {
        table: {
            Schema: "public",
            Name: "orders",
            Columns: [{ Name: "id", DataType: "text", IsNullable: "NO", IsPrimaryKey: true, DefaultValue: "'secret'" }],
            Constraints: [
                { Type: "PRIMARY KEY", Columns: ["id"] },
                { Type: "FOREIGN KEY", Columns: ["owner"], RefTable: "users", RefColumns: ["id"] },
                { Type: "CHECK", CheckClause: "CHECK (secret)" },
            ],
        },
    };
    const model = tableDetail(summary, response);
    assert.deepEqual(model.columns, [{ name: "id", type: "text", isNullable: false, isPrimaryKey: true }]);
    assert.deepEqual(model.keys, ["primary key (id)", "(owner) references users (id)"]);
    assert.doesNotMatch(JSON.stringify(model), /secret/);
    assert.equal(tableDetail({ schema: "other", name: "orders" }, response), null);
    assert.equal(tableDetail(summary, {}), null);
});

test("function signatures use types only, and unusable names are not inspectable", () => {
    const fn = {
        schema: "public",
        name: "f",
        arguments: "a text DEFAULT 'secret'",
        parameters: [{ name: "a", dataType: "text" }],
        returnType: "integer",
        returnsSet: true,
    };
    assert.equal(signature(fn), "public.f(text) returns setof integer");
    assert.equal(canInspect("orders_2"), true);
    for (const name of ["_secret", "pg_x", "a b", "a-b", "a.b"]) assert.equal(canInspect(name), false, name);
    assert.deepEqual(matching([{ name: "Orders" }, { name: "users" }], " ord "), [{ name: "Orders" }]);
});

test("values whose query failed are shown as unavailable, not as zero", () => {
    const rows = Object.fromEntries(
        metricRows({
            jobs: { outboxPending: 0, outboxFailed: 0 },
            cluster: { realtimeSource: "replication", retainedWALBytes: 0 },
            unavailable: ["outbox", "retainedWAL"],
        }).map((row) => [row.label, row.value]),
    );
    assert.equal(rows["Outbox pending"], "unavailable");
    assert.equal(rows["Retained WAL"], "unavailable");
});

test("overview counts that failed are unavailable, not zero", () => {
    const data = {
        migrationsApplied: 0,
        collectionsCount: 3,
        buckets: [],
        metrics: { unavailable: ["migrations", "buckets"] },
    };
    assert.deepEqual(overviewCounts(data), { migrations: "unavailable", collections: "3", buckets: "unavailable" });
    assert.equal(overviewCounts({ buckets: [], metrics: {} }).buckets, "0");
});
