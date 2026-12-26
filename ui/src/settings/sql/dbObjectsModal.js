import { createPanelLoader, panelState } from "../operations/panelLoader";
import { detailTable, functionRow, tableRow } from "./dbObjectRows";
import { emptyMessage, functionScope, matching, overloadCounts, page, tableDetail } from "./dbObjects";

// The default schema of the endpoints.
const SCHEMA = "public";
// Rows rendered per step, so that a large schema doesn't stall the dialog.
const PAGE_SIZE = 100;

export function openDatabaseObjectsModal() {
    const modal = databaseObjectsModal();
    document.body.appendChild(modal);
    app.modals.open(modal);
}

// A server without the route (404) hides the section instead of failing.
async function optionalList(path, requestKey) {
    try {
        return { items: (await app.pb.send(path, { method: "GET", requestKey })) || [], isMissing: false };
    } catch (err) {
        if (err?.status !== 404) throw err;
        return { items: [], isMissing: true };
    }
}

function databaseObjectsModal() {
    const uniqueId = "db_objects_" + app.utils.randomString();
    const tables = store(panelState());
    const functions = store(panelState());
    const detail = store(panelState());
    const view = store({
        term: "",
        selected: "",
        scope: "all",
        limits: { tables: PAGE_SIZE, functions: PAGE_SIZE },
    });

    function loseAccess() {
        loaders.forEach((loader) => loader.clear());
        app.modals.close();
        app.pb.authStore.clear();
    }

    const loader = (state, fetcher, message) =>
        createPanelLoader({ state, fetcher, message, onAccessLost: loseAccess });

    const tablesLoader = loader(
        tables,
        () => optionalList(`/api/ruxbase/tables?schema=${SCHEMA}`, uniqueId + "tables"),
        "Could not load tables.",
    );
    const functionsLoader = loader(
        functions,
        () => optionalList(`/api/ruxbase/rpc/functions?schema=${SCHEMA}`, uniqueId + "functions"),
        "Could not load functions.",
    );
    let selectedSummary = null;
    const detailLoader = loader(
        detail,
        async () => {
            const summary = selectedSummary;
            const response = await app.pb.send(`/api/ruxbase/tables/${encodeURIComponent(summary.name)}`, {
                method: "GET",
                requestKey: uniqueId + "detail",
            });
            const model = tableDetail(summary, response);
            if (!model) throw new Error("name resolves to another object");
            return model;
        },
        "Details are not available for this relation.",
    );
    const loaders = [tablesLoader, functionsLoader, detailLoader];

    function select(summary) {
        const wasSelected = view.selected === summary.name;
        detailLoader.clear();
        view.selected = wasSelected ? "" : summary.name;
        if (wasSelected) return;
        selectedSummary = summary;
        detailLoader.load();
    }

    function resetLimits() {
        view.limits.tables = PAGE_SIZE;
        view.limits.functions = PAGE_SIZE;
    }

    function notice(panel, retry) {
        return () => {
            if (panel.isLoading) {
                return t.div({ className: "skeleton-loader", role: "status", ariaLabel: "Loading" });
            }
            if (!panel.error) return null;
            return t.div(
                { className: "alert danger", role: "alert" },
                t.span(null, panel.error),
                t.button({ type: "button", className: "btn sm outline m-l-sm", onclick: retry }, "Retry"),
            );
        };
    }

    function detailBlock() {
        return t.div(
            { className: "content block" },
            notice(detail, () => detailLoader.load()),
            () => (detail.data ? detailTable(detail.data) : null),
        );
    }

    // key: "tables" or "functions"
    function list(key, items, total, row) {
        const { visible, remaining } = page(items, view.limits[key]);
        return t.div(
            { className: "list" },
            t.div(
                { className: "list-content" },
                visible.length
                    ? visible.map(row)
                    : t.div({ className: "list-item txt-hint" }, emptyMessage(key, total)),
            ),
            remaining
                ? t.button(
                    { type: "button", className: "btn sm outline", onclick: () => (view.limits[key] += PAGE_SIZE) },
                    `Show more (${remaining} hidden)`,
                )
                : null,
        );
    }

    function section(title, panel, retry, content) {
        return t.div(
            { className: "m-t-base" },
            t.p({ className: "txt-bold" }, title),
            notice(panel, retry),
            () => {
                if (!panel.data) return null;
                if (panel.data.isMissing) {
                    return t.p({ className: "txt-hint" }, "Not available on this server.");
                }
                return content(panel.data.items);
            },
        );
    }

    function tableList(items) {
        const rows = {
            onSelect: select,
            detailBlock,
        };
        return list("tables", matching(items, view.term), items.length, (table) =>
            tableRow(table, { ...rows, isSelected: () => view.selected === table.name }));
    }

    function functionList(items) {
        const overloads = overloadCounts(items);
        const found = matching(functionScope(items, view.scope), view.term);
        return list("functions", found, items.length, (fn) => functionRow(fn, overloads));
    }

    function scopeField() {
        const option = (value, label) => t.option({ value, selected: () => view.scope === value }, label);
        return t.div(
            { className: "field" },
            t.label({ htmlFor: uniqueId + "scope" }, "Functions"),
            t.select(
                {
                    id: uniqueId + "scope",
                    onchange: (e) => {
                        view.scope = e.target.value;
                        resetLimits();
                    },
                },
                option("all", "All"),
                option("user", "User-defined"),
                option("extension", "Extension-owned"),
            ),
        );
    }

    tablesLoader.load();
    functionsLoader.load();

    return t.div(
        {
            pbEvent: "databaseObjectsModal",
            className: "modal lg db-objects-modal",
            onafterclose: (el) => {
                loaders.forEach((l) => l.clear());
                el?.remove();
            },
        },
        t.header({ className: "modal-header" }, t.h5(null, "Database objects")),
        t.div(
            { className: "modal-content" },
            t.p(
                { className: "txt-hint" },
                `Read-only metadata of the "${SCHEMA}" schema. Nothing is changed, exposed or executed.`,
            ),
            t.div(
                { className: "field" },
                t.label({ htmlFor: uniqueId + "term" }, "Filter by name, signature or extension"),
                t.input({
                    id: uniqueId + "term",
                    type: "search",
                    value: () => view.term,
                    oninput: (e) => {
                        view.term = e.target.value;
                        resetLimits();
                    },
                }),
            ),
            scopeField(),
            section("Tables and views", tables, () => tablesLoader.load(), tableList),
            section("Functions", functions, () => functionsLoader.load(), functionList),
        ),
        t.footer(
            { className: "modal-footer" },
            t.button(
                { type: "button", className: "btn transparent m-r-auto", onclick: () => app.modals.close() },
                t.span({ className: "txt" }, "Close"),
            ),
        ),
    );
}
