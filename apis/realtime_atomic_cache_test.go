package apis

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// Repeated discovery of one committed row must not consume the bounded clone
// budget repeatedly, including when post-commit callbacks race each other.
func TestRealtimeAtomicCaptureLocalCacheReplacementBounded(t *testing.T) {
	f := &realtimeFrontier{}
	record := core.NewRecord(core.NewBaseCollection("capture_cache"))
	record.Id = "captured"
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() { f.registerLocal("rt.capture.same", record, "") })
	}
	workers.Wait()
	if n := f.cloneCount.Load(); n != 1 {
		t.Fatalf("one pending capture consumed %d clone slots", n)
	}
	if op := f.takeLocal("rt.capture.same"); op == nil || op.rec.Load() == nil {
		t.Fatal("pending capture lost its snapshot")
	}
	if n := f.cloneCount.Load(); n != 0 {
		t.Fatalf("released capture retained %d clone slots", n)
	}
}

func TestRealtimeAtomicCaptureRestoresDatabaseValues(t *testing.T) {
	collection := core.NewAuthCollection("capture_values")
	collection.Fields.Add(&core.JSONField{Name: "payload"})
	record, err := realtimeCapturedRecord(collection, `{"id":"restorevalues01","password":"stored-bcrypt-hash","payload":{"n":9007199254740993}}`)
	if err != nil {
		t.Fatal(err)
	}
	password, ok := record.GetRaw("password").(*core.PasswordFieldValue)
	if !ok || password.Hash != "stored-bcrypt-hash" || password.Plain != "" {
		t.Fatal("capture went through an API password setter")
	}
	if record.IsNew() {
		t.Fatal("committed capture restored an unsaved model")
	}
	encoded, err := json.Marshal(record.PublicExport())
	if err != nil || !strings.Contains(string(encoded), `"n":9007199254740993`) {
		t.Fatalf("capture changed JSON numeric value: %s %v", encoded, err)
	}
}
