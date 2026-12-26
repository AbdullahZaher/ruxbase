import { settingsSidebar } from "../settingsSidebar";
import { metricRows, overviewCounts } from "./metricRows";
import { createPanelLoader, createReplayer, jobsPath, panelState } from "./panelLoader";

function statusLabelClass(status) {
    switch (String(status || "").toLowerCase()) {
        case "pass":
        case "completed":
        case "active":
        case "healthy":
            return "label success";
        case "warning":
        case "pending":
        case "running":
            return "label warning";
        case "danger":
        case "critical":
        case "blocked":
        case "failed":
        case "dead":
            return "label danger";
        default:
            return "label";
    }
}

const JOB_STATUSES = ["pending", "running", "completed", "failed", "dead"];
const JOB_LIMITS = [25, 50, 100, 200];
const AUDIT_LIMIT = 20;

function listRow(panel, icon, title, hint, ...extra) {
    return t.div(
        { className: () => `list-item ${panel.isLoading ? "faded" : ""}` },
        t.i({ className: icon, ariaHidden: true }),
        t.div(
            { className: "content" },
            t.span({ className: "txt-ellipsis" }, title),
            hint ? t.small({ className: "txt-hint" }, hint) : null,
        ),
        ...extra,
    );
}

// Heading, failure notice with retry, and the list of one independent panel.
function panelSection({ title, panel, retry, items, emptyText, render, toolbar }) {
    return t.div(
        { className: "col-lg-12" },
        t.div({ className: "flex gap-10 m-b-sm" }, t.div({ className: "txt-lg" }, title)),
        toolbar || null,
        () => {
            if (!panel.error) return null;
            return t.div(
                { className: "alert danger m-b-sm", role: "alert" },
                t.span(
                    null,
                    panel.data
                        ? `${panel.error} Showing data loaded at ${panel.loadedAt}.`
                        : panel.error,
                ),
                t.button({ type: "button", className: "btn sm outline m-l-sm", onclick: retry }, "Retry"),
            );
        },
        t.div(
            { className: "list" },
            t.div(
                { className: "list-content" },
                t.div(
                    { hidden: () => !panel.isLoading || !!panel.data, className: "list-item" },
                    t.div({ className: "skeleton-loader" }),
                ),
                t.div(
                    {
                        hidden: () => panel.isLoading || !panel.data || items().length > 0,
                        className: "list-item",
                    },
                    t.div({ className: "content block txt-hint" }, emptyText),
                ),
                () => (panel.data ? items().map(render) : null),
            ),
        ),
    );
}

