package apis_test

import (
	"errors"
	"fmt"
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
)

type tenantAuthorityFault struct {
	armed  atomic.Bool
	failed atomic.Bool
	checks atomic.Int32
	probe  bool
}

// Wrap the real BaseApp's builders at connection creation. This exercises
// CanAccessRecord's actual receiver as well as snapshot authorization. Only the
// RequestTenantId authority queries use NewQuery with these exact statements;
// the independently required auth-row EXISTS query remains untouched.
type tenantAuthorityBuilder struct {
	dbx.Builder
	fault *tenantAuthorityFault
}

func (b tenantAuthorityBuilder) NewQuery(sql string) *dbx.Query {
	q := b.Builder.NewQuery(sql)
	membership := strings.Contains(sql, "SELECT count(*) FROM {{_tenant_memberships}} m")
	probe := strings.Contains(sql, "SELECT to_regclass('_tenant_memberships') IS NOT NULL")
	if membership || probe {
		q.WithExecHook(func(_ *dbx.Query, execute func() error) error {
			b.fault.checks.Add(1)
			if (probe == b.fault.probe) && b.fault.armed.CompareAndSwap(true, false) {
				b.fault.failed.Store(true)
				return errSnapshotAccessBackend
			}
			return execute()
		})
	}
	return q
}

