package core_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// cacheGate pauses one collections cache load.
type cacheGate struct {
	armed            atomic.Bool
	entered, release chan struct{}
}

func newCacheGate(app core.App) *cacheGate {
	g := &cacheGate{entered: make(chan struct{}), release: make(chan struct{})}
	db := app.ConcurrentDB().(*dbx.DB)
	prev := db.QueryLogFunc
	db.QueryLogFunc = func(ctx context.Context, d time.Duration, q string, r *sql.Rows, err error) {
		if prev != nil {
			prev(ctx, d, q, r, err)
		}
		if strings.Contains(q, "_collections") && strings.Contains(q, `"created" ASC`) && g.armed.CompareAndSwap(true, false) {
			close(g.entered)
			<-g.release
		}
	}
	return g
}

func cacheTestApp(t *testing.T) (*tests.TestApp, *core.Collection) {
	t.Helper()
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	col := core.NewBaseCollection("cache_subject")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	return app, col
}

func saveListRule(t *testing.T, app core.App, id string, rule *string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(id)
	if err != nil {
		t.Fatal(err)
	}
	col.ListRule = rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
}

func cachedIsPublic(t *testing.T, app core.App, id string) bool {
	t.Helper()
	col, err := app.FindCachedCollectionByNameOrId(id)
	if err != nil {
		t.Fatal(err)
	}
	return col.ListRule != nil
}

