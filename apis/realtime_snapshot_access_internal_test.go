package apis

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
	"github.com/jackc/pgx/v5/pgconn"
)

// RealtimeDeletedSnapshotForTest runs production delivery without a background
// release loop, so the injected query failure has one deterministic consumer.
func RealtimeDeletedSnapshotForTest(app core.App, col *core.Collection, snapshot, cursor string, client subscriptions.Client) error {
	d, err := realtimeDeletedSnapshotDelivery(app, col, snapshot, cursor, nil, "")
	if err != nil {
		return err
	}
	d.run(client)
	return nil
}

// RealtimeReplayForTest installs the bounded live gate and runs ordered replay.
func RealtimeReplayForTest(app core.App, client subscriptions.Client, cursor string) error {
	var fence realtimeJournalAnchor
	if err := app.ConcurrentDB().Select(realtimeJournalColumns...).From(realtimeEventsTable).
		OrderBy("commit_xid DESC", "created DESC", `id COLLATE "C" DESC`).Limit(1).One(&fence); err != nil {
		return err
	}
	gate := &realtimeGate{holding: true, fenceReady: true, fence: fence.key(), deadline: time.Now().Add(time.Minute)}
	client.Set(realtimeClientGateKey, gate)
	realtimeReplayCursorForClient(app, client, cursor)
	gate.release(app, client)
	return nil
}

func TestRealtimeMessagePreservesManageAndEnrichmentFailures(t *testing.T) {
	for _, stage := range []string{"manage rule", "enrichment hook"} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fail=%v", stage, fail), func(t *testing.T) {
				app := core.NewBaseApp(core.BaseAppConfig{})
				col := core.NewAuthCollection("snapshot_users")
				col.ListRule = types.Pointer("")
				col.ManageRule = types.Pointer("id != ''")
				record := core.NewRecord(col)
				record.Id = "snapshot_user1"
				failure := &pgconn.PgError{Code: "57P01", Message: "injected delivery preparation failure"}
				if stage == "enrichment hook" {
					app.OnRecordEnrich().BindFunc(func(e *core.RecordEnrichEvent) error {
						if fail {
							return failure
						}
						return e.Next()
					})
				}
				access := func(_ *core.Record, _ *core.RequestInfo, rule *string) (bool, error) {
					if rule == col.ManageRule {
						if stage == "manage rule" && fail {
							return false, failure
						}
						return false, nil // a definite manage denial still permits ordinary delivery
					}
					return true, nil
				}
				msg, ok, err := realtimeBuildRecordMessage(app, col, record, nil, col.Name+"/*", subscriptions.SubscriptionOptions{}, col.ListRule, "delete", "first-cursor", access, func(read func(core.App)) { read(app) }, "")
				if fail {
					if !errors.Is(err, failure) || ok || msg.Id != "" {
						t.Fatalf("%s failure was lost: message=%+v ok=%v error=%v", stage, msg, ok, err)
					}
				} else if err != nil || !ok || msg.Id != "first-cursor" {
					t.Fatalf("positive control failed: message=%+v ok=%v error=%v", msg, ok, err)
				}
			})
		}
	}
}

// RealtimeCurrentRecordForTest runs the live current-record access path.
func RealtimeCurrentRecordForTest(app core.App, record *core.Record, cursor string, client subscriptions.Client) error {
	d, err := realtimeRecordDeliverer(app, "create", record, false, func(r *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, r, info, rule)
	}, cursor, nil, nil)
	if err != nil {
		return err
	}
	d.run(client)
	return nil
}
