package core_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: PocketBase v0.43.2 always returns a slice, so JS hooks see an array.
func TestRecordGetUnsavedFilesWithoutUploadsIsAnEmptySlice(t *testing.T) {
	t.Parallel()

	collection := core.NewBaseCollection("unsaved")
	collection.Fields.Add(&core.FileField{Name: "doc"})
	record := core.NewRecord(collection)

	for _, key := range []string{"doc", "doc:unsaved", "missing"} {
		if files := record.GetUnsavedFiles(key); files == nil || len(files) != 0 {
			t.Fatalf("%q: expected an empty slice, got %#v", key, files)
		}
	}
}