func TestCollectionsCacheLoadOrder(t *testing.T) {
	for name, becomesPublic := range map[string]bool{"to_superusers": false, "to_public": true} {
		t.Run(name, func(t *testing.T) {
			app, col := cacheTestApp(t)
			before, after := types.Pointer(""), (*string)(nil)
			if becomesPublic {
				before, after = after, before
			}
			saveListRule(t, app, col.Id, before)

			gate := newCacheGate(app)
			gate.armed.Store(true)
			done := make(chan error, 1)
			go func() { done <- app.ReloadCachedCollections() }()
			<-gate.entered

			saveListRule(t, app, col.Id, after)
			close(gate.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			if got := cachedIsPublic(t, app, col.Id); got != becomesPublic {
				t.Fatalf("cached public=%t, want %t", got, becomesPublic)
			}
		})
	}
}

func TestCollectionsCacheTransactionVisibility(t *testing.T) {
	rollback := errors.New("rollback")

	for name, result := range map[string]error{"commit": nil, "rollback": rollback} {
		t.Run(name, func(t *testing.T) {
			app, col := cacheTestApp(t)

			err := app.RunInTransaction(func(tx core.App) error {
				saveListRule(t, tx, col.Id, types.Pointer(""))
				created := core.NewBaseCollection("cache_created_in_tx")
				if err := tx.Save(created); err != nil {
					return err
				}

				if !cachedIsPublic(t, tx, col.Id) {
					t.Error("the transaction doesn't see its own rule change")
				}
				if _, err := tx.FindCachedCollectionByNameOrId(created.Name); err != nil {
					t.Errorf("the transaction doesn't see its own new collection: %v", err)
				}
				if cachedIsPublic(t, app, col.Id) {
					t.Error("an uncommitted rule is visible outside the transaction")
				}
				if _, err := app.FindCachedCollectionByNameOrId(created.Name); err == nil {
					t.Error("an uncommitted collection is visible outside the transaction")
				}
				return result
			})
			if !errors.Is(err, result) {
				t.Fatal(err)
			}

			if got := cachedIsPublic(t, app, col.Id); got != (result == nil) {
				t.Fatalf("after the transaction: cached public=%t", got)
			}
		})
	}
}

func TestCollectionsCacheSavepointRollback(t *testing.T) {
	app, col := cacheTestApp(t)

	err := app.RunInTransaction(func(tx core.App) error {
		_ = tx.RunInTransaction(func(nested core.App) error {
			saveListRule(t, nested, col.Id, types.Pointer(""))
			return errors.New("rollback")
		})
		if cachedIsPublic(t, tx, col.Id) {
			t.Error("a rolled back savepoint rule is still visible in the transaction")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if cachedIsPublic(t, app, col.Id) {
		t.Fatal("a rolled back savepoint rule is visible")
	}
}

func TestCollectionsCacheIsFreshInTransactionSuccessHooks(t *testing.T) {
	app, col := cacheTestApp(t)

	var seenPublic atomic.Bool
	app.OnCollectionAfterUpdateSuccess(col.Name).BindFunc(func(e *core.CollectionEvent) error {
		cached, err := e.App.FindCachedCollectionByNameOrId(col.Id)
		if err != nil {
			return err
		}
		seenPublic.Store(cached.ListRule != nil)
		return e.Next()
	})

	err := app.RunInTransaction(func(tx core.App) error {
		saveListRule(t, tx, col.Id, types.Pointer(""))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !seenPublic.Load() {
		t.Fatal("the after success hook saw the old cached rules")
	}
}

func TestCollectionsCacheFailedLoadFallsBackToDatabase(t *testing.T) {
	app, col := cacheTestApp(t)
	saveListRule(t, app, col.Id, types.Pointer(""))

	broken := core.NewBaseCollection("cache_unreadable")
	if err := app.Save(broken); err != nil {
		t.Fatal(err)
	}
	for query, params := range map[string]dbx.Params{
		`UPDATE {{_collections}} SET [[fields]]='{}' WHERE [[id]]={:id}`:   {"id": broken.Id},
		`UPDATE {{_collections}} SET [[listRule]]=NULL WHERE [[id]]={:id}`: {"id": col.Id},
	} {
		if _, err := app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	if err := app.ReloadCachedCollections(); err == nil {
		t.Fatal("expected the reload to fail")
	}
	if cachedIsPublic(t, app, col.Id) {
		t.Fatal("the rule doesn't match the database after a failed load")
	}
	if !core.HasTenantScopedCollections(app) {
		t.Fatal("an unreadable collections list must not disable the tenant restrictions")
	}
}

func TestCollectionsCacheReloadFromTransactionCompletion(t *testing.T) {
	app, col := cacheTestApp(t)

	done := make(chan error, 1)
	go func() {
		done <- app.RunInTransaction(func(tx core.App) error {
			saveListRule(t, tx, col.Id, types.Pointer(""))
			tx.TxInfo().OnComplete(func(error) error {
				return tx.ReloadCachedCollections()
			})
			return nil
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a reload from a transaction completion callback must not block")
	}
	if !cachedIsPublic(t, app, col.Id) {
		t.Fatal("the committed rule is missing from the cache")
	}
}

func TestCollectionsCacheNestedMainAndAuxTransactions(t *testing.T) {
	orders := map[string]func(app core.App, fn func(tx core.App) error) error{
		"aux_inside_main": func(app core.App, fn func(core.App) error) error {
			return app.RunInTransaction(func(tx core.App) error { return tx.AuxRunInTransaction(fn) })
		},
		"main_inside_aux": func(app core.App, fn func(core.App) error) error {
			return app.AuxRunInTransaction(func(aux core.App) error { return aux.RunInTransaction(fn) })
		},
		"savepoint_inside_aux_inside_main": func(app core.App, fn func(core.App) error) error {
			return app.RunInTransaction(func(tx core.App) error {
				return tx.AuxRunInTransaction(func(aux core.App) error { return aux.RunInTransaction(fn) })
			})
		},
	}
	for order, run := range orders {
		for name, becomesPublic := range map[string]bool{"to_superusers": false, "to_public": true} {
			t.Run(order+"/"+name, func(t *testing.T) {
				app, col := cacheTestApp(t)
				before, after := types.Pointer(""), (*string)(nil)
				if becomesPublic {
					before, after = after, before
				}
				saveListRule(t, app, col.Id, before)

				err := run(app, func(tx core.App) error {
					saveListRule(t, tx, col.Id, after)
					if cachedIsPublic(t, app, col.Id) == becomesPublic {
						t.Error("an uncommitted rule is visible outside the transaction")
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := cachedIsPublic(t, app, col.Id); got != becomesPublic {
					t.Fatalf("after commit: cached public=%t, want %t", got, becomesPublic)
				}
			})
		}
	}
}

// recordThenRuleChange saves a record and then changes the rule in one transaction.
func recordThenRuleChange(t *testing.T, app core.App, col *core.Collection, target string) error {
	t.Helper()
	return app.RunInTransaction(func(tx core.App) error {
		if err := tx.Save(core.NewRecord(col)); err != nil {
			return err
		}
		saveListRule(t, tx, target, nil)
		return nil
	})
}

func TestCollectionsCacheReloadsBeforeCompletionCallbacks(t *testing.T) {
	app, col := cacheTestApp(t)
	saveListRule(t, app, col.Id, types.Pointer(""))

	var seenPublic atomic.Bool
	app.OnRecordAfterCreateSuccess(col.Name).BindFunc(func(e *core.RecordEvent) error {
		seenPublic.Store(cachedIsPublic(t, e.App, col.Id))
		return e.Next()
	})

	if err := recordThenRuleChange(t, app, col, col.Id); err != nil {
		t.Fatal(err)
	}
	if seenPublic.Load() {
		t.Fatal("a completion callback saw the rule from before the transaction")
	}
}

func TestCollectionsCacheReloadsWhenCompletionCallbackPanics(t *testing.T) {
	app, col := cacheTestApp(t)
	target := core.NewBaseCollection("cache_target")
	target.ListRule = types.Pointer("")
	if err := app.Save(target); err != nil {
		t.Fatal(err)
	}

	app.OnRecordAfterCreateSuccess(col.Name).BindFunc(func(*core.RecordEvent) error {
		panic("completion callback failure")
	})

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected the callback panic")
			}
		}()
		_ = recordThenRuleChange(t, app, col, target.Id)
	}()

	if cachedIsPublic(t, app, target.Id) {
		t.Fatal("the cache doesn't match the committed rule")
	}
}
