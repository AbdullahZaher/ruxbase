package core

import (
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

func TestNewRecordFromNullStringMapDefaultsAndValues(t *testing.T) {
	c := NewBaseCollection("alloc_test")
	c.Fields.Add(
		&TextField{Name: "title"},
		&NumberField{Name: "count"},
		&BoolField{Name: "active"},
		&JSONField{Name: "meta"},
	)

	rec, err := newRecordFromNullStringMap(c, dbx.NullStringMap{
		"id":    {String: "rec_1", Valid: true},
		"title": {String: "hello", Valid: true},
		"count": {String: "7", Valid: true},
		// active intentionally omitted; meta intentionally NULL
		"meta": {Valid: false},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rec.Id != "rec_1" || rec.IsNew() {
		t.Fatalf("expected persisted rec_1, got id=%q isNew=%v", rec.Id, rec.IsNew())
	}
	if got := rec.GetString("title"); got != "hello" {
		t.Fatalf("expected title %q, got %q", "hello", got)
	}
	if got := rec.GetInt("count"); got != 7 {
		t.Fatalf("expected count 7, got %d", got)
	}
	if got := rec.GetBool("active"); got {
		t.Fatalf("expected omitted bool default false, got true")
	}
	if got := rec.GetString("meta"); got != "null" {
		t.Fatalf("expected NULL json default %q, got %q", "null", got)
	}
	if rec.Original().GetString("title") != "hello" || rec.Original().GetInt("count") != 7 {
		t.Fatalf("expected originalData to match scanned row, got %#v", rec.Original().FieldsData())
	}
	plainAllocs := testing.AllocsPerRun(100, func() {
		_ = rec.PublicExport()
	})
	if plainAllocs > 5 {
		t.Fatalf("expected <=5 allocs for PublicExport on plain base record, got %v", plainAllocs)
	}

	// Ensure customVisibility and GetterFinder fields remain honored and empty store skips cloning.
	rec.Hide("title")
	hiddenAllocs := testing.AllocsPerRun(100, func() {
		_ = rec.PublicExport()
	})
	if hiddenAllocs <= plainAllocs {
		t.Fatalf("expected empty customVisibility to allocate less than non-empty (plain=%v hidden=%v)", plainAllocs, hiddenAllocs)
	}
	exported := rec.PublicExport()
	if _, ok := exported["title"]; ok {
		t.Fatal("expected hidden field 'title' to be omitted from PublicExport")
	}

	authCol := NewAuthCollection("alloc_auth_test")
	authRec := NewRecord(authCol)
	authRec.Set("id", "u1")
	authRec.Set("password", "secret123")
	authExport := authRec.PublicExport()
	if _, ok := authExport[FieldNamePassword]; ok {
		t.Fatal("expected password field to remain omitted from PublicExport")
	}
	if got := authRec.GetString(FieldNamePassword); got != "secret123" {
		t.Fatalf("expected GetterFinder password value %q, got %q", "secret123", got)
	}
}
