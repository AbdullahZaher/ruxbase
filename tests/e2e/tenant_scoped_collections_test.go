package e2e_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

const tsProjectsURL = "/api/collections/tsprojects/records"

type tenantScopedSetup struct {
	app *tests.TestApp
	mux http.Handler

	tenantA, tenantB string
	user             *core.Record
	token            string // member of tenantA only

	a1, a2, b1   *core.Record // tsprojects records
	noteA, noteB *core.Record // tsnotes records pointing to a1 and b1
}

func newTenantScopedSetup(t *testing.T) *tenantScopedSetup {
	t.Helper()

	app, mux := newGatewayTestApp(t)
	s := &tenantScopedSetup{app: app, mux: mux}

	if err := app.EnsureIAMSystemTables(); err != nil {
		t.Fatalf("Failed to initialize IAM: %v", err)
	}
	a, err := app.CreateTenant("Scoped Alpha", "scoped-alpha")
	if err != nil {
		t.Fatalf("Failed to create tenant A: %v", err)
	}
	b, err := app.CreateTenant("Scoped Beta", "scoped-beta")
	if err != nil {
		t.Fatalf("Failed to create tenant B: %v", err)
	}
	s.tenantA, s.tenantB = a.Id, b.Id

	s.user, s.token = newGatewayUser(t, app, "scoped_member@example.com")
	if _, err := app.AddTenantMember(a.Id, s.user.Id, core.RoleMember); err != nil {
		t.Fatalf("Failed to add tenant member: %v", err)
	}

	signedIn := types.Pointer(gatewaySignedInRule)
	public := types.Pointer("")

	projects := core.NewBaseCollection("tsprojects")
	projects.Fields.Add(
		&core.TextField{Name: core.TenantIdField, Max: 15},
		&core.TextField{Name: "name"},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20, Protected: true},
		&core.VectorField{Name: "embedding", Dimensions: 3},
	)
	projects.ListRule, projects.ViewRule = public, public
	projects.CreateRule, projects.UpdateRule, projects.DeleteRule = signedIn, signedIn, signedIn
	setTenantScoped(t, projects)
	saveModel(t, app, projects)

	notes := core.NewBaseCollection("tsnotes")
	notes.Fields.Add(
		&core.TextField{Name: "title"},
		&core.RelationField{Name: "project", CollectionId: projects.Id, MaxSelect: 1},
	)
	notes.ListRule, notes.ViewRule = public, public
	notes.CreateRule, notes.UpdateRule, notes.DeleteRule = signedIn, signedIn, signedIn
	saveModel(t, app, notes)

	view := core.NewViewCollection("tsprojects_view")
	view.ViewQuery = "SELECT id, name, tenant_id FROM tsprojects"
	view.ListRule, view.ViewRule = public, public
	saveModel(t, app, view)

	newProject := func(tenantId, name string) *core.Record {
		record := core.NewRecord(projects)
		record.Set(core.TenantIdField, tenantId)
		record.Set("name", name)
		record.Set("embedding", []float32{1, 0, 0})
		file, err := filesystem.NewFileFromBytes([]byte(name), name+".txt")
		if err != nil {
			t.Fatalf("Failed to create file: %v", err)
		}
		record.Set("doc", file)
		saveModel(t, app, record)
		return record
	}
	s.a1 = newProject(s.tenantA, "alpha-one")
	s.a2 = newProject(s.tenantA, "alpha-two")
	s.b1 = newProject(s.tenantB, "beta-secret")

	newNote := func(title string, project *core.Record) *core.Record {
		record := core.NewRecord(notes)
		record.Set("title", title)
		record.Set("project", project.Id)
		saveModel(t, app, record)
		return record
	}
	s.noteA = newNote("note-a", s.a1)
	s.noteB = newNote("note-b", s.b1)

	return s
}

// setTenantScoped enables the tenantScoped collection option.
func setTenantScoped(t *testing.T, collection *core.Collection) {
	t.Helper()

	if err := json.Unmarshal([]byte(`{"tenantScoped":true}`), collection); err != nil {
		t.Fatalf("Failed to set tenantScoped: %v", err)
	}
}

func saveModel(t *testing.T, app core.App, model core.Model) {
	t.Helper()

	if err := app.Save(model); err != nil {
		t.Fatalf("Failed to save %v: %v", model, err)
	}
}

