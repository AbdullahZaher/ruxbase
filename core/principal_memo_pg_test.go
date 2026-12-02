package core

import (
	"errors"
	"os"
	"sync"
	"testing"
)

// TestPostgreSQL_M07A03_IAMMemoizationRollbackAndConcurrency verifies on real PostgreSQL 17/18 that:
//  1. Calling EnsureIAMSystemTables inside a transaction that rolls back does NOT mark iamReady=true.
//  2. Concurrent EnsureIAMSystemTables/EnsureRBACSystemTables/EnsureServiceAccountsSystemTable calls
//     are race-free and succeed across bootstrap and ClearBootstrap cycles.
func TestPostgreSQL_M07A03_IAMMemoizationRollbackAndConcurrency(t *testing.T) {
	if os.Getenv("RUXBASE_TEST_URL") == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app := NewBaseApp(BaseAppConfig{
		DatabaseURL: os.Getenv("RUXBASE_TEST_URL"),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer func() { _ = app.ClearBootstrap() }()

	// 1. Transactional rollback MUST NOT mark systemTablesOnce flags ready.
	app.systemTablesOnce.reset()
	sentinelErr := errors.New("intentional rollback")
	err := app.RunInTransaction(func(txApp App) error {
		if err := txApp.EnsureIAMSystemTables(); err != nil {
			return err
		}
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}
	if app.systemTablesOnce.iamReady.Load() {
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
	if !app.systemTablesOnce.iamReady.Load() || !app.systemTablesOnce.rbacReady.Load() || !app.systemTablesOnce.svcReady.Load() {
		t.Fatal("expected all systemTablesOnce flags ready after non-transactional init")
	}
}
