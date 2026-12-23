// Regression tests for resume on a database without tenant tables and for
// deletes made through custom models.

package apis_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// A clean install has no tenant tables: a signed in user must still resume.
func TestRealtimeRelease_ResumeWithoutTenantTables(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	if _, err := node.app.DB().NewQuery("DROP TABLE IF EXISTS public._tenant_memberships, public._tenants CASCADE").Execute(); err != nil {
		t.Fatal(err)
	}
	col := rtCollection(t, node.app, "rt_plain", `@request.auth.id != ""`)
	users, err := node.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(users)
	user.SetEmail("resume@example.com")
	user.SetPassword("1234567890")
	if err := node.app.Save(user); err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	subscribe := func(t *testing.T, stream *rtStream) {
		if status, body, _ := rtSubscribe(t, node.url, stream.clientID, token, "", col.Name+"/*"); status != 204 {
			t.Fatalf("subscribe: %d %s", status, body)
		}
	}
	first := rtConnect(t, node.url, "")
	subscribe(t, first)
	rtSave(t, node.app, col, map[string]any{"title": "anchor"})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()
	rtSave(t, node.app, col, map[string]any{"title": "missed"})

	resumed := rtConnect(t, node.url, anchor[0].id)
	subscribe(t, resumed)
	records, resync := rtCountRecords(resumed.waitFor(t, 2*time.Second, func([]rtEvent) bool { return false }))
	if resync != "" || records != 1 {
		t.Errorf("replayed=%d resync=%q", records, resync)
	}
}

type rtCustomModel struct {
	core.BaseModel
	table string
}

func (m *rtCustomModel) TableName() string { return m.table }

// A delete through a custom model must not leave its prepared message behind for
// the next delete of the same id.
func TestRealtimeRelease_CustomModelDeleteKeepsLaterDeletes(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	col := rtCollection(t, node.app, "rt_custom", "")
	stream := rtConnect(t, node.url, "")
	rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*")

	const id = "rtcustom0000001"
	rtSave(t, node.app, col, map[string]any{"id": id, "title": "g1"})
	custom := &rtCustomModel{table: col.Name}
	custom.Id = id
	custom.MarkAsNotNew()
	if err := node.app.Delete(custom); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 2 })

	rtSave(t, node.app, col, map[string]any{"id": id, "title": "g2"})
	record, err := node.app.FindRecordById(col, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := node.app.Delete(record); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 4 })
	time.Sleep(time.Second)

	for _, client := range node.app.SubscriptionsBroker().Clients() {
		// the sealed keys carry a transaction id, so every stored key is checked
		for _, key := range reflect.ValueOf(client).Elem().FieldByName("store").MapKeys() {
			if strings.HasPrefix(key.String(), "delete/") {
				t.Errorf("a prepared delete stayed on the client: %s", key.String())
			}
		}
	}

	got := rtActions(stream.snapshot())
	if want := "create:g1,delete:g1,create:g2,delete:g2"; got != want {
		t.Errorf("want %s got %s", want, got)
	}
}

// A multi valued tenant_id is not a tenant for live delivery, so replay must not
// filter those records out.
func TestRealtimeRelease_MultiValueTenantFieldReplays(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	col := rtCollection(t, node.app, "rt_multi", "", &core.SelectField{Name: "tenant_id", Values: []string{"x", "y"}, MaxSelect: 2})

	first := rtConnect(t, node.url, "")
	rtSubscribe(t, node.url, first.clientID, "", "", col.Name+"/*")
	rtSave(t, node.app, col, map[string]any{"title": "anchor", "tenant_id": []string{"x"}})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()
	rtSave(t, node.app, col, map[string]any{"title": "missed", "tenant_id": []string{"x"}})

	resumed := rtConnect(t, node.url, anchor[0].id)
	rtSubscribe(t, node.url, resumed.clientID, "", "", col.Name+"/*")
	records, resync := rtCountRecords(resumed.waitFor(t, 2*time.Second, func([]rtEvent) bool { return false }))
	if resync != "" || records != 1 {
		t.Errorf("replayed=%d resync=%q", records, resync)
	}
}