type tsList struct {
	Items []struct {
		Id       string `json:"id"`
		TenantId string `json:"tenant_id"`
		Expand   struct {
			Project *struct {
				Id string `json:"id"`
			} `json:"project"`
		} `json:"expand"`
	} `json:"items"`
	Records []struct {
		Id string `json:"id"`
	} `json:"records"`
}

func parseList(t *testing.T, code int, body string) tsList {
	t.Helper()

	if code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", code, body)
	}
	var result tsList
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("Failed to parse %q: %v", body, err)
	}
	return result
}

// get performs a GET request as the tenant A member and returns the sorted item ids.
func (s *tenantScopedSetup) get(t *testing.T, url, tenantId string) []string {
	t.Helper()

	res := gatewayRequest(s.mux, http.MethodGet, url, s.token, tenantId, nil)

	ids := []string{}
	for _, item := range parseList(t, res.Code, res.Body.String()).Items {
		ids = append(ids, item.Id)
	}
	slices.Sort(ids)

	return ids
}

func sortedIds(records ...*core.Record) []string {
	ids := make([]string, len(records))
	for i, record := range records {
		ids[i] = record.Id
	}
	slices.Sort(ids)
	return ids
}

func (s *tenantScopedSetup) expectProject(t *testing.T, record *core.Record, tenantId, name string) {
	t.Helper()

	current, err := s.app.FindRecordById("tsprojects", record.Id)
	if err != nil {
		t.Fatalf("Expected project %q to exist: %v", name, err)
	}
	if current.GetString(core.TenantIdField) != tenantId || current.GetString("name") != name {
		t.Errorf("Expected %q of tenant %q, got %q of tenant %q",
			name, tenantId, current.GetString("name"), current.GetString(core.TenantIdField))
	}
}

func TestTenantScoped_ReadsAreLimitedToTheRequestTenant(t *testing.T) {
	s := newTenantScopedSetup(t)

	if ids := s.get(t, tsProjectsURL, s.tenantA); !slices.Equal(ids, sortedIds(s.a1, s.a2)) {
		t.Errorf("Expected only the tenant A records, got %v", ids)
	}

	for name, req := range map[string]struct{ token, tenant string }{
		"tenant without membership": {s.token, s.tenantB},
		"missing tenant":            {s.token, ""},
		"guest":                     {"", s.tenantA},
	} {
		res := gatewayRequest(s.mux, http.MethodGet, tsProjectsURL, req.token, req.tenant, nil)
		if res.Code != http.StatusForbidden {
			t.Errorf("%s: expected 403, got %d: %s", name, res.Code, res.Body.String())
		}
	}

	foreign := gatewayRequest(s.mux, http.MethodGet, tsProjectsURL+"/"+s.b1.Id, s.token, s.tenantA, nil)
	if foreign.Code != http.StatusNotFound {
		t.Errorf("Expected 404 for a record of another tenant, got %d: %s", foreign.Code, foreign.Body.String())
	}
	own := gatewayRequest(s.mux, http.MethodGet, tsProjectsURL+"/"+s.a1.Id, s.token, s.tenantA, nil)
	if own.Code != http.StatusOK {
		t.Errorf("Expected 200 for an own record, got %d: %s", own.Code, own.Body.String())
	}

	superuser, err := s.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatalf("Failed to find superuser: %v", err)
	}
	superToken, err := superuser.NewAuthToken()
	if err != nil {
		t.Fatalf("Failed to create superuser token: %v", err)
	}
	all := gatewayRequest(s.mux, http.MethodGet, tsProjectsURL, superToken, "", nil)
	if total := len(parseList(t, all.Code, all.Body.String()).Items); total != 3 {
		t.Errorf("Expected the superuser to see all records, got %d", total)
	}

	viewURL := "/api/collections/tsprojects_view/records"
	if ids := s.get(t, viewURL, s.tenantA); !slices.Equal(ids, sortedIds(s.a1, s.a2)) {
		t.Errorf("Expected the view to contain only the tenant A records, got %v", ids)
	}
	if ids := s.get(t, viewURL, ""); len(ids) != 0 {
		t.Errorf("Expected an empty view without a tenant, got %v", ids)
	}

	vectorURL := "/api/collections/tsprojects/vector-search"
	vector := map[string]any{"field": "embedding", "vector": []float32{1, 0, 0}, "k": 10}

	res := gatewayRequest(s.mux, http.MethodPost, vectorURL, s.token, s.tenantA, vector)
	found := []string{}
	for _, item := range parseList(t, res.Code, res.Body.String()).Items {
		found = append(found, item.Id)
	}
	slices.Sort(found)
	if !slices.Equal(found, sortedIds(s.a1, s.a2)) {
		t.Errorf("Expected the vector search to return only the tenant A records, got %v", found)
	}

	res = gatewayRequest(s.mux, http.MethodPost, vectorURL, s.token, s.tenantB, vector)
	if res.Code != http.StatusForbidden {
		t.Errorf("Expected 403 for a vector search of another tenant, got %d: %s", res.Code, res.Body.String())
	}
}

