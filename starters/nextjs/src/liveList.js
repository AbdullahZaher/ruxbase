// Keeps the newest page of one collection current. The server stays the source of
// truth: every realtime notification only invalidates the page, which is then
// fetched again, so access rules, sorting and refill after deletes are the
// server's job. Use one SDK client per signed-in identity and close() the list
// when the identity changes.
export const PAGE_SIZE = 20;
const DEFAULT_TIMING = { coalesceMs: 100, jitterMs: 1000, retryMs: 1000, fallbackMs: 1500, sessionCheckMs: 60000 };
const MAX_RETRIES = 3;
const NO_ITEMS = Object.freeze([]);
export const INITIAL_STATE = Object.freeze({ items: NO_ITEMS, loading: true, error: null, live: null, expired: false });

const isTransient = (error) => error?.status === 0 || error?.status === 429 || error?.status >= 500;
const isDenied = (error) => error?.status === 401 || error?.status === 403;

export function createLiveList(client, { collection, sort, onChange, timing, random = Math.random }) {
  const { coalesceMs, jitterMs, retryMs, fallbackMs, sessionCheckMs } = { ...DEFAULT_TIMING, ...timing };
  const wasSignedIn = Boolean(client.authStore.token);
  let state = INITIAL_STATE;
  let timer = null;
  let inFlight = false;
  let dirty = false;
  let closed = false;
  let connected = false;
  let requested = false;
  let failures = 0;
  let fallback = null;
  let sessionCheck = null;

  function emit(patch) {
    if (closed) return;
    state = { ...state, ...patch };
    onChange(state);
  }

  // At most one timer and one request exist; anything arriving meanwhile is
  // remembered and served by the next request.
  function schedule(delay) {
    if (closed) return;
    requested = true;
    dirty = true;
    if (inFlight || timer !== null) return;
    timer = setTimeout(load, delay);
  }

  async function load() {
    timer = null;
    if (closed || inFlight) return;
    dirty = false;
    // An expired token would silently be answered as a guest.
    if (wasSignedIn && !client.authStore.isValid) {
      emit({ items: NO_ITEMS, loading: false, expired: true });
      return;
    }
    inFlight = true;
    emit({ loading: true });
    let retryDelay = null;
    try {
      const { items } = await client.collection(collection).getList(1, PAGE_SIZE, { sort, requestKey: null });
      failures = 0;
      emit({ items, error: null, loading: false });
    } catch (error) {
      // The server answers 401 once the token is revoked, e.g. by a password change.
      const rejected = wasSignedIn && error?.status === 401;
      emit({ error, loading: false, ...(isDenied(error) && { items: NO_ITEMS }), ...(rejected && { expired: true }) });
      if (isTransient(error) && failures < MAX_RETRIES) {
        retryDelay = retryMs * 2 ** failures++ + random() * jitterMs;
      }
    }
    inFlight = false;
    if (retryDelay !== null) schedule(retryDelay);
    else if (dirty) schedule(coalesceMs);
  }

  function onConnect() {
    // Events sent while disconnected are not replayed, so every reconnect reloads.
    schedule(connected ? random() * jitterMs : 0);
    connected = true;
  }

  function onResync(message) {
    if (!message?.collection || message.collection === collection) schedule(random() * jitterMs);
  }

  async function connect() {
    // The SDK waits 15 s for a connection that neither opens nor fails.
    fallback = setTimeout(() => { if (!requested) schedule(0); }, fallbackMs);
    const results = await Promise.allSettled([
      client.realtime.subscribe("PB_CONNECT", onConnect),
      client.realtime.subscribe("PB_RESYNC_REQUIRED", onResync),
      client.collection(collection).subscribe("*", () => schedule(coalesceMs + random() * coalesceMs)),
    ]);
    if (closed) return;
    emit({ live: results.every((result) => result.status === "fulfilled") });
    // Without a working connection there is no PB_CONNECT to start the first load.
    if (!requested) schedule(0);
  }

  function refresh() {
    failures = 0;
    clearTimeout(timer);
    timer = null;
    requested = true;
    dirty = true;
    if (!inFlight) load();
    // A failed first connection is not retried by the SDK.
    if (state.live === false) {
      client.realtime.unsubscribe().catch(() => {});
      emit({ live: null });
      connect();
    }
  }

  function close() {
    closed = true;
    clearTimeout(timer);
    clearTimeout(fallback);
    clearInterval(sessionCheck);
    timer = null;
    client.realtime.unsubscribe().catch(() => {});
    // unsubscribe() leaves a connection that is still opening. The SDK opens it
    // in a microtask, so stop it now and once more after that.
    client.realtime.disconnect?.();
    queueMicrotask(() => client.realtime.disconnect?.());
  }

  connect();
  // A revoked session stops receiving private events, so nothing else would
  // notice it in an idle window.
  if (wasSignedIn) sessionCheck = setInterval(() => schedule(random() * jitterMs), sessionCheckMs);
  return { refresh, invalidate: () => schedule(coalesceMs), close };
}