export function pageOperations(route) {
    app.store.title = "Operations & Studio";

    const overview = store(panelState());
    const jobs = store(panelState());
    const audits = store(panelState());
    const projects = store(panelState());
    const filters = store({ queue: "", status: "", limit: JOB_LIMITS[0] });
    const replayState = store({ id: "" });

    // Own request keys, so a page that was left can't cancel its successor's requests.
    const pageId = app.utils.randomString();
    const get = (path, key) => app.pb.send(path, { method: "GET", requestKey: key + pageId });
    let isLeft = false;

    function loseAccess() {
        loaders.forEach((loader) => loader.clear());
        app.pb.cancelAllRequests();
        app.pb.authStore.clear();
    }

    const panel = (state, fetcher, message) =>
        createPanelLoader({ state, fetcher, message, onAccessLost: loseAccess });

    const overviewLoader = panel(
        overview,
        () => get("/api/studio/overview", "operations.overview"),
        "Could not load the operational overview.",
    );
    const jobsLoader = panel(
        jobs,
        async () => (await get(jobsPath(filters), "operations.jobs"))?.items || [],
        "Could not load durable jobs.",
    );
    const auditsLoader = panel(
        audits,
        async () => (await get(`/api/studio/audit?limit=${AUDIT_LIMIT}`, "operations.audit"))?.items || [],
        "Could not load the audit trail.",
    );
    const projectsLoader = panel(
        projects,
        async () => (await get("/api/control-plane/projects", "operations.projects"))?.items || [],
        "Could not load control plane projects.",
    );
    const loaders = [overviewLoader, jobsLoader, auditsLoader, projectsLoader];
    const loadAll = () => loaders.forEach((loader) => loader.load());

    // Results of the previous filter must not be read as results of the new one.
    function applyFilter(changes) {
        Object.assign(filters, changes);
        jobsLoader.clear();
        jobsLoader.load();
    }

    const replay = createReplayer((jobId) =>
        app.pb.send(`/api/studio/jobs/${encodeURIComponent(jobId)}/replay`, { method: "POST", requestKey: null })
    );

    async function replayJob(jobId) {
        replayState.id = jobId;
        const result = await replay(jobId);
        if (!result) return;
        replayState.id = "";

        if (result.ok) {
            app.toasts.success(`Requeued dead job ${jobId}.`);
        } else if (result.uncertain) {
            app.toasts.error(`The result of replaying ${jobId} is unknown. Check its status before trying again.`);
        } else {
            app.toasts.error(`Job ${jobId} was not replayed. It may no longer be dead.`);
        }
        if (isLeft) return;
        jobsLoader.load();
        overviewLoader.load();
        auditsLoader.load();
    }

    function confirmReplay(job) {
        app.modals.confirm(`Requeue dead job ${job.id} (${job.task})? It will run again.`, () => replayJob(job.id));
    }

    function overviewRows() {
        const data = overview.data;
        if (!data) return [];

        const blockers = data.releaseBlockers;
        const counts = data.metrics?.unavailable?.includes("jobs") ? null : data.metrics?.jobs;
        const dead = counts?.dead ?? 0;
        const totals = overviewCounts(data);

        return [
            listRow(
                overview,
                "ri-shield-check-line",
                "Local release-blocker check",
                `Migrations: ${totals.migrations}, collections: ${totals.collections}. `
                    + "Not a production authorization.",
                t.span(
                    { className: statusLabelClass(blockers ? (blockers.passed ? "pass" : "blocked") : "") },
                    blockers ? (blockers.passed ? "PASS" : "BLOCKED") : "UNAVAILABLE",
                ),
            ),
            listRow(
                overview,
                "ri-database-2-line",
                "PostgreSQL connections",
                `${data.metrics?.database?.activeBackends || "unavailable"} active backends`,
                t.span({ className: "label" }, `Buckets: ${totals.buckets}`),
            ),
            listRow(
                overview,
                "ri-stack-line",
                "Durable job queue summary",
                counts
                    ? `pending: ${counts.pending ?? 0}, failed: ${counts.failed ?? 0}, dead: ${dead}`
                    : "Job counts are unavailable.",
                t.span(
                    { className: statusLabelClass(dead > 0 ? "dead" : "") },
                    counts ? `${dead} dead` : "unavailable",
                ),
            ),
        ];
    }

    function metricDetails() {
        return t.details(
            { className: "accordion m-t-sm", hidden: () => !overview.data },
            t.summary(null, t.i({ className: "ri-pulse-line", ariaHidden: true }), t.span({ className: "txt" }, "Runtime details")),
            () => {
                const metrics = overview.data?.metrics;
                return t.div(
                    null,
                    t.p(
                        { className: "txt-hint" },
                        `Snapshot ${metrics?.timestamp || "unavailable"}, node ${metrics?.nodeId || "unavailable"}. `,
                        t.a({ href: "#/settings" }, "Realtime settings"),
                    ),
                    t.div(
                        { className: "list" },
                        t.div(
                            { className: "list-content" },
                            metricRows(metrics).map((row) =>
                                t.div(
                                    { className: "list-item" },
                                    t.div({ className: "content" }, t.span(null, row.label)),
                                    t.span({ className: "txt-code txt-nowrap" }, row.value),
                                )
                            ),
                        ),
                    ),
                );
            },
        );
    }

    function jobFilters() {
        return t.div(
            { className: "flex gap-10 m-b-sm" },
            t.div(
                { className: "field" },
                t.label({ htmlFor: "operations.queue" }, "Queue (exact name)"),
                t.input({
                    id: "operations.queue",
                    type: "search",
                    value: () => filters.queue,
                    onchange: (e) => applyFilter({ queue: e.target.value.trim() }),
                }),
            ),
            t.div(
                { className: "field" },
                t.label({ htmlFor: "operations.status" }, "Status"),
                t.select(
                    { id: "operations.status", onchange: (e) => applyFilter({ status: e.target.value }) },
                    t.option({ value: "" }, "All"),
                    JOB_STATUSES.map((status) => t.option({ value: status }, status)),
                ),
            ),
            t.div(
                { className: "field" },
                t.label({ htmlFor: "operations.limit" }, "Rows"),
                t.select(
                    { id: "operations.limit", onchange: (e) => applyFilter({ limit: Number(e.target.value) }) },
                    JOB_LIMITS.map((limit) => t.option({ value: limit }, String(limit))),
                ),
            ),
        );
    }

    function jobRow(job) {
        const action = job.status !== "dead" ? null : t.nav(
            { className: "actions" },
            t.button(
                {
                    type: "button",
                    ariaLabel: app.attrs.tooltip("Replay dead job"),
                    className: () => `btn sm circle secondary transparent ${replayState.id === job.id ? "loading" : ""}`,
                    disabled: () => !!replayState.id,
                    onclick: () => confirmReplay(job),
                },
                t.i({ className: "ri-restart-line", ariaHidden: true }),
            ),
        );

        return listRow(
            jobs,
            "ri-cpu-line",
            `${job.task} (${job.id})`,
            `queue: ${job.queue}, attempts: ${job.attempts}/${job.maxRetries}`,
            t.span({ className: statusLabelClass(job.status) }, job.status),
            action,
        );
    }

    function jobsTitle() {
        const total = jobs.data?.length;
        if (total === undefined) return "Durable jobs";
        return total >= filters.limit
            ? `Durable jobs (newest ${total}, more may match)`
            : `Durable jobs (${total})`;
    }

    loadAll();

    return t.div(
        {
            pbEvent: "pageOperations",
            className: "page page-operations-settings",
            onunmount: () => {
                isLeft = true;
                loaders.forEach((loader) => loader.clear());
            },
        },
        settingsSidebar(),
        t.div(
            { className: "page-content full-height" },
            t.header(
                { className: "page-header" },
                t.nav(
                    { className: "breadcrumbs" },
                    t.div({ className: "breadcrumb-item" }, "Settings"),
                    t.div({ className: "breadcrumb-item" }, () => app.store.title),
                ),
            ),
            t.div(
                { className: "wrapper m-b-base" },
                t.div(
                    { className: "grid" },
                    t.div(
                        { className: "col-lg-12 flex gap-10" },
                        t.div({ className: "txt-lg" }, "Platform operations, diagnostics and audit"),
                        app.components.refreshButton({
                            className: "btn sm transparent secondary circle tooltip-bottom",
                            onclick: loadAll,
                        }),
                    ),
                    panelSection({
                        title: "Overview",
                        panel: overview,
                        retry: () => overviewLoader.load(),
                        items: overviewRows,
                        emptyText: "No operational overview loaded.",
                        render: (row) => row,
                    }),
                    t.div({ className: "col-lg-12" }, metricDetails()),
                    panelSection({
                        title: () => `Active alerts${overview.data ? ` (${overview.data.alerts?.length || 0})` : ""}`,
                        panel: overview,
                        retry: () => overviewLoader.load(),
                        items: () => overview.data?.alerts || [],
                        emptyText: "No active operational alerts.",
                        render: (alert) =>
                            listRow(
                                overview,
                                "ri-alarm-warning-line",
                                alert.code,
                                alert.message,
                                t.span(
                                    { className: statusLabelClass(alert.severity) },
                                    String(alert.severity || "info").toUpperCase(),
                                ),
                            ),
                    }),
                    panelSection({
                        title: jobsTitle,
                        panel: jobs,
                        retry: () => jobsLoader.load(),
                        items: () => jobs.data || [],
                        emptyText: "No jobs match.",
                        render: jobRow,
                        toolbar: jobFilters(),
                    }),
                    panelSection({
                        title: () => `Admin audit trail (latest ${AUDIT_LIMIT})`,
                        panel: audits,
                        retry: () => auditsLoader.load(),
                        items: () => audits.data || [],
                        emptyText: "No administrative audit entries recorded.",
                        render: (log) =>
                            listRow(
                                audits,
                                "ri-history-line",
                                `${log.action} ${log.resource}${log.targetId ? ` (${log.targetId})` : ""}`,
                                `${log.actorEmail || log.actorId || "system"} · ${log.created}`,
                            ),
                    }),
                    panelSection({
                        title: () => `Control plane projects${projects.data ? ` (${projects.data.length})` : ""}`,
                        panel: projects,
                        retry: () => projectsLoader.load(),
                        items: () => projects.data || [],
                        emptyText: "Single-project mode active (no optional control plane projects registered).",
                        render: (project) =>
                            listRow(
                                projects,
                                "ri-server-line",
                                `${project.slug} (${project.environment})`,
                                `DB=${project.dbName}, Role=${project.dbRole}`,
                                t.span({ className: statusLabelClass(project.status) }, project.status),
                            ),
                    }),
                ),
            ),
            t.footer({ className: "page-footer" }, app.components.credits()),
        ),
    );
}