func TestTenantScoped_WritesStayInsideTheRequestTenant(t *testing.T) {
	s := newTenantScopedSetup(t)

	created := gatewayRequest(s.mux, http.MethodPost, tsProjectsURL, s.token, s.tenantA, map[string]any{"name": "new"})
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"tenant_id":"`+s.tenantA+`"`) {
		t.Errorf("Expected a record created in tenant A, got %d: %s", created.Code, created.Body.String())
	}

	foreign := gatewayRequest(s.mux, http.MethodPost, tsProjectsURL, s.token, s.tenantA,
		map[string]any{"name": "planted", "tenant_id": s.tenantB})
	if foreign.Code == http.StatusOK {
		t.Errorf("Expected the create in another tenant to fail, got %s", foreign.Body.String())
	}
	if total := gatewayCount(t, s.app, "SELECT count(*) FROM tsprojects WHERE name = 'planted'"); total != 0 {
		t.Errorf("Expected no planted record, got %d", total)
	}

	update := gatewayRequest(s.mux, http.MethodPatch, tsProjectsURL+"/"+s.b1.Id, s.token, s.tenantA,
		map[string]any{"name": "changed"})
	if update.Code != http.StatusNotFound {
		t.Errorf("Expected 404 updating another tenant record, got %d: %s", update.Code, update.Body.String())
	}
	s.expectProject(t, s.b1, s.tenantB, "beta-secret")

	move := gatewayRequest(s.mux, http.MethodPatch, tsProjectsURL+"/"+s.a1.Id, s.token, s.tenantA,
		map[string]any{"tenant_id": s.tenantB})
	if move.Code == http.StatusOK {
		t.Errorf("Expected moving a record to another tenant to fail, got %s", move.Body.String())
	}
	s.expectProject(t, s.a1, s.tenantA, "alpha-one")

	deleteForeign := gatewayRequest(s.mux, http.MethodDelete, tsProjectsURL+"/"+s.b1.Id, s.token, s.tenantA, nil)
	if deleteForeign.Code != http.StatusNotFound {
		t.Errorf("Expected 404 deleting another tenant record, got %d: %s", deleteForeign.Code, deleteForeign.Body.String())
	}
	s.expectProject(t, s.b1, s.tenantB, "beta-secret")

	deleteOwn := gatewayRequest(s.mux, http.MethodDelete, tsProjectsURL+"/"+s.a2.Id, s.token, s.tenantA, nil)
	if deleteOwn.Code != http.StatusNoContent {
		t.Errorf("Expected 204 deleting an own record, got %d: %s", deleteOwn.Code, deleteOwn.Body.String())
	}
}

func TestTenantScoped_RelationsCantCrossTenants(t *testing.T) {
	s := newTenantScopedSetup(t)

	notesURL := "/api/collections/tsnotes/records"

	res := gatewayRequest(s.mux, http.MethodGet, notesURL+"?expand=project", s.token, s.tenantA, nil)
	for _, note := range parseList(t, res.Code, res.Body.String()).Items {
		switch note.Id {
		case s.noteA.Id:
			if note.Expand.Project == nil || note.Expand.Project.Id != s.a1.Id {
				t.Errorf("Expected the own project to be expanded, got %s", res.Body.String())
			}
		case s.noteB.Id:
			if note.Expand.Project != nil {
				t.Errorf("Expected no expand of another tenant project, got %s", res.Body.String())
			}
		}
	}

	if ids := s.get(t, notesURL+"?filter=project.name%3D%27beta-secret%27", s.tenantA); len(ids) != 0 {
		t.Errorf("Expected no match through another tenant record, got %v", ids)
	}

	create := gatewayRequest(s.mux, http.MethodPost, notesURL, s.token, s.tenantA,
		map[string]any{"title": "cross", "project": s.b1.Id})
	if create.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 linking another tenant record, got %d: %s", create.Code, create.Body.String())
	}

	update := gatewayRequest(s.mux, http.MethodPatch, notesURL+"/"+s.noteA.Id, s.token, s.tenantA,
		map[string]any{"project": s.b1.Id})
	if update.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 relinking to another tenant record, got %d: %s", update.Code, update.Body.String())
	}

	own := gatewayRequest(s.mux, http.MethodPost, notesURL, s.token, s.tenantA,
		map[string]any{"title": "ok", "project": s.a2.Id})
	if own.Code != http.StatusOK {
		t.Errorf("Expected 200 linking an own record, got %d: %s", own.Code, own.Body.String())
	}
}

func TestTenantScoped_FilesSyncAndGatewayFollowTheTenant(t *testing.T) {
	s := newTenantScopedSetup(t)

	fileToken, err := s.user.NewFileToken()
	if err != nil {
		t.Fatalf("Failed to create file token: %v", err)
	}
	fileURL := func(record *core.Record) string {
		return "/api/files/tsprojects/" + record.Id + "/" + record.GetString("doc") + "?token=" + fileToken
	}
	if res := gatewayRequest(s.mux, http.MethodGet, fileURL(s.b1), "", "", nil); res.Code != http.StatusNotFound {
		t.Errorf("Expected 404 for another tenant file, got %d", res.Code)
	}
	if res := gatewayRequest(s.mux, http.MethodGet, fileURL(s.a1), "", "", nil); res.Code != http.StatusOK {
		t.Errorf("Expected 200 for an own file, got %d: %s", res.Code, res.Body.String())
	}

	syncURL := "/api/realtime/sync?collection=tsprojects"
	pull := gatewayRequest(s.mux, http.MethodGet, syncURL, s.token, s.tenantA, nil)
	pulled := []string{}
	for _, record := range parseList(t, pull.Code, pull.Body.String()).Records {
		pulled = append(pulled, record.Id)
	}
	slices.Sort(pulled)
	if !slices.Equal(pulled, sortedIds(s.a1, s.a2)) {
		t.Errorf("Expected the sync to return only the tenant A records, got %v", pulled)
	}
	if res := gatewayRequest(s.mux, http.MethodGet, syncURL, s.token, "", nil); res.Code != http.StatusForbidden {
		t.Errorf("Expected 403 syncing without a tenant, got %d: %s", res.Code, res.Body.String())
	}

	gatewayRequest(s.mux, http.MethodPost, "/api/realtime/sync", s.token, s.tenantA, map[string]any{
		"collection": "tsprojects",
		"mutations":  []map[string]any{{"action": "update", "id": s.b1.Id, "data": map[string]any{"name": "pwned"}}},
	})
	s.expectProject(t, s.b1, s.tenantB, "beta-secret")

	// every collection table is reachable through the gateway
	gatewayURL := "/api/ruxbase/sql/tables/tsprojects"
	own := gatewayRequest(s.mux, http.MethodGet, gatewayURL, s.token, s.tenantA, nil)
	if own.Code != http.StatusOK {
		t.Fatalf("Expected 200 from the gateway, got %d: %s", own.Code, own.Body.String())
	}
	if ids := gatewayIds(t, own); !slices.Equal(ids, sortedIds(s.a1, s.a2)) {
		t.Errorf("Expected the gateway to return only the tenant A rows, got %v", ids)
	}
	if res := gatewayRequest(s.mux, http.MethodGet, gatewayURL, s.token, "", nil); res.Code != http.StatusForbidden {
		t.Errorf("Expected 403 from the gateway without a tenant, got %d: %s", res.Code, res.Body.String())
	}
}

func TestTenantScoped_TheDatabaseEnforcesTheTenant(t *testing.T) {
	s := newTenantScopedSetup(t)

	token, err := s.user.NewRLSToken(time.Minute)
	if err != nil {
		t.Fatalf("Failed to create RLS token: %v", err)
	}

	// visible returns the rows that the role sees without any condition in the query
	visible := func(role, tenantId, scope string) int {
		var total int
		rollback := errors.New("rollback")
		err := s.app.RunInTransaction(func(txApp core.App) error {
			gatewayExec(t, txApp, `
				SELECT set_config('role', {:role}, true), set_config('ruxbase.token', {:token}, true),
					set_config('ruxbase.tenant_id', {:tenant}, true), set_config('ruxbase.tenant_scope', {:scope}, true)
			`, map[string]any{"role": role, "token": token, "tenant": tenantId, "scope": scope})
			total = gatewayCount(t, txApp, "SELECT count(*) FROM tsprojects")
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("Unexpected transaction error: %v", err)
		}
		return total
	}

	for _, role := range []string{core.RLSAPIRole, core.RLSAuthenticatedRole} {
		if total := visible(role, s.tenantA, "on"); total != 2 {
			t.Errorf("%s: expected the 2 own rows, got %d", role, total)
		}
		if total := visible(role, s.tenantB, "on"); total != 0 {
			t.Errorf("%s: expected no rows of a tenant without membership, got %d", role, total)
		}
		if total := visible(role, "", "on"); total != 0 {
			t.Errorf("%s: expected no rows without a tenant, got %d", role, total)
		}
	}

	// even server code that runs during a request can't move its write to another tenant
	s.app.OnRecordCreateRequest("tsprojects").BindFunc(func(e *core.RecordRequestEvent) error {
		e.Record.Set(core.TenantIdField, s.tenantB)
		return e.Next()
	})
	res := gatewayRequest(s.mux, http.MethodPost, tsProjectsURL, s.token, s.tenantA, map[string]any{"name": "hooked"})
	if res.Code == http.StatusOK {
		t.Errorf("Expected the database to reject the write, got %s", res.Body.String())
	}
	if total := gatewayCount(t, s.app, "SELECT count(*) FROM tsprojects WHERE name = 'hooked'"); total != 0 {
		t.Errorf("Expected no record written to another tenant, got %d", total)
	}
}

func TestTenantScoped_CollectionRequirements(t *testing.T) {
	s := newTenantScopedSetup(t)

	missingField := core.NewBaseCollection("tsmissing")
	missingField.Fields.Add(&core.TextField{Name: "name"})
	setTenantScoped(t, missingField)
	if err := s.app.Save(missingField); err == nil {
		t.Error("Expected an error without a tenant_id field")
	}

	publicFile := core.NewBaseCollection("tspublicfile")
	publicFile.Fields.Add(
		&core.TextField{Name: core.TenantIdField, Max: 15},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20},
	)
	setTenantScoped(t, publicFile)
	if err := s.app.Save(publicFile); err == nil {
		t.Error("Expected an error with an unprotected file field")
	}

	reloaded, err := s.app.FindCollectionByNameOrId("tsprojects")
	if err != nil {
		t.Fatalf("Failed to reload collection: %v", err)
	}
	raw, err := json.Marshal(reloaded)
	if err != nil {
		t.Fatalf("Failed to marshal collection: %v", err)
	}
	if !strings.Contains(string(raw), `"tenantScoped":true`) {
		t.Errorf("Expected the option to be persisted, got %s", raw)
	}
}

func TestTenantScoped_AMembershipCantBeClaimedWithAChosenId(t *testing.T) {
	s := newTenantScopedSetup(t)

	customers := core.NewAuthCollection("tscustomers")
	customers.CreateRule = types.Pointer("")
	saveModel(t, s.app, customers)

	// the membership remains after its record is deleted
	// (the ids of the existing auth records are already unique across the collections)
	if err := s.app.Delete(s.user); err != nil {
		t.Fatalf("Failed to delete the member: %v", err)
	}

	signup := func(data map[string]any) *httptest.ResponseRecorder {
		data["password"] = "validpassword123"
		data["passwordConfirm"] = "validpassword123"
		return gatewayRequest(s.mux, http.MethodPost, "/api/collections/tscustomers/records", "", "", data)
	}

	res := signup(map[string]any{"id": s.user.Id, "email": "impostor@example.com"})
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "validation_not_unique") {
		t.Errorf("Expected the signup with the id of a membership to fail, got %d: %s", res.Code, res.Body.String())
	}

	other := signup(map[string]any{"email": "newcomer@example.com"})
	if other.Code != http.StatusOK {
		t.Errorf("Expected the signup without a chosen id to succeed, got %d: %s", other.Code, other.Body.String())
	}
}
