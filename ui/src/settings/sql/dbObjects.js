// Read-only view models of the native table and function metadata endpoints.
// Defaults, check clauses, index definitions and function bodies are left out.

// The detail endpoint rejects other names.
export function canInspect(name) {
    return /^[A-Za-z0-9_]+$/.test(name) && !/^(_|pg_|information_schema)/i.test(name);
}

// Plain lowercase identifiers need no quoting.
export function quoteIdentifier(name) {
    return /^[a-z_][a-z0-9_$]*$/.test(name) ? name : `"${name.replaceAll('"', '""')}"`;
}

export function qualifiedName(schema, name) {
    return `${quoteIdentifier(schema)}.${quoteIdentifier(name)}`;
}

function foreignKey(c) {
    const target = c.RefSchema ? qualifiedName(c.RefSchema, c.RefTable) : c.RefTable;
    return `(${(c.Columns || []).join(", ")}) references ${target} (${(c.RefColumns || []).join(", ")})`;
}

/**
 * The detail endpoint resolves a bare name through the search_path, so an answer
 * about another object with the same name is rejected (null).
 */
export function tableDetail(summary, response) {
    const table = response?.table;
    if (!table || table.Schema !== summary.schema || table.Name !== summary.name) return null;

    const constraints = table.Constraints || [];
    const ofType = (type) => constraints.filter((c) => c.Type === type);

    return {
        columns: (table.Columns || []).map((column) => ({
            name: column.Name,
            type: column.DataType,
            isNullable: column.IsNullable === "YES",
            isPrimaryKey: !!column.IsPrimaryKey,
        })),
        keys: [
            ...ofType("PRIMARY KEY").map((c) => `primary key (${(c.Columns || []).join(", ")})`),
            ...ofType("UNIQUE").map((c) => `unique (${(c.Columns || []).join(", ")})`),
            ...ofType("FOREIGN KEY").map(foreignKey),
        ],
    };
}

// Input types only: argument defaults can hold values, and the server cannot
// pair names with types when a function has OUT parameters.
function argumentTypes(fn) {
    return (fn.parameters || []).map((p) => p.dataType).join(", ");
}

// The input types tell overloads apart.
export function identity(fn) {
    return `${qualifiedName(fn.schema, fn.name)}(${argumentTypes(fn)})`;
}

export function signature(fn) {
    const returns = fn.returnsSet ? `setof ${fn.returnType}` : fn.returnType;
    return `${identity(fn)} returns ${returns}`;
}

// The server rejects calls to a name that matches several functions.
export function exposureLabel(fn, overloads) {
    if (!fn.isExposed) {
        return "not exposed";
    }
    return overloads > 1 ? "exposed name, calls rejected while overloaded" : "exposed";
}

// How many functions share each qualified name.
export function overloadCounts(functions) {
    return functions.reduce((counts, fn) => {
        const name = qualifiedName(fn.schema, fn.name);
        return counts.set(name, (counts.get(name) || 0) + 1);
    }, new Map());
}

export function tableKind(kind) {
    return { r: "table", p: "partitioned table", v: "view", m: "materialized view" }[kind] || "relation";
}

function searchText(item) {
    const name = item.schema ? `${item.schema}.${item.name}` : item.name;
    const args = item.parameters ? `(${argumentTypes(item)})` : "";
    return `${name}${args} ${item.extension || ""}`.toLowerCase();
}

export function matching(items, term) {
    const needle = term.trim().toLowerCase();
    return needle ? items.filter((item) => searchText(item).includes(needle)) : items;
}

// scope: "all", "user" or "extension"
export function functionScope(functions, scope) {
    if (scope === "all") return functions;
    return functions.filter((fn) => !!fn.extension === (scope === "extension"));
}

export function page(items, limit) {
    return { visible: items.slice(0, limit), remaining: Math.max(items.length - limit, 0) };
}

export function emptyMessage(noun, total) {
    return total ? `No ${noun} match the filter.` : `No ${noun} in the "public" schema.`;
}
