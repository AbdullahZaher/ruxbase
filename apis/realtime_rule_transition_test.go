package apis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func transitionApp(t *testing.T) (*tests.TestApp, http.Handler) {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return app, mux
}

func setRules(t *testing.T, app core.App, id string, rule *string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(id)
	if err != nil {
		t.Fatal(err)
	}
	col.ListRule, col.ViewRule = rule, rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
}

func subscriber(app core.App, topic string, auth *core.Record, tenant string) *subscriptions.DefaultClient {
	client := subscriptions.NewDefaultClient()
	if auth != nil {
		client.Set(apis.RealtimeClientAuthKey, auth)
	}
	if tenant != "" {
		client.Set(apis.RealtimeClientTenantKey, tenant)
	}
	client.Subscribe(topic, markerName+"/*")
	app.SubscriptionsBroker().Register(client)
	return client
}

const markerName = "transition_marker"

// newMarker creates a public collection whose records mark the end of a delivery:
// every client receives the messages in the write order.
func newMarker(t *testing.T, app core.App) *core.Collection {
	t.Helper()
	col := core.NewBaseCollection(markerName)
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	return col
}

// writeAndCollect saves a record and returns which of the observed clients received it.
func writeAndCollect(t *testing.T, app core.App, col *core.Collection, data map[string]any, marker *core.Collection, observed map[string]*subscriptions.DefaultClient) []string {
	t.Helper()
	record := core.NewRecord(col)
	record.Load(data)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	end := core.NewRecord(marker)
	if err := app.Save(end); err != nil {
		t.Fatal(err)
	}
	var received []string
	for name, client := range observed {
		deadline := time.After(10 * time.Second)
		for done := false; !done; {
			select {
			case m, open := <-client.Channel():
				if !open {
					t.Fatalf("%s: the stream was closed", name)
				}
				if strings.Contains(string(m.Data), record.Id) {
					received = append(received, name)
				}
				done = strings.Contains(string(m.Data), end.Id)
			case <-deadline:
				t.Fatalf("%s: the marker was not delivered", name)
			}
		}
	}
	slices.Sort(received)
	return received
}

const signedInRule = `@request.auth.id != ""`

func TestRealtimeSubscriptionRuleChanges(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_items")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	marker := newMarker(t, app)
	observed := map[string]*subscriptions.DefaultClient{
		"anonymous":     subscriber(app, col.Name+"/*", nil, ""),
		"authenticated": subscriber(app, col.Name+"/*", user, ""),
		"superuser":     subscriber(app, col.Name+"/*", superuser, ""),
	}

	all, signedIn := []string{"anonymous", "authenticated", "superuser"}, []string{"authenticated", "superuser"}
	superusers := []string{"superuser"}
	for _, step := range []struct {
		name string
		rule *string
		want []string
	}{
		{"public", types.Pointer(""), all},
		{"signed in only", types.Pointer(signedInRule), signedIn},
		{"superusers only", nil, superusers},
		{"back to signed in", types.Pointer(signedInRule), signedIn},
		{"public again", types.Pointer(""), all},
	} {
		setRules(t, app, col.Id, step.rule)
		got := writeAndCollect(t, app, col, nil, marker, observed)
		if !slices.Equal(got, step.want) {
			t.Fatalf("%s: delivered to %v, want %v", step.name, got, step.want)
		}
	}
}

func TestRealtimeTenantSubscriptionsAcrossRuleChanges(t *testing.T) {
	app, _ := transitionApp(t)
	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tenants := map[string]string{}
	users := map[string]*core.Record{}
	for name, email := range map[string]string{"a": "test@example.com", "b": "test2@example.com"} {
		tenant, err := app.CreateTenant("Transition "+name, "transition-"+name)
		if err != nil {
			t.Fatal(err)
		}
		user, err := app.FindAuthRecordByEmail("users", email)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		tenants[name], users[name] = tenant.Id, user
	}
	col := core.NewBaseCollection("transition_tenant_items")
	col.TenantScoped = true
	col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	marker := newMarker(t, app)
	observed := map[string]*subscriptions.DefaultClient{"superuser": subscriber(app, col.Name+"/*", superuser, "")}
	for name, user := range users {
		observed[name] = subscriber(app, col.Name+"/*", user, tenants[name])
	}
	write := func() []string {
		return writeAndCollect(t, app, col, map[string]any{core.TenantIdField: tenants["a"]}, marker, observed)
	}

	if got := write(); !slices.Equal(got, []string{"a", "superuser"}) {
		t.Fatalf("initial: %v", got)
	}
	setRules(t, app, col.Id, nil)
	if got := write(); !slices.Equal(got, []string{"superuser"}) {
		t.Fatalf("superusers only: %v", got)
	}
	setRules(t, app, col.Id, types.Pointer(""))
	if got := write(); !slices.Equal(got, []string{"a", "superuser"}) {
		t.Fatalf("public again: %v", got)
	}
}

