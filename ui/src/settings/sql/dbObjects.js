// Read-only view models of the native table and function metadata endpoints.
// Defaults, check clauses, index definitions and function bodies are left out.

// The detail endpoint rejects other names.
export function canInspect(name) {
    return /^[A-Za-z0-9_]+$/.test(name) && !/^(_|pg_|information_schema)/i.test(name);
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
            ...ofType("FOREIGN KEY").map(
                (c) => `(${(c.Columns || []).join(", ")}) references ${c.RefTable} (${(c.RefColumns || []).join(", ")})`,
            ),
        ],
    };
}

// Input types only: argument defaults can hold values, and the server cannot
// pair names with types when a function has OUT parameters.
export function signature(fn) {
    const args = (fn.parameters || []).map((p) => p.dataType).join(", ");
    const returns = fn.returnsSet ? `setof ${fn.returnType}` : fn.returnType;
    return `${fn.schema}.${fn.name}(${args}) returns ${returns}`;
}

export function tableKind(kind) {
    return { r: "table", p: "partitioned table", v: "view", m: "materialized view" }[kind] || "relation";
}

export function matching(items, term) {
    const needle = term.trim().toLowerCase();
    return needle ? items.filter((item) => item.name.toLowerCase().includes(needle)) : items;
}
