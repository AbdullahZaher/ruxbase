package apis_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// the rollback callbacks reset the records, so they must not run while the
// timed out worker still uses them
func TestBatchTimeoutWaitsForTheWorkerBeforeRollbackCallbacks(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	collection := core.NewBaseCollection("slow_batch")
	collection.Fields.Add(&core.TextField{Name: "title"})
	collection.CreateRule = types.Pointer("")
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	app.Settings().Batch.Enabled = true
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 1

	var busy, early, callbacks atomic.Int32
	app.OnRecordCreateRequest(collection.Name).BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Record.GetString("title") != "slow" {
			return e.Next()
		}
		busy.Store(1)
		defer busy.Store(0)
		time.Sleep(1500 * time.Millisecond)
		return e.Next()
	})
	app.OnRecordAfterCreateError(collection.Name).BindFunc(func(e *core.RecordErrorEvent) error {
		if e.Record.GetString("title") == "fast" {
			callbacks.Add(1)
			early.Add(busy.Load())
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	const create = `{"method":"POST","url":"/api/collections/slow_batch/records","body":{"title":"`
	req := httptest.NewRequest("POST", "/api/batch", strings.NewReader(`{"requests":[`+create+`fast"}},`+create+`slow"}}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", rec.Code, rec.Body.String())
	}
	if callbacks.Load() != 1 {
		t.Fatalf("expected one rollback callback, got %d", callbacks.Load())
	}
	if early.Load() != 0 {
		t.Fatal("the rollback callback ran while the batch worker was still running")
	}
	total, err := app.CountRecords(collection)
	if err != nil || total != 0 {
		t.Fatalf("expected nothing to be committed, got %d (%v)", total, err)
	}
}
