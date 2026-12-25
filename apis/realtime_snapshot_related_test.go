package apis_test

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// A cascading delete removes the related rows that the rule reads. They must not
// be judged as null, nor as never having existed.
func TestRealtimeSnapshotAfterCascadeIsNotPermissive(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	save := func(model core.Model) {
		t.Helper()
		if err := app.Save(model); err != nil {
			t.Fatal(err)
		}
	}
	projects := core.NewBaseCollection("cascade_projects")
	projects.Fields.Add(&core.BoolField{Name: "locked"})
	save(projects)
	tasks := core.NewBaseCollection("cascade_tasks")
	tasks.Fields.Add(&core.RelationField{Name: "project", CollectionId: projects.Id, MaxSelect: 1, CascadeDelete: true})
	save(tasks)
	notes := core.NewBaseCollection("cascade_notes")
	notes.Fields.Add(
		&core.RelationField{Name: "task", CollectionId: tasks.Id, MaxSelect: 1, CascadeDelete: true},
		&core.TextField{Name: "reason"},
	)
	save(notes)

	project := core.NewRecord(projects)
	project.Set("locked", true)
	save(project)
	task := core.NewRecord(tasks)
	task.Set("project", project.Id)
	save(task)
	note := core.NewRecord(notes)
	note.Set("task", task.Id)
	note.Set("reason", "secret")
	save(note)

	if err := app.Delete(project); err != nil {
		t.Fatal(err)
	}
	var snapshot string
	if err := app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE op='delete' AND record_id='" + task.Id + "'").Row(&snapshot); err != nil {
		t.Fatal(err)
	}

	info := &core.RequestInfo{Query: map[string]string{}, Headers: map[string]string{}}
	for _, rule := range []string{"project.locked != true", "cascade_notes_via_task.reason != 'secret'"} {
		allowed, err := apis.RealtimeCheckDeletedAccess(app, task, snapshot, info, &rule)
		if allowed {
			t.Errorf("%q: the captured row must not be permitted (%v)", rule, err)
		}
	}

	rule := "project.locked != true"
	if _, err := apis.RealtimeCheckDeletedAccess(app, task, snapshot, info, &rule); !errors.Is(err, apis.ErrRealtimeSnapshotIncomplete) {
		t.Fatalf("expected an unverifiable snapshot, got %v", err)
	}

	// comparing the relation id itself doesn't read the related row
	idRule := "project != ''"
	if allowed, err := apis.RealtimeCheckDeletedAccess(app, task, snapshot, info, &idRule); err != nil || !allowed {
		t.Fatalf("expected the id comparison to pass, got %v %v", allowed, err)
	}
}
