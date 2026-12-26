// One test suite for the live list of both starters. It generates each template
// and runs the module from the generated copy against a counting fake client.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const frameworks = ["react", "nextjs"];
const TIMING = { coalesceMs: 5, jitterMs: 5, retryMs: 5, fallbackMs: 30 };
let dir;
const modules = {};

before(async () => {
  dir = await mkdtemp(join(tmpdir(), "ruxbase-live-"));
  for (const framework of frameworks) {
    const run = spawnSync(process.execPath,
      [join(root, "scripts/create-ruxbase-app.mjs"), framework, "live-" + framework, "--output", dir],
      { encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    modules[framework] = await import(pathToFileURL(join(dir, "live-" + framework, "src/liveList.js")));
  }
});
after(() => rm(dir, { recursive: true, force: true }));

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const settle = () => sleep(80);

// Mirrors the SDK: the listener is registered at once, and the first connection
// announces itself to PB_CONNECT listeners before subscribe() resolves.
function fakeClient({ token = "", failSubscribe = false, hang = false, respond } = {}) {
  const listeners = new Map();
  const calls = { list: 0 };
  let connected = false;
  const count = () => [...listeners.values()].reduce((sum, set) => sum + set.size, 0);
  const emit = (topic, data = {}) => listeners.get(topic)?.forEach((fn) => fn(data));
  async function subscribe(topic, fn) {
    if (!listeners.has(topic)) listeners.set(topic, new Set());
    listeners.get(topic).add(fn);
    if (hang) return new Promise(() => {});
    await sleep(2);
    if (options.failSubscribe) throw new Error("no realtime");
    if (!connected) { connected = true; emit("PB_CONNECT"); }
  }
  const options = { failSubscribe };
  const client = {
    authStore: { token, isValid: Boolean(token) },
    realtime: { subscribe, unsubscribe: async () => listeners.clear(), disconnect: () => {} },
    collection: (name) => ({
      subscribe: (topic, fn) => subscribe(name + "/" + topic, fn),
      getList: async (page, perPage, options) => {
        calls.list++;
        calls.last = { page, perPage, sort: options.sort };
        return { items: respond ? await respond(calls.list) : [{ id: "p" + calls.list }] };
      },
    }),
  };
  return { client, emit, calls, count, options };
}

function start(framework, fake) {
  const states = [];
  const live = modules[framework].createLiveList(fake.client, {
    collection: "posts", sort: "-created", timing: TIMING, onChange: (s) => states.push(s),
  });
  return { live, states, last: () => states.at(-1) };
}

test("both templates ship identical application and sync sources", async () => {
  for (const file of ["src/App.jsx", "src/liveList.js"]) {
    const [react, next] = await Promise.all(frameworks.map((f) => readFile(join(root, "starters", f, file), "utf8")));
    assert.equal(react, next, file + " differs between the starters");
  }
});

for (const framework of frameworks) {
  test(framework + ": first connection loads the newest page exactly once", async () => {
    const fake = fakeClient();
    const { live, last } = start(framework, fake);
    await settle();
    assert.equal(fake.calls.list, 1);
    assert.deepEqual(fake.calls.last, { page: 1, perPage: 20, sort: "-created" });
    assert.equal(last().live, true);
    assert.equal(fake.count(), 3);
    live.close();
    assert.equal(fake.count(), 0);
  });

  test(framework + ": a burst of events and resync messages is one request", async () => {
    const fake = fakeClient();
    const { live } = start(framework, fake);
    await settle();
    for (let i = 0; i < 50; i++) {
      fake.emit("posts/*", { action: "delete" });
      fake.emit("PB_RESYNC_REQUIRED", { code: "delete_unverifiable", collection: "posts" });
    }
    await settle();
    assert.equal(fake.calls.list, 2);
    live.close();
  });

  test(framework + ": events during a load cause one follow-up with the newest result", async () => {
    let release;
    const fake = fakeClient({ respond: (n) => n === 1
      ? new Promise((resolve) => { release = () => resolve([{ id: "old" }]); })
      : [{ id: "new" }] });
    const { live, last } = start(framework, fake);
    await settle();
    fake.emit("posts/*"); fake.emit("posts/*"); fake.emit("PB_CONNECT");
    await settle();
    assert.equal(fake.calls.list, 1, "only one request may be in flight");
    release();
    await settle();
    assert.equal(fake.calls.list, 2);
    assert.deepEqual(last().items, [{ id: "new" }]);
    live.close();
  });

  test(framework + ": resync without a collection reloads, another collection does not", async () => {
    const fake = fakeClient();
    const { live } = start(framework, fake);
    await settle();
    fake.emit("PB_RESYNC_REQUIRED", { code: "delete_unverifiable", collection: "other" });
    await settle();
    assert.equal(fake.calls.list, 1);
    fake.emit("PB_RESYNC_REQUIRED", { code: "replay_unavailable" });
    await settle();
    fake.emit("PB_CONNECT");
    await settle();
    assert.equal(fake.calls.list, 3);
    live.close();
  });

  test(framework + ": a response arriving after close is ignored", async () => {
    let release;
    const fake = fakeClient({ respond: () => new Promise((resolve) => { release = () => resolve([{ id: "private" }]); }) });
    const { live, states } = start(framework, fake);
    await settle();
    live.close();
    const before = states.length;
    release();
    await settle();
    assert.equal(states.length, before);
    assert.equal(fake.count(), 0);
  });

  test(framework + ": closing while subscriptions are pending leaves no listener or request", async () => {
    const fake = fakeClient();
    const { live } = start(framework, fake);
    live.close();
    await settle();
    assert.equal(fake.count(), 0);
    assert.equal(fake.calls.list, 0);
  });

  test(framework + ": a denial clears records, an outage keeps them and stops retrying", async () => {
    for (const [status, expected, requests] of [[403, 0, 2], [500, 1, 5]]) {
      const fake = fakeClient({ respond: (n) => {
        if (n === 1) return [{ id: "mine" }];
        throw Object.assign(new Error("x"), { status });
      } });
      const { live, last } = start(framework, fake);
      await settle();
      fake.emit("posts/*");
      await sleep(250);
      assert.equal(last().items.length, expected, "status " + status);
      assert.equal(last().error.status, status);
      assert.equal(fake.calls.list, requests, "status " + status);
      live.close();
    }
  });

  test(framework + ": a temporary outage recovers without a new event", async () => {
    const fake = fakeClient({ respond: (n) => {
      if (n === 2 || n === 3) throw Object.assign(new Error("offline"), { status: 0 });
      return [{ id: "p" + n }];
    } });
    const { live, last } = start(framework, fake);
    await settle();
    fake.emit("posts/*");
    await sleep(250);
    assert.deepEqual(last().items, [{ id: "p4" }]);
    assert.equal(last().error, null);
    assert.equal(fake.calls.list, 4, "retries stop once a request succeeds");
    live.close();
  });

  test(framework + ": without realtime the page still loads and can be refreshed", async () => {
    const fake = fakeClient({ failSubscribe: true });
    const { live, last } = start(framework, fake);
    await settle();
    assert.equal(fake.calls.list, 1);
    assert.equal(last().live, false);
    fake.options.failSubscribe = false;
    live.refresh();
    await settle();
    assert.equal(last().live, true, "refresh retries the connection");
    assert.equal(fake.count(), 3, "no duplicate listeners");
    assert.ok(fake.calls.list >= 2 && fake.calls.list <= 3);
    live.close();
  });

  test(framework + ": a realtime connection that hangs does not hold back the first load", async () => {
    const fake = fakeClient({ hang: true });
    const { live, last } = start(framework, fake);
    await settle();
    assert.equal(fake.calls.list, 1);
    assert.deepEqual(last().items, [{ id: "p1" }]);
    live.close();
  });

  test(framework + ": close stops a connection that opens one tick later", async () => {
    const fake = fakeClient();
    let open = 0;
    fake.client.realtime.disconnect = () => { open = 0; };
    const { live } = start(framework, fake);
    queueMicrotask(() => { open = 1; }); // the SDK opens its EventSource this way
    live.close();
    await settle();
    assert.equal(open, 0);
  });

  test(framework + ": a rejected token ends the session and clears records", async () => {
    const fake = fakeClient({ token: "t", respond: (n) => {
      if (n === 1) return [{ id: "private" }];
      throw Object.assign(new Error("revoked"), { status: 401 });
    } });
    const { live, last } = start(framework, fake);
    await settle();
    fake.emit("posts/*");
    await settle();
    assert.equal(last().expired, true);
    assert.deepEqual(last().items, []);
    live.close();
  });

  test(framework + ": a signed-in list checks its session without events, a guest list does not", async () => {
    for (const [token, grows] of [["t", true], ["", false]]) {
      const fake = fakeClient({ token });
      const live = modules[framework].createLiveList(fake.client, {
        collection: "posts", sort: "-created", onChange: () => {}, timing: { ...TIMING, sessionCheckMs: 40 },
      });
      await sleep(200);
      assert.equal(fake.calls.list > 1, grows, "token " + token);
      live.close();
      const after = fake.calls.list;
      await sleep(100);
      assert.equal(fake.calls.list, after, "no request after close");
    }
  });

  test(framework + ": an expired session clears records without a guest request", async () => {
    const fake = fakeClient({ token: "t" });
    const { live, last } = start(framework, fake);
    await settle();
    fake.client.authStore.isValid = false;
    fake.emit("posts/*");
    await settle();
    assert.equal(last().expired, true);
    assert.deepEqual(last().items, []);
    assert.equal(fake.calls.list, 1);
    live.close();
  });
}
