// Qualification-only client for the identifier visibility protocol.
// The official PocketBase SDK is unchanged.
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const MAX_IDS = 5000;
const MAX_RESPONSE = 16 * 1024 * 1024;
const encoder = new TextEncoder();

export class VisibilitySyncError extends Error {
    constructor(code, status = 0) {
        super(code);
        this.name = "VisibilitySyncError";
        this.code = code;
        this.status = status;
    }
}

function validLabel(value) {
    return typeof value === "string" && value.length > 0 &&
        encoder.encode(value).length <= 256 && value.trim() === value;
}

function validIDs(ids) {
    return Array.isArray(ids) && ids.length <= MAX_IDS &&
        ids.every(id => typeof id === "string" && id.length > 0 &&
            encoder.encode(id).length <= 256) && new Set(ids).size === ids.length;
}

function validState(state) {
    return state && state.version === 1 && UUID.test(state.stream) &&
        typeof state.stream === "string" &&
        typeof state.ackId === "string" && (state.ackId === "" || UUID.test(state.ackId)) &&
        typeof state.pendingAck === "string" && (state.pendingAck === "" || UUID.test(state.pendingAck)) &&
        (!state.pendingAck || state.pendingAck !== state.ackId) &&
        validIDs(state.visible) && (state.ackId || state.pendingAck || state.visible.length === 0);
}

async function boundedJSON(response) {
    const reader = response.body?.getReader();
    if (!reader) throw new VisibilitySyncError("invalid_response");
    const chunks = [];
    let length = 0;
    try {
        while (true) {
            const { done, value } = await reader.read();
            if (done) break;
            length += value.byteLength;
            if (length > MAX_RESPONSE) throw new VisibilitySyncError("response_limit");
            chunks.push(value);
        }
        const bytes = new Uint8Array(length);
        let offset = 0;
        for (const chunk of chunks) {
            bytes.set(chunk, offset);
            offset += chunk.byteLength;
        }
        try {
            return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
        } catch {
            throw new VisibilitySyncError("invalid_response");
        }
    } finally {
        // Cancel a partially read oversized or failed body.
        try { await reader.cancel(); } catch { /* preserve original result */ }
        reader.releaseLock();
    }
}

function validDelivery(data, state) {
    if (!data || typeof data.ackId !== "string" || !UUID.test(data.ackId) ||
        data.ackId === state.ackId || !validIDs(data.visible) || !validIDs(data.removed)) return false;
    const present = new Set(data.visible);
    const removed = new Set(data.removed);
    const expected = state.visible.filter(id => !present.has(id));
    return expected.length === removed.size && expected.every(id => removed.has(id));
}

/**
 * Storage contract:
 * store.runExclusive(key, callback) serializes the ENTIRE callback across
 * all clients/tabs/processes for the key, including across asynchronous
 * HTTP calls. It supplies {load(), save(value)}. Each save is an atomic,
 * durable replacement of the complete local state and resolves only after
 * commit; save(null) clears it. Do not implement this as an uncommitted
 * transaction spanning the callback: ACK must follow a committed save.
 * A real application must protect storage and provide an appropriate
 * cross-context lock. The client never stores the authorization token.
 *
 * principal and collection identify the local namespace, not server claims.
 * Supply the authenticated principal and actual configured collection;
 * create a new client on identity/token changes and clear old state on logout.
 */
export class ExperimentalVisibilityClient {
    #origin;
    #tenant;
    #token;
    #store;
    #key;
    #fetch;

    constructor({ baseURL, tenant, principal, collection, token, store, fetchImpl = globalThis.fetch }) {
        const url = new URL(baseURL);
        const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
        if ((url.protocol !== "https:" && !(url.protocol === "http:" && loopback)) ||
            url.username || url.password || url.pathname !== "/" || url.search || url.hash ||
            !validLabel(tenant) || !validLabel(principal) || !validLabel(collection) ||
            typeof token !== "string" || !token || /[\r\n]/.test(token) ||
            typeof store?.runExclusive !== "function" || typeof fetchImpl !== "function") {
            throw new VisibilitySyncError("invalid_configuration");
        }
        this.#origin = url.origin;
        this.#tenant = tenant;
        this.#token = token;
        this.#store = store;
        this.#fetch = fetchImpl;
        this.#key = JSON.stringify(["ruxbase-visibility-v1", url.origin, principal, tenant, collection]);
    }

    async #request(action, body, status) {
        const response = await this.#fetch(this.#origin + "/api/realtime/sync/v1/visibility/" + action, {
            method: "POST",
            headers: {
                "Content-Type": "application/json",
                "Authorization": this.#token,
                "X-Tenant-Id": this.#tenant,
            },
            body: JSON.stringify(body),
            credentials: "omit",
            cache: "no-store",
            redirect: "error",
            signal: AbortSignal.timeout(20000),
        });
        if (response.status !== status) {
            try { await response.body?.cancel(); } catch { /* ignore body failure */ }
            const code = [401, 403, 409].includes(response.status) ? "reset_required" :
                response.status === 429 ? "capacity" : "request_failed";
            throw new VisibilitySyncError(code, response.status);
        }
        if (status === 204) return;
        return boundedJSON(response);
    }

    // Clears the local identifier set and checkpoint atomically. The old
    // server stream expires naturally; there is no server close endpoint.
    async clear() {
        return this.#store.runExclusive(this.#key, async tx => {
            await tx.save(null);
        });
    }

    // One call commits a complete identifier set and acknowledges it. If a
    // previous call lost its ACK response, retry that ACK before another pull.
    // The caller must not interpret these IDs as record bodies or cache them
    // separately from the scoped durable state. No automatic retry loop.
    async sync() {
        return this.#store.runExclusive(this.#key, async tx => {
            try {
                let state = await tx.load();
                if (state == null) {
                    const opened = await this.#request("open", {}, 200);
                    if (!opened || typeof opened.stream !== "string" || !UUID.test(opened.stream)) {
                        throw new VisibilitySyncError("invalid_response");
                    }
                    state = { version: 1, stream: opened.stream, ackId: "", pendingAck: "", visible: [] };
                    await tx.save(state);
                } else if (!validState(state)) {
                    throw new VisibilitySyncError("reset_required");
                }
                if (!state.pendingAck) {
                    const delivery = await this.#request("pull", { stream: state.stream, ackId: state.ackId }, 200);
                    if (!validDelivery(delivery, state)) throw new VisibilitySyncError("invalid_response");
                    state = { ...state, pendingAck: delivery.ackId, visible: [...delivery.visible] };
                    // Durability barrier: if save fails, no ACK is sent.
                    await tx.save(state);
                }
                await this.#request("ack", { stream: state.stream, ackId: state.pendingAck }, 204);
                state = { ...state, ackId: state.pendingAck, pendingAck: "" };
                await tx.save(state);
                return [...state.visible];
            } catch (error) {
                if (error instanceof VisibilitySyncError && error.code === "reset_required") {
                    await tx.save(null);
                }
                throw error;
            }
        });
    }
}
