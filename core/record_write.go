package core

// ruxbase: record writes that don't lose concurrent changes and don't orphan relations

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/list"
	"github.com/spf13/cast"
)

// ErrRecordGone is returned when the updated record no longer exists.
var ErrRecordGone = errors.New("the record no longer exists")

// -------------------------------------------------------------------
// patch
// -------------------------------------------------------------------

type recordPatchOp struct {
	field string
	key   string
	value any
}

// RecordWriteCheck approves the values of fields that an update is about to
// write when they or the stored record differ from the ones seen at request time.
//
// row is the locked stored record and record holds the values to be written.
// An error aborts the write.
type RecordWriteCheck func(txApp App, row *Record, record *Record, fields []string) error

// recordPatch remembers the field modifiers of an update so that they can be
// applied again on the stored value right before the write.
//
// It is never modified in place because it is shared with the record clones.
type recordPatch struct {
	ops      []recordPatchOp // only relative modifiers (eg. "+f", "f+", "f-")
	resolved map[string]any  // field value expected on the record for a replay
	absolute map[string]bool // fields that received a plain value
	check    RecordWriteCheck
}

// BindRecordPatch attaches the submitted keys of a record update to the
// record, whose data must already contain the resolved values.
//
// Saving the record applies its relative modifiers on the latest stored value.
// The optional check must approve the result if it isn't the one of the inputs
// applied on the loaded record.
func BindRecordPatch(record *Record, inputs []struct {
	Key   string
	Value any
}, check RecordWriteCheck) {
	patch := &recordPatch{resolved: map[string]any{}, absolute: map[string]bool{}, check: check}

	for _, input := range inputs {
		if field, relative := findPatchField(record.collection, input.Key); field != nil && !relative {
			patch.absolute[field.GetName()] = true
		}
	}

	for _, input := range inputs {
		field, relative := findPatchField(record.collection, input.Key)
		if field == nil || !relative || patch.absolute[field.GetName()] {
			continue
		}
		name := field.GetName()
		patch.ops = append(patch.ops, recordPatchOp{field: name, key: input.Key, value: input.Value})
		patch.resolved[name] = record.GetRaw(name)
	}

	record.patch = patch
}

// findPatchField returns the field that [Record.SetIfFieldExists] would
// change with key and whether key is relative to the current value.
func findPatchField(collection *Collection, key string) (Field, bool) {
	for _, field := range collection.Fields {
		name := field.GetName()
		if f, ok := field.(SetterFinder); ok && f.FindSetter(key) != nil {
			return field, key == "+"+name || key == name+"+" || key == name+"-"
		}
		if key == name {
			return field, false
		}
	}

	return nil, false
}

// with returns the patch after a setter changed the field from before to after.
func (p *recordPatch) with(record *Record, field Field, key string, value, before any) *recordPatch {
	name := field.GetName()
	_, relative := findPatchField(record.collection, key)

	if relative && p.absolute[name] {
		return p
	}

	result := &recordPatch{
		ops:      slices.Clip(p.ops),
		resolved: maps.Clone(p.resolved),
		absolute: maps.Clone(p.absolute),
		check:    p.check,
	}

	expected, ok := p.resolved[name]
	if !ok {
		expected = record.originalData[name]
	}

	// a plain value, or a value that was replaced without a setter, wins
	if !relative || !sameFieldValue(field, before, expected) {
		result.absolute[name] = true
		delete(result.resolved, name)
		return result
	}

	result.ops = append(result.ops, recordPatchOp{field: name, key: key, value: value})
	result.resolved[name] = record.GetRaw(name)

	return result
}

func sameFieldValue(field Field, a, b any) bool {
	if f, ok := field.(*FileField); ok {
		// compare the uploads by identity because their names can be changed
		return slices.Equal(f.toSliceValue(a), f.toSliceValue(b))
	}

	return areValuesEqual(a, b)
}

// patchedFields returns the fields with modifiers, which are always written.
func (m *Record) patchedFields() []string {
	if m.patch == nil {
		return nil
	}

	var result []string
	for _, op := range m.patch.ops {
		if !slices.Contains(result, op.field) {
			result = append(result, op.field)
		}
	}

	return result
}

