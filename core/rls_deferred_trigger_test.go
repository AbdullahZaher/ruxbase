package core_test

import (
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The deferred trigger records the role and the transaction settings it sees when
// it fires. Deferred constraint triggers fire at COMMIT, so the values show the
// effective state that the commit runs with, which must be the caller's state
// (the same as before the RLS transaction helpers existed), not the RLS API role.
const deferredTriggerFixture = `
CREATE TABLE rb_defer_src (id TEXT PRIMARY KEY);
CREATE TABLE rb_defer_audit (
	id TEXT PRIMARY KEY,
	who TEXT NOT NULL,
	tenant TEXT NOT NULL,
	guard TEXT NOT NULL,
	rule TEXT NOT NULL
);
CREATE FUNCTION rb_defer_audit_fn() RETURNS trigger LANGUAGE plpgsql AS $fn$
BEGIN
	INSERT INTO rb_defer_audit (id, who, tenant, guard, rule) VALUES (
		NEW.id,
		current_user,
		COALESCE(current_setting('ruxbase.tenant_id', true), ''),
		COALESCE(current_setting('` + core.RLSTenantGuardSetting + `', true), ''),
		COALESCE(current_setting('ruxbase.rule', true), '')
	);
	RETURN NULL;
END
$fn$;
CREATE CONSTRAINT TRIGGER rb_defer_trg AFTER INSERT ON rb_defer_src
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION rb_defer_audit_fn();
GRANT SELECT, INSERT ON rb_defer_src, rb_defer_audit TO ` + core.RLSAPIRole + `;
`

type deferredAuditRow struct {
	Who    string `db:"who"`
	Tenant string `db:"tenant"`
	Guard  string `db:"guard"`
	Rule   string `db:"rule"`
}

func newDeferredTriggerApp(t *testing.T) (*tests.TestApp, string) {
	t.Helper()

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv:    "pb_test_env",
		RLSStrict:        true,
		DataMaxOpenConns: 1,
		DataMaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	if _, err := app.DB().NewQuery(deferredTriggerFixture).Execute(); err != nil {
		t.Fatalf("fixture: %v", err)
	}

	var callerRole string
	if err := app.DB().NewQuery("SELECT current_user").Row(&callerRole); err != nil {
		t.Fatal(err)
	}

	return app, callerRole
}

func insertDeferredSource(app core.App, id string) error {
	_, err := app.DB().NewQuery("INSERT INTO rb_defer_src (id) VALUES ({:id})").
		Bind(dbx.Params{"id": id}).
		Execute()
	return err
}

// deferredRLSInsertRole is the role a deferred trigger of an insert made under the
// RLS API role observes, as measured on the verified baseline: PostgreSQL 18 runs
// the trigger as the role that queued the row, earlier versions as the role
// current at commit (the caller).
func deferredRLSInsertRole(t *testing.T, app core.App, callerRole string) string {
	t.Helper()

	var version int
	if err := app.DB().NewQuery("SELECT current_setting('server_version_num')::int").Row(&version); err != nil {
		t.Fatal(err)
	}
	if version >= 180000 {
		return core.RLSAPIRole
	}
	return callerRole
}

func readDeferredAudit(t *testing.T, app core.App, id string) deferredAuditRow {
	t.Helper()

	var row deferredAuditRow
	err := app.DB().NewQuery("SELECT who, tenant, guard, rule FROM rb_defer_audit WHERE id = {:id}").
		Bind(dbx.Params{"id": id}).
		One(&row)
	if err != nil {
		t.Fatalf("audit row %q: %v", id, err)
	}
	return row
}

func assertDeferredCommitState(t *testing.T, row deferredAuditRow, wantWho, wantTenant, wantGuard, wantRule string) {
	t.Helper()

	if row.Who != wantWho {
		t.Errorf("deferred trigger role = %q, want %q", row.Who, wantWho)
	}
	if row.Tenant != wantTenant {
		t.Errorf("deferred trigger tenant setting = %q, want %q", row.Tenant, wantTenant)
	}
	if row.Guard != wantGuard {
		t.Errorf("deferred trigger tenant guard = %q, want %q", row.Guard, wantGuard)
	}
	if row.Rule != wantRule {
		t.Errorf("deferred trigger rule setting = %q, want %q", row.Rule, wantRule)
	}
}

func TestDeferredTriggerSeesCallerStateAfterTopLevelRLSTransaction(t *testing.T) {
	app, callerRole := newDeferredTriggerApp(t)

	err := core.RunAsRLSRole(app, nil, core.RLSRuleList, func(txApp core.App) error {
		return insertDeferredSource(txApp, "top-rls")
	})
	if err != nil {
		t.Fatalf("top-level RLS transaction: %v", err)
	}

	assertDeferredCommitState(t, readDeferredAudit(t, app, "top-rls"), deferredRLSInsertRole(t, app, callerRole), "", "", "")
}

func TestDeferredTriggerSeesCallerStateAfterTopLevelTenantWriteGuard(t *testing.T) {
	app, callerRole := newDeferredTriggerApp(t)

	err := core.RunWithTenantWriteGuard(app, "tenant-a", func(txApp core.App) error {
		return insertDeferredSource(txApp, "top-guard")
	})
	if err != nil {
		t.Fatalf("top-level tenant write guard: %v", err)
	}

	assertDeferredCommitState(t, readDeferredAudit(t, app, "top-guard"), callerRole, "", "", "")
}

func TestDeferredTriggerSeesCallerStateAfterNestedRLSTransaction(t *testing.T) {
	app, callerRole := newDeferredTriggerApp(t)

	err := app.RunInTransaction(func(outer core.App) error {
		return core.RunAsRLSRole(outer, nil, core.RLSRuleList, func(txApp core.App) error {
			return insertDeferredSource(txApp, "nested-rls")
		})
	})
	if err != nil {
		t.Fatalf("nested RLS transaction: %v", err)
	}

	assertDeferredCommitState(t, readDeferredAudit(t, app, "nested-rls"), deferredRLSInsertRole(t, app, callerRole), "", "", "")
}

func TestDeferredTriggerNotFiredAfterRolledBackRLSTransaction(t *testing.T) {
	app, callerRole := newDeferredTriggerApp(t)

	boom := errors.New("rollback")
	err := core.RunAsRLSRole(app, nil, core.RLSRuleList, func(txApp core.App) error {
		if err := insertDeferredSource(txApp, "rolled-back"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want the rollback error, got %v", err)
	}

	var count int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM rb_defer_audit").Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rolled-back transaction left %d audit rows", count)
	}

	// the connection must not keep the RLS state after the rollback
	var user, rule string
	err = app.DB().NewQuery("SELECT current_user, COALESCE(current_setting('ruxbase.rule', true), '')").
		Row(&user, &rule)
	if err != nil {
		t.Fatal(err)
	}
	if user != callerRole || rule != "" {
		t.Fatalf("connection state after rollback: user=%q rule=%q", user, rule)
	}
}