// Every API rule, for anonymous and authenticated requests.
func TestCollectionRuleTransitionsOverHTTP(t *testing.T) {
	app, mux := transitionApp(t)
	col := core.NewBaseCollection("transition_http_items")
	col.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name string
		rule *string
		// anonymous and authenticated permissions
		anonymous, authenticated bool
	}{
		{"public", types.Pointer(""), true, true},
		{"superusers only", nil, false, false},
		{"signed in only", types.Pointer(signedInRule), false, true},
		{"public again", types.Pointer(""), true, true},
		{"back to signed in", types.Pointer(signedInRule), false, true},
	} {
		fresh, err := app.FindCollectionByNameOrId(col.Id)
		if err != nil {
			t.Fatal(err)
		}
		fresh.ListRule, fresh.ViewRule = step.rule, step.rule
		fresh.CreateRule, fresh.UpdateRule, fresh.DeleteRule = step.rule, step.rule, step.rule
		if err := app.Save(fresh); err != nil {
			t.Fatal(err)
		}
		app.Cluster().Resync()

		for _, actor := range []struct {
			name, token string
			allowed     bool
		}{
			{"anonymous", "", step.anonymous},
			{"authenticated", token, step.authenticated},
		} {
			existing := core.NewRecord(fresh)
			existing.Set("label", "existing-"+core.GenerateDefaultRandomId())
			if err := app.Save(existing); err != nil {
				t.Fatal(err)
			}
			call := func(method, url, body string) (int, string) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(method, url, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				if actor.token != "" {
					req.Header.Set("Authorization", actor.token)
				}
				mux.ServeHTTP(w, req)
				return w.Code, w.Body.String()
			}
			records := "/api/collections/" + col.Name + "/records"
			one := records + "/" + existing.Id
			label := step.name + " / " + actor.name

			_, list := call(http.MethodGet, records+"?perPage=500", "")
			_, sync := call(http.MethodGet, "/api/realtime/sync?collection="+col.Id, "")
			view, _ := call(http.MethodGet, one, "")
			create, _ := call(http.MethodPost, records, `{"label":"new"}`)
			update, _ := call(http.MethodPatch, one, `{"label":"changed"}`)
			remove, _ := call(http.MethodDelete, one, "")

			marker := existing.GetString("label")
			for operation, got := range map[string]bool{
				"list":   strings.Contains(list, marker),
				"sync":   strings.Contains(sync, existing.Id),
				"view":   view == http.StatusOK,
				"create": create == http.StatusOK,
				"update": update == http.StatusOK,
				"delete": remove == http.StatusNoContent,
			} {
				if got != actor.allowed {
					t.Errorf("%s / %s: allowed=%t, want %t", label, operation, got, actor.allowed)
				}
			}
		}
	}
}