// replayFields returns the fields whose modifiers must be applied on the
// stored value (the fields changed otherwise keep their record value).
func (m *Record) replayFields() map[string]bool {
	result := map[string]bool{}

	for _, name := range m.patchedFields() {
		resolved, ok := m.patch.resolved[name]
		field := m.collection.Fields.GetByName(name)
		if ok && field != nil && sameFieldValue(field, m.GetRaw(name), resolved) {
			result[name] = true
		}
	}

	return result
}

// -------------------------------------------------------------------
// write
// -------------------------------------------------------------------

// RecordWriteGuard is a precondition of a record update. It runs with the
// locked stored row in the transaction of the write, without any model hook in
// it, and may change the record values to write. An error aborts the write.
type RecordWriteGuard func(row *Record, record *Record) error

// SetRecordWriteGuard sets the precondition of the next successful update of
// the record (and of its clones).
func SetRecordWriteGuard(record *Record, guard RecordWriteGuard) {
	record.writeGuard = guard
}

// recordWritten are the column values that a record instance wrote. It is
// shared with the record clones and only its transaction changes it.
type recordWritten struct {
	values  map[string]any  // the last written values
	pending map[string]bool // the columns to write even if their value is known

	// set while the transaction of the write can still be rolled back
	previous   *recordWritten
	changed    []string // the columns that the write changed
	rolledBack bool
}

// resolve returns the known values and pending columns without the rolled back
// writes, whose changes are pending again. The results must not be modified.
func (s *recordWritten) resolve() (map[string]any, map[string]bool) {
	if s == nil {
		return nil, nil
	}

	if !s.rolledBack {
		return s.values, s.pending
	}

	values, pending := s.previous.resolve()
	result := make(map[string]bool, len(pending)+len(s.changed))
	maps.Copy(result, pending)
	for _, name := range s.changed {
		result[name] = true
	}

	return values, result
}

// storedExport returns the column values that the instance knows to be stored
// (the loaded ones updated with the ones that it wrote) and the columns that it
// has to write anyway.
func (m *Record) storedExport() (map[string]any, map[string]bool, error) {
	result, err := m.Original().dbExport()
	if err != nil {
		return nil, nil, err
	}

	values, pending := m.written.resolve()
	maps.Copy(result, values)

	return result, pending, nil
}

// recordWrite describes the last database write of a record.
type recordWrite struct {
	columns map[string]bool // the written columns
	old     map[string]any  // the locked values that the write replaced (file fields)
}

// writableRecord returns the record of a model that is saved through its DBExport.
func writableRecord(model Model) (*Record, bool) {
	if _, ok := model.(DBExporter); !ok {
		return nil, false
	}

	event, ok := newRecordEventFromModelEvent(&ModelEvent{Model: model})
	if !ok || event.Record == nil {
		return nil, false
	}

	return event.Record, true
}

// retryOutsideTx retries the transient errors of op unless the app is already
// in a transaction (the statements of an aborted transaction can't be retried).
func retryOutsideTx(app App, op func() error) error {
	if app.IsTransactional() {
		return op()
	}

	return baseLockRetry(func(int) error {
		return op()
	}, defaultMaxLockRetries)
}

// writeRecord inserts or updates the record of model.
func (app *BaseApp) writeRecord(writeApp App, model Model, record *Record, withValidations bool) error {
	if record.IsNew() {
		return app.insertRecord(writeApp, model, record, withValidations)
	}

	w := &recordUpdateWrite{app: app, model: model, record: record, withValidations: withValidations}

	return w.run(writeApp)
}

func (app *BaseApp) insertRecord(writeApp App, model Model, record *Record, withValidations bool) error {
	var data map[string]any

	err := retryOutsideTx(writeApp, func() error {
		exported, err := model.(DBExporter).DBExport(writeApp)
		if err != nil {
			return err
		}
		data = exported

		// manually add the id to the data if missing
		if _, ok := data[idColumn]; !ok {
			data[idColumn] = model.PK()
		}
		if cast.ToString(data[idColumn]) == "" {
			return errors.New("empty primary key is not allowed when using the DBExporter interface")
		}

		insert := func(a App) error {
			_, err := a.NonconcurrentDB().Insert(model.TableName(), data).Execute()
			return err
		}

		var related relationIds
		if withValidations {
			related = record.relationIds(data, nil)
		}
		if len(related) == 0 {
			return insert(writeApp)
		}

		return writeApp.RunInTransaction(func(txApp App) error {
			locked, err := app.lockRelatedRecords(txApp, record.collection, related)
			if err != nil {
				return err
			}
			if err := record.checkLockedRelations(data, locked, nil); err != nil {
				return err
			}
			return insert(txApp)
		})
	})
	if err != nil {
		return err
	}

	return record.rememberWrite(writeApp, data, nil, nil)
}

