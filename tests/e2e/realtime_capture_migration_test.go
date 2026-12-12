package e2e_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgconn"
)

// A late SQL failure must roll back capture DDL, source writes and delivery
// obligations together. The next migration attempt must be able to recover.
func TestRealtimeCapture_MigrationFailureRollsBackAndRecovers(t *testing.T) {
	for _, populated := range []bool{false, true} {
		t.Run(fmt.Sprintf("populated=%t", populated), func(t *testing.T) {
			app, _ := newGatewayTestApp(t)
			col := core.NewBaseCollection("capture_migration_rows")
			saveModel(t, app, col)
			if populated {
				gatewayExec(t, app, "INSERT INTO capture_migration_rows (id) VALUES ('retained')", nil)
			}
			// Preserve old journal evidence with the pre-migration ID format.
			gatewayExec(t, app, "UPDATE _realtime_events SET id = 'legacy.' || id WHERE id LIKE 'rt.capture.%'", nil)
			// Rehearse the forward installation against its genuine absent-object
			// starting state without editing any historical migration.
			gatewayExec(t, app, "DROP FUNCTION public._realtime_capture_row() CASCADE; DROP SEQUENCE public._realtime_capture_sequence; ALTER TABLE public._realtime_events DROP COLUMN capture_expires_at", nil)
			gatewayExec(t, app, "ALTER TABLE public._realtime_replay_gaps DROP COLUMN pruned_xid, DROP COLUMN pruned_created, DROP COLUMN pruned_id, DROP COLUMN pruned_observed_at", nil)
			before := captureMigrationCatalog(t, app)
			rowsBefore := gatewayCount(t, app, "SELECT count(*) FROM capture_migration_rows")
			journalBefore := gatewayCount(t, app, "SELECT count(*) FROM _realtime_events")
			err := app.RunInTransaction(func(tx core.App) error {
				if err := core.InstallRealtimeCapture(tx); err != nil {
					return err
				}
				if err := core.InstallRealtimeRetentionFence(tx); err != nil {
					return err
				}
				if _, err := tx.DB().NewQuery("INSERT INTO capture_migration_rows (id) VALUES ('rolled_back')").Execute(); err != nil {
					return err
				}
				_, err := tx.DB().NewQuery("SELECT 1 / 0").Execute()
				return err
			})
			assertInjectedMigrationError(t, err)
			if after := captureMigrationCatalog(t, app); after != before {
				t.Fatalf("capture function, sequence, trigger or ACL survived rollback\nbefore=%s\nafter=%s", before, after)
			}
			if rows := gatewayCount(t, app, "SELECT count(*) FROM capture_migration_rows"); rows != rowsBefore {
				t.Fatalf("migration rollback changed source rows: %d != %d", rows, rowsBefore)
			}
			if rows := gatewayCount(t, app, "SELECT count(*) FROM _realtime_events"); rows != journalBefore {
				t.Fatalf("migration rollback left a committed delivery obligation: %d != %d", rows, journalBefore)
			}
			if err := app.RunInTransaction(func(tx core.App) error {
				if err := core.InstallRealtimeCapture(tx); err != nil {
					return err
				}
				return core.InstallRealtimeRetentionFence(tx)
			}); err != nil {
				t.Fatalf("migration could not recover after rollback: %v", err)
			}
			gatewayExec(t, app, "INSERT INTO capture_migration_rows (id) VALUES ('recovered')", nil)
			if rows := gatewayCount(t, app, "SELECT count(*) FROM _realtime_events WHERE record_id = 'recovered'"); rows != 1 {
				t.Fatalf("recovered migration did not capture exactly one source mutation: %d", rows)
			}
			if rows := gatewayCount(t, app, "SELECT count(*) FROM capture_migration_rows"); rows != rowsBefore+1 {
				t.Fatalf("recovered migration lost preexisting rows: %d", rows)
			}
		})
	}
}