func TestRealtimeSubscriptionHiddenFields(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_hidden_items")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: "internal_note"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	guest := subscriber(app, col.Name+"/*", nil, "")

	fresh, err := app.FindCollectionByNameOrId(col.Id)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Fields.GetByName("internal_note").SetHidden(true)
	if err := app.Save(fresh); err != nil {
		t.Fatal(err)
	}

	record := core.NewRecord(col)
	record.Set("internal_note", "hidden-value")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	select {
	case m := <-guest.Channel():
		if strings.Contains(string(m.Data), "hidden-value") {
			t.Fatalf("unexpected hidden field: %s", m.Data)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the record was not delivered")
	}
}

func saveField(t *testing.T, app core.App, id string, change func(col *core.Collection)) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(id)
	if err != nil {
		t.Fatal(err)
	}
	change(col)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
}

func TestRealtimeSubscriptionRuleOnAddedField(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_added_field")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	marker := newMarker(t, app)
	observed := map[string]*subscriptions.DefaultClient{
		"anonymous":     subscriber(app, col.Name+"/*", nil, ""),
		"authenticated": subscriber(app, col.Name+"/*", user, ""),
	}
	saveField(t, app, col.Id, func(c *core.Collection) {
		c.Fields.Add(&core.BoolField{Name: "published"})
		rule := signedInRule + " && published != true"
		c.ListRule, c.ViewRule = &rule, &rule
	})

	if got := writeAndCollect(t, app, col, nil, marker, observed); !slices.Equal(got, []string{"authenticated"}) {
		t.Fatalf("delivered to %v", got)
	}
}

func TestRealtimeSubscriptionHiddenFieldFilter(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_filter")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: "internal_note"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	marker := newMarker(t, app)
	filtered := func(filter string) *subscriptions.DefaultClient {
		options, err := json.Marshal(map[string]any{"query": map[string]string{"filter": filter}})
		if err != nil {
			t.Fatal(err)
		}
		return subscriber(app, col.Name+"/*?options="+url.QueryEscape(string(options)), nil, "")
	}
	observed := map[string]*subscriptions.DefaultClient{
		"matching": filtered("internal_note~'secr'"),
		"other":    filtered("internal_note~'zzzz'"),
	}
	saveField(t, app, col.Id, func(c *core.Collection) { c.Fields.GetByName("internal_note").SetHidden(true) })

	got := writeAndCollect(t, app, col, map[string]any{"internal_note": "secret"}, marker, observed)
	if len(got) != 0 {
		t.Fatalf("delivered to %v", got)
	}
}

// Only values that were loaded are exported.
func TestRealtimeSubscriptionOmitsUnloadedFields(t *testing.T) {
	app, _ := transitionApp(t)
	// events of a collection with enrich hooks carry the stored record with all its fields
	app.OnRecordEnrich().UnbindAll()
	col := core.NewBaseCollection("transition_unloaded")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	values := map[string]any{
		"added_text":   "kept",
		"added_bool":   true,
		"added_number": 5,
		"added_date":   "2026-01-02 03:04:05.000Z",
		"added_json":   map[string]any{"k": 1},
		"added_tags":   []string{"a", "b"},
	}
	saveField(t, app, col.Id, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "added_text"},
			&core.BoolField{Name: "added_bool"},
			&core.NumberField{Name: "added_number"},
			&core.DateField{Name: "added_date"},
			&core.JSONField{Name: "added_json"},
			&core.SelectField{Name: "added_tags", Values: []string{"a", "b"}, MaxSelect: 2},
		)
	})
	current, err := app.FindRecordById(col.Id, record.Id)
	if err != nil {
		t.Fatal(err)
	}
	current.Load(values)
	if err := app.Save(current); err != nil {
		t.Fatal(err)
	}

	clients := map[string]*subscriptions.DefaultClient{
		"anonymous": subscriber(app, col.Name+"/*", nil, ""),
		"superuser": subscriber(app, col.Name+"/*", superuser, ""),
	}
	expect := func(action string) {
		t.Helper()
		for name, client := range clients {
			data := nextMessage(t, client, action)
			for field := range values {
				if strings.Contains(data, `"`+field+`"`) {
					t.Fatalf("%s %s: unexpected %s in %s", name, action, field, data)
				}
			}
			if !strings.Contains(data, `"label":"changed"`) {
				t.Fatalf("%s %s: unexpected payload %s", name, action, data)
			}
		}
	}

	record.Set("label", "changed")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	expect("update")
	if err := app.Delete(record); err != nil {
		t.Fatal(err)
	}
	expect("delete")
}

func nextMessage(t *testing.T, client *subscriptions.DefaultClient, action string) string {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-client.Channel():
			if data := string(m.Data); strings.Contains(data, `"action":"`+action+`"`) {
				return data
			}
		case <-deadline:
			t.Fatalf("no %s message", action)
		}
	}
}

// Delivery uses the stored collection, not the state of the writer's object.
func TestRealtimeSubscriptionIgnoresUnsavedRules(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_unsaved")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	own, err := app.FindCollectionByNameOrId(col.Id)
	if err != nil {
		t.Fatal(err)
	}
	own.ListRule, own.ViewRule = types.Pointer(""), types.Pointer("")
	marker := newMarker(t, app)
	observed := map[string]*subscriptions.DefaultClient{"anonymous": subscriber(app, col.Name+"/*", nil, "")}

	if got := writeAndCollect(t, app, own, nil, marker, observed); len(got) != 0 {
		t.Fatalf("delivered to %v", got)
	}
}

// Saving refreshes the original values; enrich hooks see them after an unrelated change.
func TestRealtimeSubscriptionKeepsOriginalValues(t *testing.T) {
	app, _ := transitionApp(t)
	col := core.NewBaseCollection("transition_original")
	col.ListRule, col.ViewRule = types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.Set("label", "before")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	saveField(t, app, col.Id, func(c *core.Collection) { c.Fields.Add(&core.BoolField{Name: "added"}) })

	app.OnRecordEnrich(col.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		e.Record.WithCustomData(true)
		e.Record.Set("seen_original", e.Record.Original().GetString("label"))
		return e.Next()
	})
	client := subscriber(app, col.Name+"/*", nil, "")

	record.Set("label", "after")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	if data := nextMessage(t, client, "update"); !strings.Contains(data, `"seen_original":"after"`) {
		t.Fatalf("unexpected payload %s", data)
	}
}
