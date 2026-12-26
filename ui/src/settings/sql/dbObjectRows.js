import { canInspect, exposureLabel, identity, qualifiedName, signature, tableKind } from "./dbObjects";

function copyControl(value) {
    const button = app.components.copyButton(value);
    // the shared button is skipped by the keyboard by default
    button.tabIndex = 0;
    button.setAttribute("aria-label", `Copy ${value}`);
    return button;
}

export function detailTable(model) {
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
}

export function tableRow(table, { isSelected, onSelect, detailBlock }) {
    const inspectable = canInspect(table.name);
    const label = [
        tableKind(table.kind),
        table.isExposed ? "exposed" : "not exposed",
        table.rowSecurity ? "row security" : "",
        inspectable ? "" : "no details for this name",
    ].filter(Boolean).join(", ");
    const name = `${table.schema}.${table.name}`;

    return t.div(
        null,
        t.div(
            { className: "list-item" },
            t.div(
                { className: "content" },
                inspectable
                    ? t.button(
                        {
                            type: "button",
                            className: "link-hint",
                            ariaExpanded: () => String(isSelected()),
                            onclick: () => onSelect(table),
                        },
                        name,
                    )
                    : t.span(null, name),
                copyControl(qualifiedName(table.schema, table.name)),
            ),
            t.small({ className: "txt-hint" }, label),
        ),
        () => (isSelected() ? detailBlock() : null),
    );
}

export function functionRow(fn, overloads) {
    const count = overloads.get(qualifiedName(fn.schema, fn.name)) || 1;
    const label = [
        fn.volatility?.toLowerCase(),
        fn.securityDefiner ? "security definer" : "",
        fn.extension ? `extension ${fn.extension}` : "user-defined",
        count > 1 ? `${count} overloads` : "",
        exposureLabel(fn, count),
    ].filter(Boolean).join(", ");

    return t.div(
        { className: "list-item" },
        t.div(
            { className: "content" },
            t.span({ className: "txt-code" }, signature(fn)),
            copyControl(identity(fn)),
        ),
        t.small({ className: "txt-hint" }, label),
    );
}
