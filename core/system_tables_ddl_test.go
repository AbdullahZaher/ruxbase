package core_test

import (
	"os"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// TestPostgreSQL_QUAL06_CrossNodeDDLSerialization verifies that two independent
// BaseApp nodes (separate DB pools and sessions) can concurrently initialize
// IAM, RBAC, and ServiceAccounts system tables without pg_type_typname_nsp_index
// races, that XactLock is reentrant within a transaction, and that memoization
// fast-paths subsequent calls.
func TestPostgreSQL_QUAL06_CrossNodeDDLSerialization(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	fixture, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatalf("NewTestDatabase: %v", err)
	}
	defer tests.DropTestDatabase(fixture.Name)

	nodeA := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: fixture.URL,
		DataDir:     t.TempDir(),
	})
	if err := nodeA.Bootstrap(); err != nil {
		t.Fatalf("nodeA Bootstrap: %v", err)
	}
	defer func() { _ = nodeA.ClearBootstrap() }()

	nodeB := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: fixture.URL,
		DataDir:     t.TempDir(),
	})
	if err := nodeB.Bootstrap(); err != nil {
		t.Fatalf("nodeB Bootstrap: %v", err)
	}
	defer func() { _ = nodeB.ClearBootstrap() }()

	// Reset physical system tables and per-node memoization so both nodes race
	// from a clean slate using independent PostgreSQL sessions.
	_, err = nodeA.NonconcurrentDB().NewQuery(`
		DROP TABLE IF EXISTS _service_accounts, _roles, _tenant_memberships, _tenants CASCADE
	`).Execute()
	if err != nil {
		t.Fatalf("drop system tables: %v", err)
	}
	nodeA.ResetSystemTablesOnceForTest()
	nodeB.ResetSystemTablesOnceForTest()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 32)

	for _, node := range []*core.BaseApp{nodeA, nodeB} {
		for range 4 {
			wg.Add(3)
			go func(app *core.BaseApp) {
				defer wg.Done()
				<-start
				errs <- app.EnsureIAMSystemTables()
			}(node)
			go func(app *core.BaseApp) {
				defer wg.Done()
				<-start
				errs <- app.EnsureRBACSystemTables()
			}(node)
			go func(app *core.BaseApp) {
				defer wg.Done()
				<-start
				errs <- app.EnsureServiceAccountsSystemTable()
			}(node)
		}
	}

	close(start)
	wg.Wait()
	close(errs)

	for e := range errs {
		if e != nil {
			t.Fatalf("cross-node concurrent Ensure* failed: %v", e)
		}
	}

	for name, node := range map[string]*core.BaseApp{"nodeA": nodeA, "nodeB": nodeB} {
		iamReady, rbacReady, svcReady := node.SystemTablesReadyForTest()
		if !iamReady || !rbacReady || !svcReady {
			t.Fatalf("%s expected all ready flags true, got iam=%v rbac=%v svc=%v", name, iamReady, rbacReady, svcReady)
		}
		// Fast-path memoized calls must succeed.
		if err := node.EnsureIAMSystemTables(); err != nil {
			t.Fatalf("%s memoized EnsureIAMSystemTables failed: %v", name, err)
		}
		if err := node.EnsureRBACSystemTables(); err != nil {
			t.Fatalf("%s memoized EnsureRBACSystemTables failed: %v", name, err)
		}
		if err := node.EnsureServiceAccountsSystemTable(); err != nil {
			t.Fatalf("%s memoized EnsureServiceAccountsSystemTable failed: %v", name, err)
		}
	}

	// Verify reentrant XactLock within a single transaction.
	err = nodeA.RunInTransaction(func(txApp core.App) error {
		if err := cluster.XactLock(txApp.NonconcurrentDB(), "iam:system_tables"); err != nil {
			return err
		}
		return cluster.XactLock(txApp.NonconcurrentDB(), "iam:system_tables")
	})
	if err != nil {
		t.Fatalf("reentrant XactLock failed: %v", err)
	}
}
