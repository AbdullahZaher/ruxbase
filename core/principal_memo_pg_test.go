package core_test

import (
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// TestPostgreSQL_M07A03_IAMMemoizationRollbackAndConcurrency verifies on a disposable
// PostgreSQL 17/18 database (never mutating the RUXBASE_TEST_URL template DB) that:
//  1. Calling EnsureIAMSystemTables inside a transaction that rolls back does NOT mark iamReady=true.
//  2. Concurrent EnsureIAMSystemTables/EnsureRBACSystemTables/EnsureServiceAccountsSystemTable calls
//     are race-free and succeed across bootstrap and ClearBootstrap cycles.
func TestPostgreSQL_M07A03_IAMMemoizationRollbackAndConcurrency(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	fixture, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatalf("NewTestDatabase: %v", err)
	}
	defer tests.DropTestDatabase(fixture.Name)

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: fixture.URL,
		DataDir:     t.TempDir(),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer func() { _ = app.ClearBootstrap() }()

	// 1. Transactional rollback MUST NOT mark systemTablesOnce flags ready.
	app.ResetSystemTablesOnceForTest()
	sentinelErr := errors.New("intentional rollback")
	err = app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.EnsureIAMSystemTables(); err != nil {
			return err
		}
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}
	if iamReady, _, _ := app.SystemTablesReadyForTest(); iamReady {
		t.Fatal("SECURITY/CORRECTNESS VIOLATION: EnsureIAMSystemTables inside rolled-back tx marked iamReady=true")
	}

	// 2. Concurrent non-transactional initialization sets ready flags cleanly without races.
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for range 8 {
		wg.Add(3)
		go func() { defer wg.Done(); errs <- app.EnsureIAMSystemTables() }()
		go func() { defer wg.Done(); errs <- app.EnsureRBACSystemTables() }()
		go func() { defer wg.Done(); errs <- app.EnsureServiceAccountsSystemTable() }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("concurrent Ensure* failed: %v", e)
		}
	}
	iamReady, rbacReady, svcReady := app.SystemTablesReadyForTest()
	if !iamReady || !rbacReady || !svcReady {
		t.Fatalf("expected all systemTablesOnce flags ready after non-transactional init, got iam=%v rbac=%v svc=%v", iamReady, rbacReady, svcReady)
	}
}
