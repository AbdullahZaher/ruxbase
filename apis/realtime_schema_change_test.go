package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// A delete captured before a column of the rule was renamed asks for a resync;
// an unrelated new field does not.
func TestRealtimeReplayDeleteAfterSchemaChange(t *testing.T) {
	for _, s := range []struct {
		name, expected string
		change         func(col *core.Collection)
	}{
		{"unrelated field added", "PB_RECORD", func(col *core.Collection) {
			col.Fields.Add(&core.TextField{Name: "added_later"})
		}},
		{"rule column renamed", "PB_RESYNC_REQUIRED", func(col *core.Collection) {
			col.Fields.GetByName("visible").SetName("published")
			rule := "published = true"
			col.ListRule, col.ViewRule = &rule, &rule
		}},
	} {
		t.Run(s.name, func(t *testing.T) {
			testReplayDeleteAfterSchemaChange(t, s.change, s.expected)
		})
	}
}

func testReplayDeleteAfterSchemaChange(t *testing.T, change func(*core.Collection), expected string) {
	node := rtNodes(t, 1, true)[0]
	col := rtCollection(t, node.app, "rt_changed", "visible = true", &core.BoolField{Name: "visible"})

	first := rtConnect(t, node.url, "")
	if status, body, _ := rtSubscribe(t, node.url, first.clientID, "", "", col.Name+"/*"); status != 204 {
		t.Fatalf("initial subscribe: %d %s", status, body)
	}
	record := rtSave(t, node.app, col, map[string]any{"title": "anchor", "visible": true})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()

	if err := node.app.Delete(record); err != nil {
		t.Fatal(err)
	}
	change(col)
	if err := node.app.Save(col); err != nil {
		t.Fatal(err)
	}

	resumed := rtConnect(t, node.url, anchor[0].id)
	defer resumed.cancel()
	if status, body, _ := rtSubscribe(t, node.url, resumed.clientID, "", "", col.Name+"/*"); status != 204 {
		t.Fatalf("resume subscribe: %d %s", status, body)
	}
	events := resumed.waitFor(t, 3*time.Second, func([]rtEvent) bool { return false })
	for _, e := range events {
		if e.name == expected || (expected == "PB_RECORD" && strings.Contains(e.data, `"action":"delete"`)) {
			return
		}
	}
	t.Fatalf("Expected %s, got %+v", expected, events)
}

// Field names longer than the database identifier limit keep their values.
func TestRealtimeLongFieldName(t *testing.T) {
	t.Parallel()

	app, _, client := windowApp(t)
	name := "long_" + strings.Repeat("x", 70)
	col := core.NewBaseCollection("long_named")
	rule := "visible = true"
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: name})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	client.Subscribe("long_named/*")
	record := core.NewRecord(col)
	record.Set("visible", true)
	record.Set(name, "long-value")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	if got := drainMessages(client, 3*time.Second); !strings.Contains(got, "long-value") {
		t.Fatalf("Unexpected events: %q", got)
	}
}

// A field may carry the name of a row alias of the snapshot check.
func TestRealtimeSupersededRowWithReservedLookingField(t *testing.T) {
	t.Parallel()

	app, record, client := windowApp(t)
	// without the counting enrich hook of the test app each version keeps its content
	app.OnRecordEnrich().UnbindAll()
	col := record.Collection()
	col.Fields.Add(&core.TextField{Name: "__pb_rt_row"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	setRow(t, app, record.Id, "visible=true")
	drainMessages(client, time.Second)

	err := app.RunInTransaction(func(tx core.App) error {
		current, err := tx.FindRecordById(col.Name, record.Id)
		if err != nil {
			return err
		}
		current.Set("note", "version-one")
		if err := tx.Save(current); err != nil {
			return err
		}
		current.Set("note", "version-two")
		return tx.Save(current)
	})
	if err != nil {
		t.Fatal(err)
	}
	got := drainMessages(client, 3*time.Second)
	if !strings.Contains(got, "version-one") || !strings.Contains(got, "version-two") {
		t.Fatalf("Missing events: %q", got)
	}
}
