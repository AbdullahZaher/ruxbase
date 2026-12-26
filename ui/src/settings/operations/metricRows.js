// Turns the overview's metrics snapshot into labelled rows with units.

const UNAVAILABLE = "unavailable";

const count = (value) => (typeof value === "number" ? String(value) : UNAVAILABLE);
const millis = (value) => (typeof value === "number" ? `${value} ms` : UNAVAILABLE);

function bytes(value) {
    if (typeof value !== "number") return UNAVAILABLE;
    const units = ["B", "KiB", "MiB", "GiB", "TiB"];
    const power = value > 0 ? Math.min(units.length - 1, Math.floor(Math.log2(value) / 10)) : 0;
    return power === 0 ? `${value} B` : `${(value / 1024 ** power).toFixed(1)} ${units[power]}`;
}

function clusterState(cluster) {
    if (!cluster) return UNAVAILABLE;
    if (!cluster.enabled) return "Single node";
    return cluster.connected ? "Connected" : "Disconnected";
}

function retainedWAL(cluster) {
    if (!cluster) return UNAVAILABLE;
    if (cluster.realtimeSource !== "replication") return "not used by the hooks source";
    return bytes(cluster.retainedWALBytes);
}

// A count whose query failed arrives as 0 or empty and is named in "unavailable".
export function overviewCounts(data) {
    const known = (name, value) =>
        typeof value !== "number" || data.metrics?.unavailable?.includes(name) ? UNAVAILABLE : String(value);
    return {
        migrations: known("migrations", data.migrationsApplied),
        collections: known("collections", data.collectionsCount),
        buckets: known("buckets", data.buckets?.length),
    };
}

export function metricRows(metrics) {
    const pool = metrics?.dbPool;
    const runtime = metrics?.runtime;
    const cluster = metrics?.cluster;
    // The server names the values whose query failed.
    const isMissing = (name) => !!metrics?.unavailable?.includes(name);
    const jobs = isMissing("outbox") ? undefined : metrics?.jobs;

    return [
        { label: "Connections in use", value: count(pool?.inUse) },
        { label: "Idle connections", value: count(pool?.idle) },
        { label: "Open connections", value: count(pool?.openConnections) },
        // database/sql reports 0 for "no limit"
        { label: "Pool limit", value: pool?.maxOpenConnections === 0 ? "no limit" : count(pool?.maxOpenConnections) },
        { label: "Waits for a connection (since start)", value: count(pool?.waitCount) },
        { label: "Total wait for a connection", value: millis(pool?.waitDurationMs) },
        // 0 means the platform has no /proc to read it from
        { label: "Process memory (RSS)", value: bytes(runtime?.rssBytes || undefined) },
        { label: "Heap in use", value: bytes(runtime?.heapAllocBytes) },
        { label: "Goroutines", value: count(runtime?.goroutines) },
        { label: "Cluster", value: clusterState(cluster) },
        { label: "Realtime source", value: cluster?.realtimeSource || UNAVAILABLE },
        { label: "Retained WAL", value: isMissing("retainedWAL") ? UNAVAILABLE : retainedWAL(cluster) },
        { label: "Outbox pending", value: count(jobs?.outboxPending) },
        { label: "Outbox failed", value: count(jobs?.outboxFailed) },
    ];
}
