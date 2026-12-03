package apis

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRealtimeStoreHookAndDeleteEvent_NilDBErrorContract(t *testing.T) {
	t.Parallel()

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy",
	})
	if app.DB() != nil || app.NonconcurrentDB() != nil {
		t.Fatalf("expected nil DB handles on unbootstrapped BaseApp")
	}

	// Must not panic and MUST return a non-nil error and empty eventId so callers
	// never treat an unpersisted event as success or publish an empty event ID.
	if evID, err := realtimeStoreHookEvent(app, "create", "col_1", "rec_1"); err == nil || evID != "" {
		t.Fatalf("expected non-nil error and empty eventId when DB is nil, got evID=%q err=%v", evID, err)
	}

	if snap, err := realtimeRecordSnapshot(app, core.NewBaseCollection("items"), "rec_1"); err == nil || snap != "" {
		t.Fatalf("expected non-nil error and empty snapshot when DB is nil, got snap=%q err=%v", snap, err)
	}

	if evID, err := realtimeStoreDeleteEvent(app, "col_1", "rec_1", `{"id":"rec_1"}`); err == nil || evID != "" {
		t.Fatalf("expected non-nil error and empty eventId when NonconcurrentDB is nil, got evID=%q err=%v", evID, err)
	}
}
