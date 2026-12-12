package core

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tools/dbutils"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

// SyncRecordTableSchema compares the two provided collections
// and applies the necessary related record table changes.
//
// If oldCollection is null, then only newCollection is used to create the record table.
//
// This method is automatically invoked as part of a collection create/update/delete operation.
func (app *BaseApp) SyncRecordTableSchema(newCollection *Collection, oldCollection *Collection) error {
	if newCollection.IsView() {
		return nil // nothing to sync since views don't have records table
	}

	txErr := app.RunInTransaction(func(txApp App) error {
		// ruxbase: direct schema synchronization also requires detachment.
		if err := syncjournal.GuardCollectionChange(context.Background(), txApp.DB(), newCollection.Id, newCollection.Name); err != nil {
			return err
		}
		if oldCollection != nil && (oldCollection.Id != newCollection.Id || oldCollection.Name != newCollection.Name) {
			if err := syncjournal.GuardCollectionChange(context.Background(), txApp.DB(), oldCollection.Id, oldCollection.Name); err != nil {
				return err
			}
		}

		// ruxbase: the first vector field creates the pgvector extension
		if err := ensureVectorExtension(txApp, newCollection); err != nil {
			return err
		}

		// create
		// -----------------------------------------------------------
		if oldCollection == nil || !app.HasTable(oldCollection.Name) {
			tableName := newCollection.Name

			// ruxbase: if the table already exists (eg. native PostgreSQL table exposed as a collection),
			// skip CreateTable and preserve existing native schema and data
			if !app.HasTable(tableName) {
				fields := newCollection.Fields

				cols := make(map[string]string, len(fields))

				// add fields definition
				for _, field := range fields {
					cols[field.GetName()] = field.ColumnType(app)
				}

				// create table
				if _, err := txApp.DB().CreateTable(tableName, cols).Execute(); err != nil {
					return err
				}
			}

			// ruxbase: the realtime events of the new table
			if err := addTableToRealtimePublication(txApp, tableName); err != nil {
				return err
			}

			if err := createCollectionIndexes(txApp, newCollection); err != nil {
				return err
			}

			// ruxbase: capture follows collection creation and rename atomically.
			if err := syncRealtimeCapture(txApp, newCollection); err != nil {
				return err
			}
			return syncNativeForeignKeys(txApp, newCollection)
		}

		// update
		// -----------------------------------------------------------
		oldTableName := oldCollection.Name
		newTableName := newCollection.Name
		oldFields := oldCollection.Fields
		newFields := newCollection.Fields

		needTableRename := !strings.EqualFold(oldTableName, newTableName)

		var needIndexesUpdate bool
		if needTableRename ||
			oldFields.String() != newFields.String() ||
			oldCollection.Indexes.String() != newCollection.Indexes.String() {
			needIndexesUpdate = true
		}

		if needIndexesUpdate {
			// drop old indexes (if any)
			if err := dropCollectionIndexes(txApp, oldCollection); err != nil {
				return err
			}
		}

		// check for renamed table
		if needTableRename {
			_, err := txApp.DB().RenameTable("{{"+oldTableName+"}}", "{{"+newTableName+"}}").Execute()
			if err != nil {
				return err
			}
		}

		// ruxbase: the generated columns of the removed or changed search fields
		// are dropped before the other column changes and added again after them
		// (Postgres doesn't drop or alter the columns used by a generated column)
		droppedSearchFields := changedSearchFields(txApp, oldCollection, newCollection)
		for _, oldField := range oldFields {
			if !droppedSearchFields[oldField.GetId()] {
				continue
			}

			err := withDependentViews(txApp, newTableName, func(txApp App) error {
				_, err := txApp.DB().DropColumn(newTableName, oldField.GetName()).Execute()
				return err
			})
			if err != nil {
				return fmt.Errorf("failed to drop column %s - %w", oldField.GetName(), err)
			}
		}

		// check for deleted columns
		for _, oldField := range oldFields {
			if f := newFields.GetById(oldField.GetId()); f != nil {
				continue // exist
			}

			// ruxbase: already dropped
			if droppedSearchFields[oldField.GetId()] {
				continue
			}

			// note: Postgres doesn't allow dropping a column used by a view
			err := withDependentViews(txApp, newTableName, func(txApp App) error {
				_, err := txApp.DB().DropColumn(newTableName, oldField.GetName()).Execute()
				return err
			})
			if err != nil {
				return fmt.Errorf("failed to drop column %s - %w", oldField.GetName(), err)
			}
		}

		// check for new or renamed columns
		toRename := map[string]string{}
		for _, field := range newFields {
			oldField := oldFields.GetById(field.GetId())

			// ruxbase: the new and the dropped search fields are added after the other columns
			if _, ok := field.(*SearchField); ok && (oldField == nil || droppedSearchFields[field.GetId()]) {
				continue
			}

			// Note:
			// We are using a temporary column name when adding or renaming columns
			// to ensure that there are no name collisions in case there is
			// names switch/reuse of existing columns (eg. name, title -> title, name).
			// This way we are always doing 1 more rename operation but it provides better less ambiguous experience.

			if oldField == nil {
				tempName := field.GetName() + security.PseudorandomString(5)
				toRename[tempName] = field.GetName()

				// add
				_, err := txApp.DB().AddColumn(newTableName, tempName, field.ColumnType(txApp)).Execute()
				if err != nil {
					return fmt.Errorf("failed to add column %s - %w", field.GetName(), err)
				}
			} else if oldField.GetName() != field.GetName() {
				tempName := field.GetName() + security.PseudorandomString(5)
				toRename[tempName] = field.GetName()

				// rename
				_, err := txApp.DB().RenameColumn(newTableName, oldField.GetName(), tempName).Execute()
				if err != nil {
					return fmt.Errorf("failed to rename column %s - %w", oldField.GetName(), err)
				}
			}
		}

		// set the actual columns name
		for tempName, actualName := range toRename {
			_, err := txApp.DB().RenameColumn(newTableName, tempName, actualName).Execute()
			if err != nil {
				return err
			}
		}

		if err := normalizeSingleVsMultipleFieldChanges(txApp, newCollection, oldCollection); err != nil {
			return err
		}

		// ruxbase: add the new and the dropped search fields
		for _, field := range newFields {
			if _, ok := field.(*SearchField); !ok {
				continue
			}

			if oldFields.GetById(field.GetId()) != nil && !droppedSearchFields[field.GetId()] {
				continue
			}

			_, err := txApp.DB().AddColumn(newTableName, field.GetName(), field.ColumnType(txApp)).Execute()
			if err != nil {
				return fmt.Errorf("failed to add column %s - %w", field.GetName(), err)
			}
		}

		if needIndexesUpdate {
			if err := createCollectionIndexes(txApp, newCollection); err != nil {
				return err
			}
		}

		// ruxbase: capture follows collection creation and rename atomically.
		if err := syncRealtimeCapture(txApp, newCollection); err != nil {
			return err
		}
		return syncNativeForeignKeys(txApp, newCollection)
	})
	return txErr
}