func tenantAuthorityFixture(t *testing.T, op, outcome string, probe bool) (*tests.TestApp, *core.Collection, *core.Record, []snapshotAccessEvent, string, *tenantAuthorityFault) {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	fault := &tenantAuthorityFault{probe: probe}
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DBConnect: func(dsn string) (*dbx.DB, error) {
		db, err := core.DefaultDBConnect(dsn)
		if err == nil {
			db.Builder = tenantAuthorityBuilder{Builder: db.Builder, fault: fault}
		}
		return db, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	tenant, err := app.CreateTenant("Realtime Authority", "realtime-authority")
	if err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	firstTenant := tenant.Id
	if outcome == "denied" {
		other, err := app.CreateTenant("No Membership", "no-membership")
		if err != nil {
			t.Fatal(err)
		}
		firstTenant = other.Id
	}
	col := core.NewBaseCollection("tenant_authority_records")
	col.TenantScoped = true
	col.ListRule = types.Pointer("")
	col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	execute := func(sql string, params dbx.Params) {
		t.Helper()
		if _, err := app.DB().NewQuery(sql).Bind(params).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	execute(`INSERT INTO tenant_authority_records(id,tenant_id) VALUES ('anchor',{:tenant})`, dbx.Params{"tenant": tenant.Id})
	if op == "delete" {
		execute(`INSERT INTO tenant_authority_records(id,tenant_id) VALUES ('first',{:first}),('second',{:second})`, dbx.Params{"first": firstTenant, "second": tenant.Id})
	}
	cursorExpr := `floor(extract(epoch FROM created)*1000)::bigint::text || '_j.' || id`
	var anchor string
	if err := app.DB().NewQuery(`SELECT ` + cursorExpr + ` FROM _realtime_events WHERE collection_id={:c} ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1`).Bind(dbx.Params{"c": col.Id}).Row(&anchor); err != nil {
		t.Fatal(err)
	}
	if op == "delete" {
		execute(`DELETE FROM tenant_authority_records WHERE id='first'`, nil)
		execute(`DELETE FROM tenant_authority_records WHERE id='second'`, nil)
	} else {
		execute(`INSERT INTO tenant_authority_records(id,tenant_id) VALUES ('first',{:tenant})`, dbx.Params{"tenant": firstTenant})
		execute(`INSERT INTO tenant_authority_records(id,tenant_id) VALUES ('second',{:tenant})`, dbx.Params{"tenant": tenant.Id})
	}
	var events []snapshotAccessEvent
	if err := app.DB().NewQuery(`SELECT snapshot::text AS snapshot, ` + cursorExpr + ` AS cursor FROM _realtime_events WHERE collection_id={:c} AND op={:op} AND record_id IN ('first','second') ORDER BY commit_xid,created,id COLLATE "C"`).Bind(dbx.Params{"c": col.Id, "op": op}).All(&events); err != nil || len(events) != 2 {
		t.Fatalf("expected two actual captured events: %+v, error=%v", events, err)
	}
	return app, col, user, events, anchor, fault
}

func TestRealtimeTenantAuthorityFailureStopsLiveAndReplay(t *testing.T) {
	for _, path := range []string{"live", "replay"} {
		for _, op := range []string{"create", "delete"} {
			for _, probe := range []bool{false, true} {
				for _, outcome := range []string{"allowed", "denied", "database failure"} {
					t.Run(fmt.Sprintf("%s/%s/probe=%v/%s", path, op, probe, outcome), func(t *testing.T) {
						app, col, user, events, anchor, fault := tenantAuthorityFixture(t, op, outcome, probe)
						client := subscriptions.NewDefaultClient()
						t.Cleanup(client.Discard)
						client.Subscribe(col.Name + "/*")
						client.Set(apis.RealtimeClientAuthKey, user)
						// An unbound authenticated session still needs independent active
						// membership checks for every record tenant and delivery.
						fault.checks.Store(0)
						fault.armed.Store(outcome == "database failure")
						if path == "replay" {
							if err := apis.RealtimeReplayForTest(app, client, anchor); err != nil {
								t.Fatal(err)
							}
						} else {
							for i, ev := range events {
								var err error
								if op == "delete" {
									err = apis.RealtimeDeletedSnapshotForTest(app, col, ev.Snapshot, ev.Cursor, client)
								} else {
									id := []string{"first", "second"}[i]
									record, loadErr := app.FindRecordById(col, id)
									if loadErr != nil {
										t.Fatal(loadErr)
									}
									err = apis.RealtimeCurrentRecordForTest(app, record, ev.Cursor, client)
								}
								if err != nil {
									t.Fatal(err)
								}
							}
						}
						if fault.checks.Load() == 0 {
							t.Fatal("tenant authority path was not exercised")
						}
						assertSnapshotAccessResult(t, client, events, outcome, fault.failed.Load())
					})
				}
			}
		}
	}
}

func TestRealtimeTenantAuthorityTypedFailureAndRequestCache(t *testing.T) {
	for _, probe := range []bool{false, true} {
		t.Run(fmt.Sprintf("probe=%v", probe), func(t *testing.T) {
			app, col, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", probe)
			record, err := app.FindRecordById(col, "first")
			if err != nil {
				t.Fatal(err)
			}
			info := core.WithRecordTenant(&core.RequestInfo{Auth: user}, record)
			fault.armed.Store(true)
			if tenant, err := core.CheckRequestTenantId(app, info); tenant != "" || !errors.Is(err, errSnapshotAccessBackend) {
				t.Fatalf("typed tenant failure lost: tenant=%q error=%v", tenant, err)
			}
			fault.armed.Store(true)
			if tenant := core.RequestTenantId(app, info); tenant != "" || fault.armed.Load() {
				t.Fatalf("legacy helper must fail closed without caching failed decisions: tenant=%q", tenant)
			}
			if tenant, err := core.CheckRequestTenantId(app, info); tenant != record.GetString(core.TenantIdField) || err != nil {
				t.Fatalf("failed authority query was cached as denial: tenant=%q error=%v", tenant, err)
			}
			before := fault.checks.Load()
			if tenant, err := core.CheckRequestTenantId(app, info); tenant != record.GetString(core.TenantIdField) || err != nil || fault.checks.Load() != before {
				t.Fatalf("completed request-local decision was not reused: tenant=%q error=%v", tenant, err)
			}
			if err := app.RemoveTenantMember(record.GetString(core.TenantIdField), user.Id); err != nil {
				t.Fatal(err)
			}
			fresh := core.WithRecordTenant(&core.RequestInfo{Auth: user}, record)
			if tenant, err := core.CheckRequestTenantId(app, fresh); tenant != "" || err != nil {
				t.Fatalf("removed membership must be a definite denial on a fresh message: tenant=%q error=%v", tenant, err)
			}
			if allowed, err := app.CanAccessRecord(record, fresh, col.ListRule); allowed || err != nil {
				t.Fatalf("live access broadened after membership removal: allowed=%v error=%v", allowed, err)
			}
		})
	}
}
