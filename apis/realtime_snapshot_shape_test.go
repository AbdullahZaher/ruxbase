package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// A field may carry the name of a table alias of the snapshot queries.
func TestRealtimeLoadedRowWithFieldNamedT(t *testing.T) {
	t.Parallel()

	for _, field := range []core.Field{&core.TextField{Name: "t"}, &core.JSONField{Name: "t"}} {
		app, record, client := windowApp(t)
		col := record.Collection()
		col.Fields.Add(field)
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}
		setRow(t, app, record.Id, `visible=true, note='own', t='"forged"'`)
		drainMessages(client, time.Second)

		if err := apis.RealtimeHandleClusterRecordMessage(app, "update|"+col.Id+"|"+col.Name+"|"+record.Id); err != nil {
			t.Fatal(field.Type(), err)
		}
		if got := drainMessages(client, 2*time.Second); !strings.Contains(got, `"note":"own"`) {
			t.Fatalf("%s: unexpected events: %q", field.Type(), got)
		}
	}
}

// Long collection and relation names stay within the identifier limit of the snapshot check.
func TestRealtimeSupersededRowWithLongNames(t *testing.T) {
	t.Parallel()

	app, _, client := windowApp(t)
	// without the counting enrich hook of the test app each version keeps its content
	app.OnRecordEnrich().UnbindAll()
	members := core.NewBaseCollection("organization_members")
	members.Fields.Add(&core.TextField{Name: "owner"})
	if err := app.Save(members); err != nil {
		t.Fatal(err)
	}
	member := core.NewRecord(members)
	member.Set("owner", "u1")
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	documents := core.NewBaseCollection("organization_documents")
	rule := "organization_members.owner = 'u1'"
	documents.ListRule, documents.ViewRule = types.Pointer(rule), types.Pointer(rule)
	documents.Fields.Add(&core.RelationField{Name: "organization_members", CollectionId: members.Id, MaxSelect: 5}, &core.TextField{Name: "title"})
	if err := app.Save(documents); err != nil {
		t.Fatal(err)
	}
	client.Subscribe("organization_documents/*")
	drainMessages(client, time.Second)

	err := app.RunInTransaction(func(tx core.App) error {
		record := core.NewRecord(documents)
		record.Set("organization_members", []string{member.Id})
		record.Set("title", "version-one")
		if err := tx.Save(record); err != nil {
			return err
		}
		record.Set("title", "version-two")
		return tx.Save(record)
	})
	if err != nil {
		t.Fatal(err)
	}
	got := drainMessages(client, 3*time.Second)
	if !strings.Contains(got, "version-one") || !strings.Contains(got, "version-two") {
		t.Fatalf("Missing events: %q", got)
	}
}

// A version captured before a column changed cannot be judged and is withheld.
func TestRealtimeIncompleteSnapshotIsWithheld(t *testing.T) {
	t.Parallel()

	app, record, client := windowApp(t)
	col := record.Collection()
	rule := "note != 'restricted'"
	col.ListRule, col.ViewRule = &rule, &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	drainMessages(client, time.Second)

	snapshot := `{"id":"` + record.Id + `","visible":true,"former_note":"restricted"}`
	if err := apis.RealtimeReleaseCapturedRow(app, col, "update", record.Id, snapshot); err != nil {
		t.Fatal(err)
	}
	// the stream is closed instead of the version being silently skipped
	if got := drainMessages(client, 2*time.Second); strings.TrimSpace(got) != "" || !client.IsDiscarded() {
		t.Fatalf("Unexpected events (closed %v): %q", client.IsDiscarded(), strings.TrimSpace(got))
	}
}

// Replication snapshots carry no generated columns.
func TestRealtimeReplicationDeleteWithSearchField(t *testing.T) {
	t.Parallel()

	app, record, client := windowApp(t)
	// without the counting enrich hook of the test app a released delete has content
	app.OnRecordEnrich().UnbindAll()
	col := record.Collection()
	col.Fields.Add(&core.SearchField{Name: "found", Fields: []string{"note"}})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	drainMessages(client, time.Second)

	snapshot := `{"id":"` + record.Id + `","visible":true,"note":"removed-note"}`
	if err := apis.RealtimeBroadcastReplication(app, &cluster.RealtimeEvent{Id: "rt.test", Op: "delete", CollectionId: col.Id, RecordId: record.Id, Snapshot: snapshot, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := drainMessages(client, 2*time.Second); !strings.Contains(got, "removed-note") {
		t.Fatalf("Missing delete, got: %q", got)
	}
}

// A generated column captured as null can't be judged.
func TestRealtimeGeneratedNullIsWithheld(t *testing.T) {
	t.Parallel()

	app, record, client := windowApp(t)
	col := record.Collection()
	col.Fields.Add(&core.TextField{Name: "computed", Generated: true})
	rule := "computed != 'restricted'"
	col.ListRule, col.ViewRule = &rule, &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	drainMessages(client, time.Second)

	snapshot := `{"id":"` + record.Id + `","visible":true,"note":"earlier","computed":null}`
	if err := apis.RealtimeReleaseCapturedRow(app, col, "update", record.Id, snapshot); err != nil {
		t.Fatal(err)
	}
	if got := drainMessages(client, 2*time.Second); strings.Contains(got, "earlier") {
		t.Fatalf("Unexpected events: %q", got)
	}
}