func normalizeSingleVsMultipleFieldChanges(app App, newCollection *Collection, oldCollection *Collection) error {
	if newCollection.IsView() || oldCollection == nil {
		return nil // view or not an update
	}

	return app.RunInTransaction(func(txApp App) error {
		for _, newField := range newCollection.Fields {
			// allow to continue even if there is no old field for the cases
			// when a new field is added and there are already inserted data
			var isOldMultiple bool
			if oldField := oldCollection.Fields.GetById(newField.GetId()); oldField != nil {
				if mv, ok := oldField.(MultiValuer); ok {
					isOldMultiple = mv.IsMultiple()
				}
			}

			var isNewMultiple bool
			if mv, ok := newField.(MultiValuer); ok {
				isNewMultiple = mv.IsMultiple()
			}

			if isOldMultiple == isNewMultiple {
				continue // no change
			}

			// -------------------------------------------------------
			// update the field column definition
			// -------------------------------------------------------

			// temporary drop all views to prevent dependency errors during the columns renaming
			// (Postgres doesn't allow dropping a column that is used by a view)
			//
			// note: the views are ordered by their dependencies, so they are dropped
			// from the most dependent one and restored in the opposite order
			views, err := findSchemaViews(txApp)
			if err != nil {
				return err
			}
			for i := len(views) - 1; i >= 0; i-- {
				err = txApp.DeleteView(views[i].Name)
				if err != nil {
					return err
				}
			}

			originalName := newField.GetName()
			oldTempName := "_" + newField.GetName() + security.PseudorandomString(5)

			// rename temporary the original column to something else to allow inserting a new one in its place
			_, err = txApp.DB().RenameColumn(newCollection.Name, originalName, oldTempName).Execute()
			if err != nil {
				return err
			}

			// reinsert the field column with the new type
			_, err = txApp.DB().AddColumn(newCollection.Name, originalName, newField.ColumnType(txApp)).Execute()
			if err != nil {
				return err
			}

			var copyQuery *dbx.Query

			if !isOldMultiple && isNewMultiple {
				// single -> multiple (convert to array)
				//
				// note: the ruxbase_* functions accept both text and jsonb columns
				// (eg. the column of a newly added field is already jsonb)
				copyQuery = txApp.DB().NewQuery(fmt.Sprintf(
					`UPDATE {{%s}} SET [[%s]] = (
						CASE
							WHEN ruxbase_json_array_length([[%s]]) = 0 THEN '[]'::jsonb
							ELSE ruxbase_json_array([[%s]])
						END
					)`,
					newCollection.Name,
					originalName,
					oldTempName,
					oldTempName,
				))
			} else {
				// multiple -> single (keep only the last element)
				//
				// note: for file fields the actual file objects are not
				// deleted allowing additional custom handling via migration
				copyQuery = txApp.DB().NewQuery(fmt.Sprintf(
					`UPDATE {{%s}} SET [[%s]] = (
						CASE
							WHEN [[%s]] IS NULL THEN ''
							WHEN jsonb_typeof(ruxbase_jsonb([[%s]])) = 'array' THEN COALESCE(ruxbase_jsonb([[%s]]) ->> -1, '')
							ELSE COALESCE(ruxbase_jsonb([[%s]]) #>> '{}', '')
						END
					)`,
					newCollection.Name,
					originalName,
					oldTempName,
					oldTempName,
					oldTempName,
					oldTempName,
				))
			}

			// copy the normalized values
			_, err = copyQuery.Execute()
			if err != nil {
				return err
			}

			// drop the original column
			_, err = txApp.DB().DropColumn(newCollection.Name, oldTempName).Execute()
			if err != nil {
				return err
			}

			// restore views
			for _, view := range views {
				_, err = txApp.DB().NewQuery(view.SQL).Execute()
				if err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func dropCollectionIndexes(app App, collection *Collection) error {
	if collection.IsView() {
		return nil // views don't have indexes
	}

	return app.RunInTransaction(func(txApp App) error {
		// ruxbase: the HNSW indexes of the vector fields and the GIN indexes of the search fields
		if err := dropVectorIndexes(txApp, collection); err != nil {
			return err
		}
		if err := dropSearchIndexes(txApp, collection); err != nil {
			return err
		}

		for _, raw := range collection.Indexes {
			parsed := dbutils.ParseIndex(raw)

			// note: don't check IsValid because the index table name may not be populated
			// (https://github.com/pocketbase/pocketbase/issues/7689)
			if parsed.IndexName == "" {
				return fmt.Errorf("failed to dop index - missing index name: %s", raw)
			}

			_, err := txApp.DB().NewQuery(fmt.Sprintf("DROP INDEX IF EXISTS [[%s]]", parsed.IndexName)).Execute()
			if err != nil {
				return err
			}
		}

		return nil
	})
}

func createCollectionIndexes(app App, collection *Collection) error {
	if collection.IsView() {
		return nil // views don't have indexes
	}

	return app.RunInTransaction(func(txApp App) error {
		// upsert new indexes
		//
		// note: we are returning validation errors because the indexes cannot be
		//       easily validated in a form, aka. before persisting the related
		//       collection record table changes
		errs := validation.Errors{}
		for i, idx := range collection.Indexes {
			parsed := dbutils.ParseIndex(idx)

			// ensure that the index is always for the current collection
			parsed.TableName = collection.Name

			if !parsed.IsValid() {
				errs[strconv.Itoa(i)] = validation.NewError(
					"validation_invalid_index_expression",
					"Invalid CREATE INDEX expression.",
				)
				continue
			}

			if _, err := txApp.DB().NewQuery(parsed.BuildPostgres()).Execute(); err != nil {
				errs[strconv.Itoa(i)] = validation.NewError(
					"validation_invalid_index_expression",
					fmt.Sprintf("Failed to create index %s - %v.", parsed.IndexName, err.Error()),
				)
				continue
			}
		}

		if len(errs) > 0 {
			return validation.Errors{"indexes": errs}
		}

		// ruxbase: the HNSW indexes of the vector fields and the GIN indexes of the search fields
		if err := createVectorIndexes(txApp, collection); err != nil {
			return err
		}
		return createSearchIndexes(txApp, collection)
	})
}

// syncNativeForeignKeys ensures that single RelationField instances marked with NativeFK: true
// have corresponding PostgreSQL foreign key constraints in pg_constraint.
func syncNativeForeignKeys(txApp App, collection *Collection) error {
	if collection.IsView() {
		return nil
	}

	for _, field := range collection.Fields {
		relField, ok := field.(*RelationField)
		if !ok || !relField.NativeFK || relField.IsMultiple() {
			continue
		}

		targetCol, err := txApp.FindCollectionByNameOrId(relField.CollectionId)
		if err != nil || targetCol == nil {
			continue // target collection not yet saved or not found
		}

		targetTable := targetCol.Name
		fkName := fmt.Sprintf("fk_%s_%s", collection.Name, relField.Name)

		// Check if constraint already exists
		var exists int
		err = txApp.DB().NewQuery(`
			SELECT (1)
			FROM {{pg_constraint}}
			WHERE [[conrelid]] = to_regclass(quote_ident({:sourceTable}))
			  AND [[conname]] = {:fkName}
			LIMIT 1
		`).Bind(dbx.Params{
			"sourceTable": collection.Name,
			"fkName":      fkName,
		}).Row(&exists)

		if err == nil && exists > 0 {
			continue // already exists
		}

		onDelete := "RESTRICT"
		if relField.CascadeDelete || strings.EqualFold(relField.OnDelete, "CASCADE") {
			onDelete = "CASCADE"
		} else if strings.EqualFold(relField.OnDelete, "SET NULL") {
			onDelete = "SET NULL"
		}

		onUpdate := "CASCADE"
		if strings.EqualFold(relField.OnUpdate, "RESTRICT") {
			onUpdate = "RESTRICT"
		}

		addFKQuery := fmt.Sprintf(
			"ALTER TABLE {{%s}} ADD CONSTRAINT {{%s}} FOREIGN KEY ({{%s}}) REFERENCES {{%s}}([[id]]) ON DELETE %s ON UPDATE %s",
			collection.Name, fkName, relField.Name, targetTable, onDelete, onUpdate,
		)
		if _, err := txApp.DB().NewQuery(addFKQuery).Execute(); err != nil {
			return fmt.Errorf("failed to add native foreign key %s: %w", fkName, err)
		}
	}

	return nil
}
