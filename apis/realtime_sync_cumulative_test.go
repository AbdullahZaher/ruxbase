package apis_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The cumulative sync endpoint must honor the same explicit tenant selection as
// scoped CRUD, while retaining the legacy auth-field fallback for old collections.
func TestRealtimeSyncCumulativeScopedTenantRequiresHeader(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	tenant, err := app.CreateTenant("Cumulative sync", "cumulative-sync")
	if err != nil {
		t.Fatal(err)
	}
	users := core.NewAuthCollection("cumulative_sync_users")
	users.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := app.Save(users); err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(users)
	user.SetEmail("sync-cumulative@example.test")
	user.SetPassword("SyncCumulative!2026")
	user.Set(core.TenantIdField, tenant.Id)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	public := ""
	col := core.NewBaseCollection("cumulative_sync_scoped")
	col.ListRule, col.CreateRule = &public, &public
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	// JSON keeps this regression runnable on the original candidate, which
	// ignores the as-yet unavailable option and incorrectly accepts the fallback.
	if err := json.Unmarshal([]byte(`{"tenantScoped":true}`), col); err != nil {
		t.Fatal(err)
	}
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, header := range []string{"", tenant.Id} {
			url := "/api/realtime/sync?collection=" + col.Name
			body := []byte(`{"collection":"` + col.Name + `","mutations":[]}`)
			req := httptest.NewRequest(method, url, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", token)
			if header != "" {
				req.Header.Set("X-Tenant-Id", header)
			}
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			want := http.StatusOK
			if header == "" {
				want = http.StatusForbidden
			}
			if rr.Code != want {
				t.Errorf("%s header=%q: got %d want %d: %s", method, header, rr.Code, want, rr.Body.String())
			}
		}
	}
}

// Successful CRUD must stay invisible outside the enclosing sync transaction
// until its commit. A rejected sibling must roll back its savepoint only.
func TestRealtimeSyncCumulativeOuterCommitAndSavepoints(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	rule := ""
	col := core.NewBaseCollection("cumulative_sync_atomic")
	col.CreateRule = &rule
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	requestCalls := 0
	app.OnRecordCreateRequest(col.Id).BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Record.GetString("title") == "denied" {
			// A child write before a later rejection must disappear with
			// this mutation, without rolling back its successful siblings.
			sideEffect := core.NewRecord(col)
			sideEffect.Set("title", "must-roll-back")
			if err := e.App.Save(sideEffect); err != nil {
				return err
			}
			return errors.New("reject after child write")
		}
		if err := e.Next(); err != nil {
			return err
		}
		requestCalls++
		var visible int
		if err := app.ConcurrentDB().Select("count(*)").From(col.Name).Row(&visible); err != nil {
			t.Error(err)
		} else if visible != 0 {
			t.Errorf("%d records visible before enclosing sync commit", visible)
		}
		return nil
	})
	afterCalls := 0
	app.OnRecordAfterCreateSuccess(col.Id).BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("title") == "must-roll-back" {
			t.Error("rolled-back mutation fired after-create success")
		}
		afterCalls++
		var visible int
		if err := app.ConcurrentDB().Select("count(*)").From(col.Name).Row(&visible); err != nil {
			t.Error(err)
		} else if visible != 2 {
			t.Errorf("after-success fired before both successful mutations committed: %d", visible)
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
	body := []byte(`{"collection":"` + col.Name + `","mutations":[{"action":"create","data":{"title":"allowed"}},{"action":"create","data":{"title":"denied"}},{"action":"create","data":{"title":"allowed"}}]}`)
	req := httptest.NewRequest(http.MethodPost, "/api/realtime/sync", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("sync status=%d: %s", rr.Code, rr.Body.String())
	}
	var result struct {
		Applied   []map[string]any
		Conflicts []map[string]any
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Applied) != 2 || len(result.Conflicts) != 1 || requestCalls != 2 || afterCalls != 2 {
		t.Fatalf("applied=%d conflicts=%d CRUD=%d committed=%d", len(result.Applied), len(result.Conflicts), requestCalls, afterCalls)
	}
}