// recordUpdateWrite is the state of a single record update.
type recordUpdateWrite struct {
	app             *BaseApp
	model           Model
	record          *Record
	withValidations bool

	// results of the successful attempt
	data     map[string]any
	returned *Record // the stored row (nil after a full row write)
	row      *Record // the locked row before the write (nil without lock)
	replayed map[string]bool
}

func (w *recordUpdateWrite) run(writeApp App) error {
	// the record values that an attempt may change
	before := map[string]any{}
	for _, field := range w.record.collection.Fields {
		if name := field.GetName(); name != idColumn {
			before[name] = w.record.GetRaw(name)
		}
	}

	w.replayed = w.record.replayFields()

	err := retryOutsideTx(writeApp, func() error {
		err := w.attempt(writeApp)
		if err != nil {
			w.restore(before)
		}
		return err
	})
	if err != nil {
		return err
	}

	return w.apply(writeApp)
}

func (w *recordUpdateWrite) restore(before map[string]any) {
	for name, value := range before {
		field := w.record.collection.Fields.GetByName(name)
		if field != nil && !sameFieldValue(field, w.record.GetRaw(name), value) {
			w.record.SetRaw(name, value)
		}
	}
}

// export returns the columns to write.
func (w *recordUpdateWrite) export(app App) (map[string]any, error) {
	data, err := w.model.(DBExporter).DBExport(app)
	if err != nil {
		return nil, err
	}

	// note: for now disallow primary key change for consistency with dbx.ModelQuery.Update()
	if data[idColumn] != w.model.LastSavedPK() {
		return nil, errors.New("primary key change is not allowed")
	}

	if patched := w.record.patchedFields(); len(patched) > 0 {
		all, err := w.record.dbExport()
		if err != nil {
			return nil, err
		}
		for _, name := range patched {
			if v, ok := all[name]; ok {
				data[name] = v
			}
		}
	}

	// the id in the SET list would make the BEFORE UPDATE triggers lock the
	// row against the inserts of its children
	if len(data) > 1 {
		delete(data, idColumn)
	}

	return data, nil
}

func (w *recordUpdateWrite) attempt(writeApp App) error {
	w.row, w.returned = nil, nil

	data, err := w.export(writeApp)
	if err != nil {
		return err
	}
	w.data = data

	var related relationIds
	if w.withValidations {
		related = w.record.relationIds(data, w.replayed)
	}

	// plain saves write the full row as they always did
	if !w.record.ignoreUnchangedFields && len(w.replayed) == 0 && w.record.writeGuard == nil {
		return w.writeFullRow(writeApp, related)
	}

	if len(w.replayed) == 0 && len(related) == 0 && !w.hasFileColumn(data) && w.record.writeGuard == nil {
		w.returned, err = w.updateReturning(writeApp, data)
		return err
	}

	return writeApp.RunInTransaction(func(txApp App) error {
		return w.writeLocked(txApp, related)
	})
}

func (w *recordUpdateWrite) writeFullRow(writeApp App, related relationIds) error {
	update := func(a App) error {
		_, err := a.NonconcurrentDB().Update(w.model.TableName(), w.data, dbx.HashExp{
			idColumn: w.model.LastSavedPK(),
		}).Execute()
		return err
	}

	if len(related) == 0 {
		return update(writeApp)
	}

	return writeApp.RunInTransaction(func(txApp App) error {
		locked, err := w.app.lockRelatedRecords(txApp, w.record.collection, related)
		if err != nil {
			return err
		}
		if err := w.record.checkLockedRelations(w.data, locked, nil); err != nil {
			return err
		}
		return update(txApp)
	})
}

func (w *recordUpdateWrite) hasFileColumn(data map[string]any) bool {
	for name := range data {
		if _, ok := w.record.collection.Fields.GetByName(name).(*FileField); ok {
			return true
		}
	}

	return false
}

