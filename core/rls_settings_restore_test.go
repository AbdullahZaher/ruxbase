package core_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type rlsSettingsQueryCounter struct {
	mu            sync.Mutex
	rlsSet        int
	rlsSnapshot   int
	guardSet      int
	guardSnapshot int
}

func (c *rlsSettingsQueryCounter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rlsSet = 0
	c.rlsSnapshot = 0
	c.guardSet = 0
	c.guardSnapshot = 0
}

func (c *rlsSettingsQueryCounter) counts() (rlsSet, rlsSnapshot, guardSet, guardSnapshot int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rlsSet, c.rlsSnapshot, c.guardSet, c.guardSnapshot
}

func instrumentRLSSettingsQueries(t *testing.T, app *tests.TestApp) (*rlsSettingsQueryCounter, func()) {
	t.Helper()

	dbs := []*dbx.DB{}
	for _, builder := range []dbx.Builder{app.ConcurrentDB(), app.NonconcurrentDB()} {
		if db, ok := builder.(*dbx.DB); ok && !slices.Contains(dbs, db) {
			dbs = append(dbs, db)
		}
	}
	if len(dbs) == 0 {
		t.Fatalf("unexpected db builders: %T / %T", app.ConcurrentDB(), app.NonconcurrentDB())
	}

	counter := &rlsSettingsQueryCounter{}
	record := func(sqlText string) {
		counter.mu.Lock()
		defer counter.mu.Unlock()
		switch {
		case strings.Contains(sqlText, "set_config('role',") && strings.Contains(sqlText, "set_config('ruxbase.token'"):
			counter.rlsSet++
		case strings.Contains(sqlText, "current_setting('role') AS role"):
			counter.rlsSnapshot++
		case strings.Contains(sqlText, "set_config('ruxbase.tenant_guard'"):
			counter.guardSet++
		case strings.Contains(sqlText, "SELECT COALESCE(current_setting('ruxbase.tenant_guard'"):
			counter.guardSnapshot++
		}
	}

	for _, db := range dbs {
		db.QueryLogFunc = func(_ context.Context, _ time.Duration, sqlText string, _ *sql.Rows, _ error) {
			record(sqlText)
		}
		db.ExecLogFunc = func(_ context.Context, _ time.Duration, sqlText string, _ sql.Result, _ error) {
			record(sqlText)
		}
	}

	return counter, func() {
		for _, db := range dbs {
			db.QueryLogFunc = nil
			db.ExecLogFunc = nil
		}
	}
}

