package apis_test

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
	"github.com/jackc/pgx/v5/pgconn"
)

var errSnapshotAccessBackend = &pgconn.PgError{Code: "57P01", Message: "injected snapshot authorization backend termination"}

// Fail only the snapshot rule/filter SELECT. Reconstruction, journal reads,
// membership checks, and all subsequent queries still use real PostgreSQL.
type snapshotAccessBuilder struct {
	dbx.Builder
	failed *atomic.Bool
}

func (b snapshotAccessBuilder) Select(columns ...string) *dbx.SelectQuery {
	return b.Builder.Select(columns...).WithBuildHook(func(q *dbx.Query) {
		q.WithExecHook(func(q *dbx.Query, execute func() error) error {
			if strings.Contains(q.SQL(), "__pb_rt__") && b.failed.CompareAndSwap(false, true) {
				return errSnapshotAccessBackend
			}
			return execute()
		})
	})
}

type snapshotAccessApp struct {
	core.App
	failed atomic.Bool
	live   bool
}

func (a *snapshotAccessApp) ConcurrentDB() dbx.Builder {
	if a.live {
		return a.App.ConcurrentDB()
	}
	return snapshotAccessBuilder{Builder: a.App.ConcurrentDB(), failed: &a.failed}
}

func (a *snapshotAccessApp) CanAccessRecord(record *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
	if a.live && a.failed.CompareAndSwap(false, true) {
		return false, errSnapshotAccessBackend
	}
	return a.App.CanAccessRecord(record, info, rule)
}

type snapshotAccessEvent struct {
	Snapshot string `db:"snapshot"`
	Cursor   string `db:"cursor"`
}

