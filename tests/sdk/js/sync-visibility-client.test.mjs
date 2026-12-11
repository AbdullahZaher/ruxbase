import test from "node:test";
import assert from "node:assert/strict";
import { ExperimentalVisibilityClient } from "../../../clients/js/experimental-sync-visibility.mjs";

const stream = "11111111-1111-4111-8111-111111111111";
const ackA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const ackB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const json = value => new Response(JSON.stringify(value), { status: 200 });
const acked = () => new Response(null, { status: 204 });

function fixture() {
    const states = new Map();
    const locks = new Map();
    const calls = [];
    const events = [];
    let failSave = false;
    let failFinalSave = false;
    const store = {
        async runExclusive(key, callback) {
            const previous = locks.get(key) ?? Promise.resolve();
            let release;
            const gate = new Promise(resolve => { release = resolve; });
            locks.set(key, gate);
            await previous;
            try {
                return await callback({
                    load: async () => structuredClone(states.get(key) ?? null),
                    save: async state => {
                        if (failSave && state?.pendingAck) throw new Error("disk failure");
                        if (failFinalSave && state?.ackId && !state.pendingAck) throw new Error("final save failed");
                        states.set(key, structuredClone(state));
                        events.push(state?.pendingAck ? "persist-pending" : "persist-state");
                    },
                });
            } finally {
                release();
                if (locks.get(key) === gate) locks.delete(key);
            }
        },
    };
    const responses = [];
    const fetchImpl = async (url, options) => {
        const action = url.split("/").at(-1);
        assert.equal(options.redirect, "error");
        assert.equal(options.cache, "no-store");
        assert.equal(options.credentials, "omit");
        assert.equal(options.headers.Authorization, "test-token");
        const body = JSON.parse(options.body);
        calls.push({ action, body });
        events.push(action);
        const reply = responses.shift();
        assert.ok(reply, "unexpected request");
        return reply(action, body);
    };
    const config = { baseURL: "https://sync.example.test", tenant: "tenant-a",
        principal: "user-a", collection: "records", token: "test-token", store, fetchImpl };
    return { states, calls, events, responses, config, client: new ExperimentalVisibilityClient(config),
        failSave: value => { failSave = value; }, failFinalSave: value => { failFinalSave = value; } };
}

function initial(f) {
    f.responses.push(() => json({ stream }), () => json({ ackId: ackA, visible: ["a", "b"], removed: [] }));
}

test("visibility client persists before ACK and reconciles subsequent complete sets", async () => {
    const f = fixture();
    initial(f);
    f.responses.push(() => {
        assert.equal([...f.states.values()][0].pendingAck, ackA);
        return acked();
    });
    assert.deepEqual(await f.client.sync(), ["a", "b"]);
    assert.ok(f.events.indexOf("persist-pending") < f.events.indexOf("ack"));
    f.responses.push((action, body) => {
        assert.equal(action, "pull");
        assert.equal(body.ackId, ackA);
        return json({ ackId: ackB, visible: ["b", "c"], removed: ["a"] });
    }, () => acked());
    assert.deepEqual(await f.client.sync(), ["b", "c"]);
    assert.equal([...f.states.values()][0].ackId, ackB);
    assert.ok(!JSON.stringify([...f.states.values()]).includes("test-token"));
});

test("failed durable save never sends ACK; retry pulls again", async () => {
    const f = fixture();
    initial(f);
    f.failSave(true);
    await assert.rejects(f.client.sync(), /disk failure/);
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull"]);
    f.failSave(false);
    f.responses.push(() => json({ ackId: ackA, visible: ["a", "b"], removed: [] }), () => acked());
    assert.deepEqual(await f.client.sync(), ["a", "b"]);
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull", "pull", "ack"]);
});