func TestRunAsRLSRoleSettingsLifecycle(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv:    "pb_test_env",
		DataMaxOpenConns: 1,
		DataMaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	counter, stopInstrumentation := instrumentRLSSettingsQueries(t, app)
	defer stopInstrumentation()

	var originalUser string
	if err := app.DB().NewQuery("SELECT current_user").Row(&originalUser); err != nil {
		t.Fatal(err)
	}

	assertPoolClean := func(stage string) {
		t.Helper()
		var row struct {
			User   string `db:"user_name"`
			Rule   string `db:"rule"`
			Token  string `db:"token"`
			Tenant string `db:"tenant"`
			Scope  string `db:"scope"`
		}
		err := app.DB().NewQuery(`
			SELECT current_user AS user_name,
				COALESCE((current_setting('ruxbase.rule', true)), '') AS rule,
				COALESCE((current_setting('ruxbase.token', true)), '') AS token,
				COALESCE((current_setting('ruxbase.tenant_id', true)), '') AS tenant,
				COALESCE((current_setting('ruxbase.tenant_scope', true)), '') AS scope
		`).One(&row)
		if err != nil {
			t.Fatalf("%s: pool check failed: %v", stage, err)
		}
		if row.User != originalUser {
			t.Fatalf("%s: pool connection role = %q, want %q", stage, row.User, originalUser)
		}
		if row.Rule != "" || row.Token != "" || row.Tenant != "" || row.Scope != "" {
			t.Fatalf("%s: leaked transaction settings: rule=%q token=%q tenant=%q scope=%q",
				stage, row.Rule, row.Token, row.Tenant, row.Scope)
		}
	}

	assertCounts := func(stage string, wantSet, wantSnapshot int) {
		t.Helper()
		rlsSet, rlsSnapshot, _, _ := counter.counts()
		if rlsSet != wantSet || rlsSnapshot != wantSnapshot {
			t.Fatalf("%s: got %d set_config and %d snapshot queries, want %d and %d",
				stage, rlsSet, rlsSnapshot, wantSet, wantSnapshot)
		}
	}

	t.Run("top-level", func(t *testing.T) {
		counter.reset()
		err := core.RunAsRLSRole(app, nil, core.RLSRuleList, func(txApp core.App) error {
			var user, rule string
			if err := txApp.DB().NewQuery("SELECT current_user, current_setting('ruxbase.rule', true)").Row(&user, &rule); err != nil {
				return err
			}
			if user != core.RLSAPIRole || rule != core.RLSRuleList {
				return fmt.Errorf("inside call got user=%q rule=%q", user, rule)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		assertCounts("top-level", 1, 0)
		assertPoolClean("top-level")
	})

	t.Run("top-level authenticated", func(t *testing.T) {
		user, err := app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		counter.reset()
		err = core.RunAsRLSRole(app, user, core.RLSRuleView, func(txApp core.App) error {
			var currentUser, rule, token string
			if err := txApp.DB().NewQuery(`
				SELECT current_user,
					current_setting('ruxbase.rule', true),
					current_setting('ruxbase.token', true)
			`).Row(&currentUser, &rule, &token); err != nil {
				return err
			}
			if currentUser != core.RLSAPIRole || rule != core.RLSRuleView || token == "" {
				return fmt.Errorf("inside call got user=%q rule=%q tokenEmpty=%v", currentUser, rule, token == "")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		assertCounts("top-level authenticated", 1, 0)
		assertPoolClean("top-level authenticated")
	})

	t.Run("top-level error", func(t *testing.T) {
		sentinel := errors.New("boom")
		counter.reset()
		err := core.RunAsRLSRole(app, nil, core.RLSRuleList, func(txApp core.App) error {
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel error, got %v", err)
		}
		assertCounts("top-level error", 1, 0)
		assertPoolClean("top-level error")
	})

	t.Run("nested restores previous settings", func(t *testing.T) {
		err := app.RunInTransaction(func(outer core.App) error {
			if _, err := outer.DB().NewQuery("SELECT set_config('ruxbase.rule', 'outer-rule', true)").Execute(); err != nil {
				return err
			}

			counter.reset()
			err := core.RunAsRLSRole(outer, nil, core.RLSRuleList, func(inner core.App) error {
				var user, rule string
				if err := inner.DB().NewQuery("SELECT current_user, current_setting('ruxbase.rule', true)").Row(&user, &rule); err != nil {
					return err
				}
				if user != core.RLSAPIRole || rule != core.RLSRuleList {
					return fmt.Errorf("inside nested call got user=%q rule=%q", user, rule)
				}
				return nil
			})
			if err != nil {
				return err
			}
			assertCounts("nested", 2, 1)

			var user, rule string
			if err := outer.DB().NewQuery("SELECT current_user, current_setting('ruxbase.rule', true)").Row(&user, &rule); err != nil {
				return err
			}
			if user != originalUser {
				return fmt.Errorf("nested call leaked role %q, want %q", user, originalUser)
			}
			if rule != "outer-rule" {
				return fmt.Errorf("nested call rule = %q, want %q", rule, "outer-rule")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		assertPoolClean("nested")
	})
}

func TestRunWithTenantWriteGuardSettingsLifecycle(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv:    "pb_test_env",
		DataMaxOpenConns: 1,
		DataMaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	counter, stopInstrumentation := instrumentRLSSettingsQueries(t, app)
	defer stopInstrumentation()

	assertGuardClean := func(stage string) {
		t.Helper()
		var guard string
		err := app.DB().NewQuery(`SELECT COALESCE((current_setting('ruxbase.tenant_guard', true)), '')`).Row(&guard)
		if err != nil {
			t.Fatalf("%s: pool check failed: %v", stage, err)
		}
		if guard != "" {
			t.Fatalf("%s: leaked tenant guard %q", stage, guard)
		}
	}

	assertCounts := func(stage string, wantSet, wantSnapshot int) {
		t.Helper()
		_, _, guardSet, guardSnapshot := counter.counts()
		if guardSet != wantSet || guardSnapshot != wantSnapshot {
			t.Fatalf("%s: got %d set_config and %d snapshot queries, want %d and %d",
				stage, guardSet, guardSnapshot, wantSet, wantSnapshot)
		}
	}

	t.Run("top-level", func(t *testing.T) {
		counter.reset()
		err := core.RunWithTenantWriteGuard(app, "tenant_a", func(txApp core.App) error {
			var guard string
			if err := txApp.DB().NewQuery("SELECT current_setting('ruxbase.tenant_guard', true)").Row(&guard); err != nil {
				return err
			}
			if guard != "tenant_a" {
				return fmt.Errorf("inside guard call got %q", guard)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		assertCounts("top-level", 1, 0)
		assertGuardClean("top-level")
	})

	t.Run("top-level error", func(t *testing.T) {
		sentinel := errors.New("boom")
		counter.reset()
		err := core.RunWithTenantWriteGuard(app, "tenant_a", func(txApp core.App) error {
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel error, got %v", err)
		}
		assertCounts("top-level error", 1, 0)
		assertGuardClean("top-level error")
	})

	t.Run("nested restores previous guard", func(t *testing.T) {
		err := app.RunInTransaction(func(outer core.App) error {
			if _, err := outer.DB().NewQuery("SELECT set_config('ruxbase.tenant_guard', 'outer-guard', true)").Execute(); err != nil {
				return err
			}

			counter.reset()
			err := core.RunWithTenantWriteGuard(outer, "inner-guard", func(inner core.App) error {
				var guard string
				if err := inner.DB().NewQuery("SELECT current_setting('ruxbase.tenant_guard', true)").Row(&guard); err != nil {
					return err
				}
				if guard != "inner-guard" {
					return fmt.Errorf("inside nested guard call got %q", guard)
				}
				return nil
			})
			if err != nil {
				return err
			}
			assertCounts("nested", 2, 1)

			var guard string
			if err := outer.DB().NewQuery("SELECT current_setting('ruxbase.tenant_guard', true)").Row(&guard); err != nil {
				return err
			}
			if guard != "outer-guard" {
				return fmt.Errorf("nested guard call left %q, want %q", guard, "outer-guard")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		assertGuardClean("nested")
	})
}
