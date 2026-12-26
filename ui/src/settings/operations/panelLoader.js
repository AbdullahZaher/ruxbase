// Load state for dashboard panels that fail, retry and refresh on their own.

export function panelState() {
    return { isLoading: false, data: null, error: "", loadedAt: "" };
}

/**
 * `state` is a (reactive) object created from panelState().
 * Server error texts are never shown; `message` is.
 */
export function createPanelLoader({ state, fetcher, onAccessLost, message }) {
    let latest = 0;

    async function load() {
        const current = ++latest;
        state.isLoading = true;

        try {
            const data = await fetcher();
            if (current !== latest) return;
            state.data = data;
            state.error = "";
            state.loadedAt = new Date().toISOString();
        } catch (err) {
            if (current !== latest || err?.isAbort) return;
            if (err?.status === 401 || err?.status === 403) {
                onAccessLost();
                return;
            }
            state.error = message;
        } finally {
            if (current === latest) state.isLoading = false;
        }
    }

    function clear() {
        latest++;
        Object.assign(state, panelState());
    }

    return { load, clear };
}

export function jobsPath({ queue, status, limit }) {
    const query = new URLSearchParams({ limit: String(limit) });
    if (queue) query.set("queue", queue);
    if (status) query.set("status", status);
    return `/api/studio/jobs?${query}`;
}

/**
 * Sends one replay at a time. Resolves to null when one is already running.
 * A lost or 5xx response is "uncertain": the server may have applied it, so the
 * request is never repeated automatically.
 */
export function createReplayer(send) {
    let isBusy = false;

    return async function replay(jobId) {
        if (isBusy) return null;
        isBusy = true;
        try {
            await send(jobId);
            return { ok: true, uncertain: false };
        } catch (err) {
            return { ok: false, uncertain: !err?.status || err.status >= 500 };
        } finally {
            isBusy = false;
        }
    };
}