test("lost ACK response resumes persisted pending state after restart", async () => {
    const f = fixture();
    initial(f);
    f.responses.push(() => { throw new Error("connection lost"); });
    await assert.rejects(f.client.sync(), /connection lost/);
    assert.equal([...f.states.values()][0].pendingAck, ackA);
    f.responses.push((action, body) => {
        assert.equal(action, "ack");
        assert.deepEqual(body, { stream, ackId: ackA });
        return acked();
    });
    const restarted = new ExperimentalVisibilityClient(f.config);
    assert.deepEqual(await restarted.sync(), ["a", "b"]);
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull", "ack", "ack"]);
});

test("401, 403 and 409 clear scoped local state; 429 retains it", async () => {
    for (const status of [401, 403, 409, 429]) {
        const f = fixture();
        initial(f);
        f.responses.push(() => acked());
        await f.client.sync();
        f.responses.push(() => new Response(null, { status }));
        await assert.rejects(f.client.sync(), error => error.status === status);
        const state = [...f.states.values()][0];
        if (status === 429) assert.equal(state.ackId, ackA);
        else assert.equal(state, null);
    }
});

test("malformed delivery cannot advance or remove unrelated identifiers", async () => {
    for (const payload of [
        { ackId: ackA, visible: ["a", "a"], removed: [] },
        { ackId: ackA, visible: ["a"], removed: ["unknown"] },
        { ackId: "invalid", visible: [], removed: [] },
        { ackId: ackA, visible: Array.from({ length: 5001 }, (_, i) => String(i)), removed: [] },
    ]) {
        const f = fixture();
        f.responses.push(() => json({ stream }), () => json(payload));
        await assert.rejects(f.client.sync(), { code: "invalid_response" });
        assert.deepEqual(f.calls.map(x => x.action), ["open", "pull"]);
        assert.equal([...f.states.values()][0].pendingAck, "");
    }
});

test("shared storage lock serializes clients and scopes remain separate", async () => {
    const f = fixture();
    initial(f);
    f.responses.push(() => acked(), (action, body) => {
        assert.equal(action, "pull");
        assert.equal(body.ackId, ackA);
        return json({ ackId: ackB, visible: ["b"], removed: ["a"] });
    }, () => acked());
    const second = new ExperimentalVisibilityClient(f.config);
    assert.deepEqual(await Promise.all([f.client.sync(), second.sync()]), [["a", "b"], ["b"]]);
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull", "ack", "pull", "ack"]);
    const other = new ExperimentalVisibilityClient({ ...f.config, principal: "user-b" });
    initial(f);
    f.responses.push(() => acked());
    await other.sync();
    assert.equal(f.states.size, 2);
    await f.client.clear();
    assert.equal([...f.states.values()][0], null);
    assert.equal([...f.states.values()][1].ackId, ackA);
});

test("insecure remote transport is refused", () => {
    const f = fixture();
    assert.throws(() => new ExperimentalVisibilityClient({ ...f.config, baseURL: "http://sync.example.test" }),
        { code: "invalid_configuration" });
});

test("failure saving final state after ACK can safely retry the same ACK", async () => {
    const f = fixture();
    initial(f);
    f.responses.push(() => acked());
    f.failFinalSave(true);
    await assert.rejects(f.client.sync(), /final save failed/);
    assert.equal([...f.states.values()][0].pendingAck, ackA);
    f.failFinalSave(false);
    f.responses.push((action, body) => {
        assert.equal(action, "ack");
        assert.equal(body.ackId, ackA);
        return acked();
    });
    assert.deepEqual(await new ExperimentalVisibilityClient(f.config).sync(), ["a", "b"]);
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull", "ack", "ack"]);
});

test("oversized response is rejected before local checkpoint advancement", async () => {
    const f = fixture();
    f.responses.push(() => json({ stream }), () => new Response(new Uint8Array(16 * 1024 * 1024 + 1)));
    await assert.rejects(f.client.sync(), { code: "response_limit" });
    assert.deepEqual(f.calls.map(x => x.action), ["open", "pull"]);
    assert.equal([...f.states.values()][0].pendingAck, "");
});
