package apis

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRealtimeStoreHookEvent_NilDBNoPanic(t *testing.T) {
	t.Parallel()

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy",
	})
	if app.DB() != nil {
		t.Fatalf("expected nil DB on unbootstrapped BaseApp")
	}

	// Must not panic when DB pools are nil during shutdown / ClearBootstrap.
	if evID := realtimeStoreHookEvent(app, "create", "col_1", "rec_1"); evID != "" {
		t.Fatalf("expected empty eventId when DB is nil, got %q", evID)
	}

	if snap, err := realtimeRecordSnapshot(app, core.NewBaseCollection("items"), "rec_1"); err == nil || snap != "" {
		t.Fatalf("expected error and empty snapshot when DB is nil, got snap=%q err=%v", snap, err)
	}

	if evID, err := realtimeStoreDeleteEvent(app, "col_1", "rec_1", `{}`); err != nil || evID != "" {
		t.Fatalf("expected empty eventId and nil error when NonconcurrentDB is nil, got evID=%q err=%v", evID, err)
	}
}