// writeLocked locks the related records and then the record row, applies the
// modifiers on the locked values and writes the changes.
func (w *recordUpdateWrite) writeLocked(txApp App, related relationIds) error {
	locked, err := w.app.lockRelatedRecords(txApp, w.record.collection, related)
	if err != nil {
		return err
	}

	w.row, err = w.lockRow(txApp)
	if err != nil {
		return err
	}

	var changed bool
	if len(w.replayed) > 0 {
		if changed, err = w.replay(txApp); err != nil {
			return err
		}
	}

	pruned, err := w.dropRemovedFiles()
	if err != nil {
		return err
	}

	if w.record.writeGuard != nil {
		if err := w.record.writeGuard(w.row, w.record); err != nil {
			return err
		}
	}

	if err := w.checkWrite(txApp, changed, pruned); err != nil {
		return err
	}

	w.data, err = w.export(txApp)
	if err != nil {
		return err
	}

	if w.withValidations {
		if err := w.record.checkLockedRelations(w.data, locked, w.row); err != nil {
			return err
		}
	}

	w.returned, err = w.updateReturning(txApp, w.data)

	return err
}

// checkWrite runs the check of the patch for the updates whose values depend on
// the stored record (modifiers and removed files), if the record changed after
// it was loaded or if a value isn't the one of the loaded record anymore.
func (w *recordUpdateWrite) checkWrite(txApp App, changed bool, pruned []string) error {
	patch := w.record.patch
	if patch == nil || patch.check == nil || len(w.replayed)+len(pruned) == 0 {
		return nil
	}

	changed = changed || len(pruned) > 0

	for _, field := range w.record.collection.Fields {
		if changed {
			break
		}
		name := field.GetName()
		changed = !sameFieldValue(field, w.row.originalData[name], w.record.originalData[name])
	}

	if !changed {
		return nil
	}

	fields := slices.Sorted(maps.Keys(w.replayed))

	return patch.check(txApp, w.row, w.record, append(fields, pruned...))
}

// replay applies the modifiers on the locked values and revalidates the changed
// fields. It reports whether a value differs from the one of the loaded record.
func (w *recordUpdateWrite) replay(txApp App) (bool, error) {
	target := w.row.Clone()

	for _, op := range w.record.patch.ops {
		if w.replayed[op.field] {
			target.SetIfFieldExists(op.key, op.value)
		}
	}

	errs := validation.Errors{}

	for _, field := range w.record.collection.Fields {
		name := field.GetName()
		if !w.replayed[name] {
			continue
		}

		if f, ok := field.(*FileField); ok {
			// only the files of the record value were uploaded
			uploads := f.extractUploadableFiles(f.toSliceValue(w.record.GetRaw(name)))
			value := f.toSliceValue(target.GetRaw(name))
			f.setValue(target, slices.DeleteFunc(value, func(v any) bool {
				upload, ok := v.(*filesystem.File)
				return ok && !slices.Contains(uploads, upload)
			}))
		}

		if w.withValidations {
			if err := field.ValidateValue(txApp, target); err != nil {
				errs[name] = err
			}
		}
	}

	if len(errs) > 0 {
		return false, errs
	}

	var changed bool
	for name := range w.replayed {
		value := target.GetRaw(name)
		changed = changed || !sameFieldValue(w.record.collection.Fields.GetByName(name), w.record.GetRaw(name), value)
		w.record.SetRaw(name, value)
	}

	return changed, nil
}

// dropRemovedFiles removes the submitted names of the files that were removed
// after the record was loaded and returns the changed fields.
//
// A partial save only edits the file fields that it writes, so that it doesn't
// replace a list that was changed by someone else.
func (w *recordUpdateWrite) dropRemovedFiles() ([]string, error) {
	stored, pending, err := w.record.storedExport()
	if err != nil {
		return nil, err
	}

	var pruned []string
	patched := w.record.patchedFields()

	for _, field := range w.record.collection.Fields {
		f, ok := field.(*FileField)
		if !ok || w.replayed[f.Name] {
			continue
		}

		if w.record.ignoreUnchangedFields && !pending[f.Name] && !slices.Contains(patched, f.Name) {
			value, err := f.DriverValue(w.record)
			if err != nil {
				return nil, err
			}
			if areValuesEqual(value, stored[f.Name]) {
				continue
			}
		}

		original := f.extractPlainStrings(f.toSliceValue(stored[f.Name]))
		current := f.extractPlainStrings(f.toSliceValue(w.row.GetRaw(f.Name)))
		gone := list.SubtractSlice(original, current)
		if len(gone) == 0 {
			continue
		}

		value := f.toSliceValue(w.record.GetRaw(f.Name))
		kept := f.excludeFiles(value, list.ToInterfaceSlice(gone))
		if len(kept) != len(value) {
			f.setValue(w.record, kept)
			pruned = append(pruned, f.Name)
		}
	}

	return pruned, nil
}