func snapshotAccessFixture(t *testing.T, op, mode, outcome string) (*tests.TestApp, *core.Collection, []snapshotAccessEvent, string) {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	col := core.NewBaseCollection("snapshot_access_records")
	col.Fields.Add(&core.TextField{Name: "label"})
	col.ListRule = types.Pointer("label = 'allowed'")
	if mode == "filter" {
		col.ListRule = types.Pointer("")
	}
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	// Mutations bypass Go hooks; the snapshots and cursor anchors are captured
	// by the same row triggers that produce live and replay history.
	execute := func(query string, params ...dbx.Params) {
		t.Helper()
		q := app.DB().NewQuery(query)
		for _, p := range params {
			q.Bind(p)
		}
		if _, err := q.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	execute(`INSERT INTO snapshot_access_records(id,label) VALUES ('anchor','allowed')`)
	label := "allowed"
	if outcome == "denied" {
		label = "denied"
	}
	if op != "create" {
		execute(`INSERT INTO snapshot_access_records(id,label) VALUES ('first',{:label}),('second','allowed')`, dbx.Params{"label": label})
	}
	cursorExpr := `floor(extract(epoch FROM created)*1000)::bigint::text || '_j.' || id`
	var anchor string
	if err := app.DB().NewQuery(`SELECT ` + cursorExpr + ` FROM _realtime_events WHERE collection_id={:c} ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1`).Bind(dbx.Params{"c": col.Id}).Row(&anchor); err != nil {
		t.Fatal(err)
	}
	switch op {
	case "delete":
		execute(`DELETE FROM snapshot_access_records WHERE id='first'`)
		execute(`DELETE FROM snapshot_access_records WHERE id='second'`)
	case "update":
		execute(`UPDATE snapshot_access_records SET label=label WHERE id='first'`)
		execute(`UPDATE snapshot_access_records SET label=label WHERE id='second'`)
	case "create":
		execute(`INSERT INTO snapshot_access_records(id,label) VALUES ('first',{:label})`, dbx.Params{"label": label})
		execute(`INSERT INTO snapshot_access_records(id,label) VALUES ('second','allowed')`)
	}
	var events []snapshotAccessEvent
	err = app.DB().NewQuery(`SELECT snapshot::text AS snapshot, ` + cursorExpr + ` AS cursor FROM _realtime_events WHERE collection_id={:c} AND op={:op} AND record_id IN ('first','second') ORDER BY commit_xid, created, id COLLATE "C"`).Bind(dbx.Params{"c": col.Id, "op": op}).All(&events)
	if err != nil || len(events) != 2 {
		t.Fatalf("captured %s history: %+v, error=%v", op, events, err)
	}
	return app, col, events, anchor
}

func snapshotAccessReceived(client subscriptions.Client) []string {
	var cursors []string
	for {
		select {
		case msg, open := <-client.Channel():
			if !open {
				return cursors
			}
			cursors = append(cursors, msg.Id)
		default:
			return cursors
		}
	}
}

func TestRealtimeSnapshotAuthorizationFailureStopsLiveAndReplay(t *testing.T) {
	for _, path := range []string{"live", "replay"} {
		for _, mode := range []string{"rule", "filter"} {
			for _, outcome := range []string{"allowed", "denied", "database failure"} {
				t.Run(path+"/"+mode+"/"+outcome, func(t *testing.T) {
					app, col, events, anchor := snapshotAccessFixture(t, "delete", mode, outcome)
					client := subscriptions.NewDefaultClient()
					t.Cleanup(client.Discard)
					topic := col.Name + "/*"
					if mode == "filter" {
						topic += "?options=" + url.QueryEscape(`{"query":{"filter":"label = 'allowed'"}}`)
					}
					client.Subscribe(topic)
					var deliveryApp core.App = app
					fault := &snapshotAccessApp{App: app}
					if outcome == "database failure" {
						deliveryApp = fault
					}
					if path == "live" {
						for _, ev := range events {
							if err := apis.RealtimeDeletedSnapshotForTest(deliveryApp, col, ev.Snapshot, ev.Cursor, client); err != nil {
								t.Fatal(err)
							}
						}
					} else if err := apis.RealtimeReplayForTest(deliveryApp, client, anchor); err != nil {
						t.Fatal(err)
					}
					assertSnapshotAccessResult(t, client, events, outcome, fault.failed.Load())
				})
			}
		}
	}
}

func assertSnapshotAccessResult(t *testing.T, client subscriptions.Client, events []snapshotAccessEvent, outcome string, failed bool) {
	t.Helper()
	got := snapshotAccessReceived(client)
	if outcome == "database failure" {
		if !failed || !client.IsDiscarded() || len(got) != 0 {
			t.Fatalf("failed access must stop before either cursor: injected=%v received=%v discarded=%v", failed, got, client.IsDiscarded())
		}
		return
	}
	want := []string{events[0].Cursor, events[1].Cursor}
	if outcome == "denied" {
		want = want[1:]
	}
	if fmt.Sprint(got) != fmt.Sprint(want) || client.IsDiscarded() {
		t.Fatalf("%s access: received=%v want=%v discarded=%v", outcome, got, want, client.IsDiscarded())
	}
}

func TestRealtimeCurrentRecordAuthorizationFailureStopsReplay(t *testing.T) {
	for _, op := range []string{"create", "update"} {
		for _, outcome := range []string{"allowed", "denied", "database failure"} {
			t.Run(op+"/"+outcome, func(t *testing.T) {
				app, col, events, anchor := snapshotAccessFixture(t, op, "rule", outcome)
				client := subscriptions.NewDefaultClient()
				t.Cleanup(client.Discard)
				client.Subscribe(col.Name + "/*")
				var deliveryApp core.App = app
				fault := &snapshotAccessApp{App: app, live: true}
				if outcome == "database failure" {
					deliveryApp = fault
				}
				if err := apis.RealtimeReplayForTest(deliveryApp, client, anchor); err != nil {
					t.Fatal(err)
				}
				assertSnapshotAccessResult(t, client, events, outcome, fault.failed.Load())
			})
		}
	}
}