func TestCumulativeTenant_PolicyMigrationFailureRollsBackAndRecovers(t *testing.T) {
	app, _ := newGatewayTestApp(t)
	gatewayExec(t, app, `
		CREATE TABLE capture_migration_tenant (id text PRIMARY KEY, tenant_id text NOT NULL);
		INSERT INTO capture_migration_tenant VALUES ('retained', 'tenant_a');
		ALTER TABLE capture_migration_tenant ENABLE ROW LEVEL SECURITY;
		GRANT SELECT, INSERT, UPDATE, DELETE ON capture_migration_tenant TO ruxbase_anon, ruxbase_authenticated, ruxbase_api;
		CREATE POLICY tenant_isolation_policy ON capture_migration_tenant AS PERMISSIVE FOR ALL
		TO ruxbase_anon, ruxbase_authenticated, ruxbase_api
		USING (tenant_id = NULLIF(current_setting('ruxbase.tenant_id', true), ''))
		WITH CHECK (tenant_id = NULLIF(current_setting('ruxbase.tenant_id', true), ''));
	`, nil)
	before := tenantMigrationCatalog(t, app)
	err := app.RunInTransaction(func(tx core.App) error {
		if err := core.UpgradeTenantRLSPolicies(tx); err != nil {
			return err
		}
		if _, err := tx.DB().NewQuery("UPDATE capture_migration_tenant SET tenant_id = 'rolled_back'").Execute(); err != nil {
			return err
		}
		_, err := tx.DB().NewQuery("SELECT 1 / 0").Execute()
		return err
	})
	assertInjectedMigrationError(t, err)
	if after := tenantMigrationCatalog(t, app); after != before {
		t.Fatalf("tenant migration left partial policies, grants or functions\nbefore=%s\nafter=%s", before, after)
	}
	if rows := gatewayCount(t, app, "SELECT count(*) FROM capture_migration_tenant WHERE id = 'retained' AND tenant_id = 'tenant_a'"); rows != 1 {
		t.Fatal("tenant migration rollback changed populated source data")
	}
	if err := app.RunInTransaction(func(tx core.App) error { return core.UpgradeTenantRLSPolicies(tx) }); err != nil {
		t.Fatalf("tenant migration could not recover: %v", err)
	}
	if rows := gatewayCount(t, app, "SELECT count(*) FROM pg_policies WHERE schemaname = 'public' AND tablename = 'capture_migration_tenant' AND policyname = 'tenant_isolation_policy' AND permissive = 'RESTRICTIVE'"); rows != 1 {
		t.Fatal("recovered tenant migration did not install the restrictive boundary")
	}
	if rows := gatewayCount(t, app, "SELECT count(*) FROM information_schema.table_privileges WHERE table_schema = 'public' AND table_name = 'capture_migration_tenant' AND grantee IN ('ruxbase_anon','ruxbase_authenticated','ruxbase_api')"); rows != 0 {
		t.Fatalf("unexposed legacy table retained %d external grants", rows)
	}
}

func assertInjectedMigrationError(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22012" {
		t.Fatalf("did not reach the injected late SQL failure: %v", err)
	}
}

func captureMigrationCatalog(t *testing.T, app core.App) string {
	t.Helper()
	return migrationCatalogValue(t, app, `SELECT jsonb_build_object(
		'function', (SELECT jsonb_build_object('definition', pg_get_functiondef(p.oid), 'acl', p.proacl::text) FROM pg_proc p WHERE p.oid = to_regprocedure('public._realtime_capture_row()')),
		'sequence', (SELECT jsonb_build_object('persistence', c.relpersistence, 'acl', c.relacl::text) FROM pg_class c WHERE c.oid = to_regclass('public._realtime_capture_sequence')),
		'capture_expiry', (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='_realtime_events' AND column_name='capture_expires_at'),
		'capture_index', to_regclass('public.idx_realtime_capture_expiry')::text,
		'prune_columns', (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='_realtime_replay_gaps' AND column_name IN ('pruned_xid','pruned_created','pruned_id','pruned_observed_at')),
		'journal_acl', (SELECT relacl::text FROM pg_class WHERE oid = 'public._realtime_events'::regclass),
		'triggers', (SELECT jsonb_agg(jsonb_build_object('table', t.tgrelid::regclass::text, 'definition', pg_get_triggerdef(t.oid)) ORDER BY t.tgrelid::regclass::text, t.tgname) FROM pg_trigger t WHERE t.tgname IN ('ruxbase_realtime_capture', 'ruxbase_realtime_no_truncate'))
	)::text`)
}

func tenantMigrationCatalog(t *testing.T, app core.App) string {
	t.Helper()
	return migrationCatalogValue(t, app, `SELECT jsonb_build_object(
		'policies', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.schemaname, p.tablename, p.policyname) FROM pg_policies p WHERE p.schemaname = 'public'),
		'relation_acl', (SELECT jsonb_agg(jsonb_build_object('table', c.relname, 'acl', c.relacl::text) ORDER BY c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind IN ('r','S')),
		'column_acl', (SELECT jsonb_agg(jsonb_build_object('table', c.relname, 'column', a.attname, 'acl', a.attacl::text) ORDER BY c.relname, a.attnum) FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND a.attnum > 0 AND NOT a.attisdropped),
		'functions', (SELECT jsonb_agg(jsonb_build_object('schema', n.nspname, 'signature', p.oid::regprocedure::text, 'definition', pg_get_functiondef(p.oid), 'acl', p.proacl::text) ORDER BY n.nspname, p.oid::regprocedure::text) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'ruxbase_rls' AND p.prokind = 'f')
	)::text`)
}

func migrationCatalogValue(t *testing.T, app core.App, query string) string {
	t.Helper()
	var value string
	if err := app.DB().NewQuery(query).Row(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