func (w *recordUpdateWrite) columns(db dbx.Builder) []string {
	result := make([]string, 0, len(w.record.collection.Fields))
	for _, field := range w.record.collection.Fields {
		result = append(result, db.QuoteSimpleColumnName(field.GetName()))
	}

	return result
}

// lockRow locks and returns the stored record.
func (w *recordUpdateWrite) lockRow(txApp App) (*Record, error) {
	ctx, cancel := context.WithTimeout(txApp.Context(), w.app.config.QueryTimeout)
	defer cancel()

	db := txApp.NonconcurrentDB()

	query := db.Select(w.columns(db)...).
		From(w.model.TableName()).
		AndWhere(dbx.HashExp{idColumn: w.model.LastSavedPK()}).
		PostFragment("FOR NO KEY UPDATE").
		WithContext(ctx).
		Build()

	return w.oneRecord(query)
}

func (w *recordUpdateWrite) updateReturning(app App, data map[string]any) (*Record, error) {
	db := app.NonconcurrentDB()

	update := db.Update(w.model.TableName(), data, dbx.HashExp{idColumn: w.model.LastSavedPK()})

	query := db.NewQuery(update.SQL() + " RETURNING " + strings.Join(w.columns(db), ", ")).Bind(update.Params())

	return w.oneRecord(query)
}

func (w *recordUpdateWrite) oneRecord(query *dbx.Query) (*Record, error) {
	rows, err := allRows(query)
	if err != nil {
		return nil, err
	}

	if len(rows) == 0 {
		return nil, ErrRecordGone
	}

	return newRecordFromNullStringMap(w.record.collection, rows[0])
}

// allRows reads all result rows (dbx.Query.All drops the errors that the
// database reports after the first row).
func allRows(query *dbx.Query) ([]dbx.NullStringMap, error) {
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []dbx.NullStringMap
	for rows.Next() {
		row := dbx.NullStringMap{}
		if err := rows.ScanMap(row); err != nil {
			return nil, err
		}
		result = append(result, row)
	}

	return result, rows.Err()
}

// apply loads the stored values of the columns that weren't written and
// remembers the replaced values of the written ones.
func (w *recordUpdateWrite) apply(writeApp App) error {
	old := map[string]any{}
	var loaded []string // the columns that now have the stored value

	if w.returned != nil {
		original := maps.Clone(w.record.originalData)

		for _, field := range w.record.collection.Fields {
			name := field.GetName()
			if name == idColumn {
				continue
			}

			_, isFile := field.(*FileField)

			if _, written := w.data[name]; !written {
				value := w.returned.originalData[name]
				w.record.SetRaw(name, value)
				original[name] = value
				loaded = append(loaded, name)
			} else if w.row != nil && (isFile || w.replayed[name]) {
				original[name] = w.row.originalData[name]
				if isFile {
					old[name] = w.row.originalData[name]
				}
			}
		}

		w.record.originalData = original
	}

	return w.record.rememberWrite(writeApp, w.data, old, loaded)
}

// rememberWrite updates the state of the record after data was written with
// writeApp. The values of the loaded columns replace the written ones.
func (m *Record) rememberWrite(writeApp App, data, old map[string]any, loaded []string) error {
	stored, _, err := m.storedExport()
	if err != nil {
		return err
	}

	values, pending := m.written.resolve()
	next := &recordWritten{values: map[string]any{}, pending: map[string]bool{}}
	maps.Copy(next.values, values)
	maps.Copy(next.pending, pending)
	for _, name := range loaded {
		delete(next.values, name)
		delete(next.pending, name)
	}

	columns := make(map[string]bool, len(data))
	for name, value := range data {
		if name == idColumn {
			continue
		}
		columns[name] = true
		next.values[name] = value
		delete(next.pending, name)
		if !areValuesEqual(value, stored[name]) || pending[name] {
			next.changed = append(next.changed, name)
		}
	}

	// the changes of a rolled back transaction are written again
	if tx := writeApp.TxInfo(); tx != nil {
		next.previous = m.written
		tx.OnComplete(func(txErr error) error {
			if txErr != nil {
				next.rolledBack = true
			} else {
				next.previous = nil
			}
			return nil
		})
	}

	m.written = next
	m.lastWrite = &recordWrite{columns: columns, old: old}
	m.patch = nil // the modifiers are applied
	m.writeGuard = nil

	return nil
}

