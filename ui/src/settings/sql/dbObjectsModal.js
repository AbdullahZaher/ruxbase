import { createPanelLoader, panelState } from "../operations/panelLoader";
import { canInspect, matching, signature, tableDetail, tableKind } from "./dbObjects";

// The default schema of the endpoints.
const SCHEMA = "public";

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
    const view = store({ term: "", selected: "" });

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

    function notice(panel, retry) {
        return () => {
            if (panel.isLoading) return t.div({ className: "skeleton-loader" });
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
            () => {
                const model = detail.data;
                if (!model) return null;
                return t.div(
                    null,
                    t.table(
                        { className: "table" },
                        t.thead(null, t.tr(null, t.th(null, "Column"), t.th(null, "Type"), t.th(null, "Nullable"))),
                        t.tbody(
                            null,
                            model.columns.map((column) =>
                                t.tr(
                                    null,
                                    t.td(null, column.isPrimaryKey ? `${column.name} (key)` : column.name),
                                    t.td({ className: "txt-code" }, column.type),
                                    t.td(null, column.isNullable ? "yes" : "no"),
                                )
                            ),
                        ),
                    ),
                    model.keys.map((key) => t.div({ className: "txt-code txt-hint" }, key)),
                );
            },
        );
    }

    function tableRow(table) {
        const label = [
            tableKind(table.kind),
            table.isExposed ? "exposed" : "not exposed",
            table.rowSecurity ? "row security" : "",
        ].filter(Boolean).join(", ");

        return t.div(
            null,
            t.div(
                { className: "list-item" },
                t.div(
                    { className: "content" },
                    canInspect(table.name)
                        ? t.button(
                            {
                                type: "button",
                                className: "link-hint",
                                ariaExpanded: () => String(view.selected === table.name),
                                onclick: () => select(table),
                            },
                            `${table.schema}.${table.name}`,
                        )
                        : t.span(null, `${table.schema}.${table.name}`),
                ),
                t.small({ className: "txt-hint" }, label),
            ),
            () => (view.selected === table.name ? detailBlock() : null),
        );
    }

    function functionRow(fn) {
        const label = [
            fn.volatility?.toLowerCase(),
            fn.securityDefiner ? "security definer" : "",
            fn.isExposed ? "exposed" : "not exposed",
        ].filter(Boolean).join(", ");

        return t.div(
            { className: "list-item" },
            t.div({ className: "content" }, t.span({ className: "txt-code" }, signature(fn))),
            t.small({ className: "txt-hint" }, label),
        );
    }

    function section(title, panel, retry, row) {
        return t.div(
            { className: "m-t-base", hidden: () => !!panel.data?.isMissing },
            t.p({ className: "txt-bold" }, title),
            notice(panel, retry),
            () => {
                if (!panel.data) return null;
                const items = matching(panel.data.items, view.term);
                return t.div(
                    { className: "list" },
                    t.div(
                        { className: "list-content" },
                        items.length
                            ? items.map(row)
                            : t.div({ className: "list-item txt-hint" }, "Nothing found."),
                    ),
                );
            },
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
                t.label({ htmlFor: uniqueId + "term" }, "Filter by name"),
                t.input({
                    id: uniqueId + "term",
                    type: "search",
                    value: () => view.term,
                    oninput: (e) => (view.term = e.target.value),
                }),
            ),
            section("Tables and views", tables, () => tablesLoader.load(), tableRow),
            section("Functions", functions, () => functionsLoader.load(), functionRow),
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
