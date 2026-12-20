package core

import (
	"ganigeorgiev.com/pocketbase/dbx"
)

// TableIdIsPrimaryKey reports whether the id column is the sole primary key of
// the table, so that every id is unique and not null. Primary keys are not
// inherited, and a query of a parent table also reads its child tables, so a
// table with children is reported as not unique. An exposed native table has no
// such guarantee, and a missing table reports false (fail closed).
func TableIdIsPrimaryKey(app App, tableName string) (bool, error) {
	var isPrimaryKey bool
	err := app.DB().NewQuery(`
		SELECT EXISTS (
			SELECT 1
			FROM pg_catalog.pg_index i
			JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
			WHERE i.indrelid = to_regclass(quote_ident({:tableName}))
			AND i.indisprimary
			AND i.indnatts = 1
			AND a.attname = 'id'
			AND NOT EXISTS (
				SELECT 1 FROM pg_catalog.pg_inherits h WHERE h.inhparent = i.indrelid
			)
		)
	`).Bind(dbx.Params{"tableName": tableName}).Row(&isPrimaryKey)
	if err != nil {
		return false, err
	}

	return isPrimaryKey, nil
}