// rotateTokenKeyOfPartialSave regenerates the token key on every password or
// email change.
//
// A partial save compares with what the instance last wrote (also in a rolled
// back transaction), or with the loaded values, and not with the stored ones,
// which may include concurrent changes that it doesn't overwrite.
func (m *Record) rotateTokenKeyOfPartialSave() {
	original := m.Original()

	last := func(column, loaded string) string {
		if m.written != nil {
			if value, ok := m.written.values[column]; ok {
				return cast.ToString(value)
			}
		}
		return loaded
	}

	const hashKey = FieldNamePassword + ":hash"

	if m.TokenKey() == last(FieldNameTokenKey, original.TokenKey()) &&
		(m.GetString(hashKey) != last(FieldNamePassword, original.GetString(hashKey)) ||
			m.Email() != last(FieldNameEmail, original.Email())) {
		m.RefreshTokenKey()
	}
}

// -------------------------------------------------------------------
// relations
// -------------------------------------------------------------------

// relationIds are record ids grouped by their collection id.
type relationIds map[string][]string

// relationIds returns the related records that must exist after writing data.
//
// For the replayed fields only the ids added by the modifiers are returned
// because the others are already stored in the locked row.
func (m *Record) relationIds(data map[string]any, replayed map[string]bool) relationIds {
	result := relationIds{}

	for _, field := range m.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		if _, ok := data[f.Name]; !ok {
			continue
		}

		var ids []string
		if replayed[f.Name] {
			for _, op := range m.patch.ops {
				if op.field == f.Name && op.key != f.Name+"-" {
					ids = append(ids, list.ToUniqueStringSlice(op.value)...)
				}
			}
		} else {
			ids = list.ToUniqueStringSlice(m.GetRaw(f.Name))
		}

		if len(ids) > 0 {
			result[f.CollectionId] = append(result[f.CollectionId], ids...)
		}
	}

	return result
}

// lockRelatedRecords locks the existing related records against deletion
// (in a fixed order to avoid deadlocks) and returns their ids.
func (app *BaseApp) lockRelatedRecords(txApp App, collection *Collection, related relationIds) (map[string]map[string]bool, error) {
	result := make(map[string]map[string]bool, len(related))

	for _, collectionId := range slices.Sorted(maps.Keys(related)) {
		parent, err := txApp.FindCachedCollectionByNameOrId(collectionId)
		if err != nil {
			return nil, err
		}

		ids := slices.Clone(related[collectionId])
		slices.Sort(ids)
		ids = slices.Compact(ids)

		ctx, cancel := context.WithTimeout(txApp.Context(), app.config.QueryTimeout)
		rows, err := allRows(txApp.NonconcurrentDB().Select(idColumn).
			From(parent.Name).
			AndWhere(dbx.In(idColumn, list.ToInterfaceSlice(ids)...)).
			OrderBy(idColumn).
			PostFragment("FOR KEY SHARE").
			WithContext(ctx).
			Build())
		cancel()
		if err != nil {
			return nil, err
		}

		locked := make(map[string]bool, len(rows))
		for _, row := range rows {
			locked[row[idColumn].String] = true
		}
		result[collectionId] = locked
	}

	return result, nil
}

// checkLockedRelations reports the written relations to records that are
// neither locked nor already referenced by the locked row.
func (m *Record) checkLockedRelations(data map[string]any, locked map[string]map[string]bool, row *Record) error {
	errs := validation.Errors{}

	for _, field := range m.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		if _, ok := data[f.Name]; !ok {
			continue
		}

		var stored []string
		if row != nil {
			stored = row.GetStringSlice(f.Name)
		}

		for _, id := range list.ToUniqueStringSlice(m.GetRaw(f.Name)) {
			if !locked[f.CollectionId][id] && !slices.Contains(stored, id) {
				errs[f.Name] = validation.NewError("validation_missing_rel_records", "Failed to find all relation records with the provided ids")
				break
			}
		}
	}

	if len(errs) > 0 {
		return errs
	}

	return nil
}
