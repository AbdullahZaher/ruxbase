package core

import "testing"

func TestM07A03_SystemTablesMemoizationFastPathAndReset(t *testing.T) {
	app := NewBaseApp(BaseAppConfig{DatabaseURL: "postgres://unused-unit-test"})
	if app.systemTablesOnce == nil {
		t.Fatal("expected NewBaseApp to initialize systemTablesOnce")
	}

	// Mark flags ready -> Ensure* MUST return nil immediately without touching nil DB pools.
	app.systemTablesOnce.iamReady.Store(true)
	app.systemTablesOnce.rbacReady.Store(true)
	app.systemTablesOnce.svcReady.Store(true)

	if err := app.EnsureIAMSystemTables(); err != nil {
		t.Fatalf("expected memoized EnsureIAMSystemTables fast path to succeed, got: %v", err)
	}
	if err := app.EnsureRBACSystemTables(); err != nil {
		t.Fatalf("expected memoized EnsureRBACSystemTables fast path to succeed, got: %v", err)
	}
	if err := app.EnsureServiceAccountsSystemTable(); err != nil {
		t.Fatalf("expected memoized EnsureServiceAccountsSystemTable fast path to succeed, got: %v", err)
	}

	// Reset MUST clear all three flags so subsequent bootstrap cycles re-verify DDL cleanly.
	app.systemTablesOnce.reset()
	if app.systemTablesOnce.iamReady.Load() || app.systemTablesOnce.rbacReady.Load() || app.systemTablesOnce.svcReady.Load() {
		t.Fatal("expected systemTablesOnce.reset() to clear all readiness flags")
	}
}
