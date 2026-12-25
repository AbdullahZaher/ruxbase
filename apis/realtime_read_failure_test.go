package apis_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

// A failed read is not a denial: the event would be lost while the stream stays open.
func TestRealtimeFilterColumnReadFailureIsAnError(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	notes := f.collection("zz_filtered", &core.TextField{Name: "title"})
	note := f.record(notes, map[string]any{"title": "a"})
	rule := ""
	info := &core.RequestInfo{Query: map[string]string{"filter": "title != 'x'"}, Headers: map[string]string{}}
	snapshot := `{"id":"` + note.Id + `","title":null}`

	if _, err := apis.RealtimeCheckSnapshotAccess(f.app, note, snapshot, info, &rule); err != nil {
		t.Fatalf("control: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	allowed, err := apis.RealtimeCheckSnapshotAccess(f.app.WithContext(ctx), note, snapshot, info, &rule)
	if allowed || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the read error, got %v %v", allowed, err)
	}
}

func TestRealtimeDanglingRelationReadFailureIsAnError(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	people := f.collection("zz_people", &core.TextField{Name: "name"})
	notes := f.collection("zz_notes", relation("by", people, false), &core.TextField{Name: "title"})
	person := f.record(people, nil)
	note := f.record(notes, map[string]any{"by": person.Id, "title": "first"})
	sent := captured(f, "create", note)
	if err := f.app.Delete(person); err != nil {
		t.Fatal(err)
	}

	// the connection fails right after the related record was found to be missing
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, ok := f.app.ConcurrentDB().(*dbx.DB)
	if !ok {
		t.Fatalf("unexpected db type %T", f.app.ConcurrentDB())
	}
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		if strings.HasPrefix(query, `SELECT count(*) FROM "zz_people"`) {
			cancel()
		}
	}
	defer func() { db.QueryLogFunc = nil }()

	rule := "by.name != 'x'"
	info := &core.RequestInfo{Query: map[string]string{}, Headers: map[string]string{}}
	current := func(*core.Record, *core.RequestInfo, *string) (bool, error) { return true, nil }
	allowed, err := apis.RealtimeCommittedContentAccessCheck(f.app.WithContext(ctx), sent, current)(note, info, &rule)
	if ctx.Err() == nil {
		t.Fatal("the related record was not checked")
	}
	if allowed || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the read error, got %v %v", allowed, err)
	}
}
