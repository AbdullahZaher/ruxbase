package core_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/logger"
)

func enableLogPersistence(t *testing.T, app core.App) {
	t.Helper()

	settings, err := app.Settings().Clone()
	if err != nil {
		t.Fatal(err)
	}
	settings.Logs.MaxDays = 1
	if err := app.Save(settings); err != nil {
		t.Fatal(err)
	}
}

func countLogs(t *testing.T, app core.App) int {
	t.Helper()

	var total int
	if err := app.AuxModelQuery(&core.Log{}).Select("COUNT(*)").Row(&total); err != nil {
		t.Fatal(err)
	}
	return total
}

func TestLoggerBatchSemanticEquivalenceAndBoundaries(t *testing.T) {
	boundaries := []int{1, 199, 200, 201, 405}

	for _, total := range boundaries {
		t.Run(fmt.Sprintf("count_%d", total), func(t *testing.T) {
			app, _ := tests.NewTestApp()
			defer app.Cleanup()
			enableLogPersistence(t, app)

			var afterSuccessCount atomic.Int64
			var seenIDs sync.Map
			app.OnModelAfterCreateSuccess().BindFunc(func(e *core.ModelEvent) error {
				if logModel, ok := e.Model.(*core.Log); ok {
					afterSuccessCount.Add(1)
					if logModel.Id == "" {
						t.Errorf("expected non-empty log ID in OnModelAfterCreateSuccess")
					}
					if logModel.IsNew() {
						t.Errorf("expected log model to be marked not new in OnModelAfterCreateSuccess")
					}
					seenIDs.Store(logModel.Id, struct{}{})
				}
				return e.Next()
			})

			for i := 0; i < total; i++ {
				app.Logger().Error("boundary-msg", "seq", i)
			}

			// Flush via ClearBootstrap and re-bootstrap to query persisted logs.
			if err := app.ClearBootstrap(); err != nil {
				t.Fatalf("ClearBootstrap failed: %v", err)
			}
			if err := app.Bootstrap(); err != nil {
				t.Fatalf("re-Bootstrap failed: %v", err)
			}

			got := countLogs(t, app)
			if got != total {
				t.Fatalf("expected %d persisted logs, got %d", total, got)
			}
			if afterSuccessCount.Load() != int64(total) {
				t.Fatalf("expected %d OnModelAfterCreateSuccess calls, got %d", total, afterSuccessCount.Load())
			}
		})
	}
}

func TestLoggerBatchFailingHooksFallbackAndPartialFailure(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()
	enableLogPersistence(t, app)

	// Register a validation hook that rejects even-indexed logs; this must force
	// the per-row AuxSave path so valid odd-indexed logs still persist.
	var validateCalls atomic.Int64
	app.OnModelValidate().BindFunc(func(e *core.ModelEvent) error {
		if logModel, ok := e.Model.(*core.Log); ok {
			validateCalls.Add(1)
			if logModel.Message == "reject-me" {
				return errors.New("rejected by validate hook")
			}
		}
		return e.Next()
	})

	var afterErrCalls atomic.Int64
	app.OnModelAfterCreateError().BindFunc(func(e *core.ModelErrorEvent) error {
		if _, ok := e.Model.(*core.Log); ok {
			afterErrCalls.Add(1)
			if !e.Model.IsNew() {
				t.Errorf("expected failed log model to be reset to IsNew()=true")
			}
		}
		return e.Next()
	})

	app.Logger().Error("reject-me")
	app.Logger().Error("keep-me-1")
	app.Logger().Error("reject-me")
	app.Logger().Error("keep-me-2")

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	if got := countLogs(t, app); got != 2 {
		t.Fatalf("expected 2 valid logs persisted via AuxSave fallback, got %d", got)
	}
	if validateCalls.Load() != 4 {
		t.Fatalf("expected 4 OnModelValidate calls, got %d", validateCalls.Load())
	}
	if afterErrCalls.Load() != 2 {
		t.Fatalf("expected 2 OnModelAfterCreateError calls, got %d", afterErrCalls.Load())
	}
}

func TestLoggerBatchRollbackTriggersAfterCreateError(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()
	app.UnbindModelEventCallHooks()
	enableLogPersistence(t, app)

	// Inject a non-marshalable value in Data so Log.DBExport fails inside writeLogsBatch,
	// forcing AuxRunInTransaction to roll back and invoke OnModelAfterCreateError.
	var afterErrCount atomic.Int64
	var afterSuccessCount atomic.Int64
	app.OnModelAfterCreateError().BindFunc(func(e *core.ModelErrorEvent) error {
		if logModel, ok := e.Model.(*core.Log); ok {
			afterErrCount.Add(1)
			if !logModel.IsNew() {
				t.Errorf("expected rolled-back log model to be reset to IsNew()=true")
			}
		}
		return e.Next()
	})
	app.OnModelAfterCreateSuccess().BindFunc(func(e *core.ModelEvent) error {
		if _, ok := e.Model.(*core.Log); ok {
			afterSuccessCount.Add(1)
		}
		return e.Next()
	})

	app.Logger().Error("good-log-in-failing-batch")
	app.Logger().Error("bad-log-in-failing-batch", "bad", make(chan int))

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	if got := countLogs(t, app); got != 0 {
		t.Fatalf("expected 0 persisted logs after batch rollback, got %d", got)
	}
	if afterSuccessCount.Load() != 0 {
		t.Fatalf("expected 0 OnModelAfterCreateSuccess calls on rollback, got %d", afterSuccessCount.Load())
	}
	if afterErrCount.Load() != 2 {
		t.Fatalf("expected 2 OnModelAfterCreateError calls on rollback, got %d", afterErrCount.Load())
	}
}

func TestLoggerBatchFastPathHookApplicabilityAndCollision(t *testing.T) {
	t.Run("colliding_system_hook_id_is_not_bypassed", func(t *testing.T) {
		app, _ := tests.NewTestApp()
		defer app.Cleanup()
		app.UnbindModelEventCallHooks()
		enableLogPersistence(t, app)

		var calls atomic.Int64
		app.OnModelValidate().Bind(&hook.Handler[*core.ModelEvent]{
			Id: "__pbCollectionSystemHook__",
			Func: func(e *core.ModelEvent) error {
				if logModel, ok := e.Model.(*core.Log); ok {
					calls.Add(1)
					if logModel.Message == "reject-colliding" {
						return errors.New("rejected by colliding id hook")
					}
				}
				return e.Next()
			},
		})

		app.Logger().Error("reject-colliding")
		app.Logger().Error("keep-colliding")
		if err := app.ClearBootstrap(); err != nil {
			t.Fatal(err)
		}
		if err := app.Bootstrap(); err != nil {
			t.Fatal(err)
		}

		if calls.Load() != 2 {
			t.Fatalf("expected 2 OnModelValidate calls for colliding hook ID, got %d", calls.Load())
		}
		if got := countLogs(t, app); got != 1 {
			t.Fatalf("expected 1 valid log persisted via fallback, got %d", got)
		}
	})

	t.Run("inapplicable_tagged_hook_preserves_atomic_fast_batch", func(t *testing.T) {
		app, _ := tests.NewTestApp()
		defer app.Cleanup()
		app.UnbindModelEventCallHooks()
		enableLogPersistence(t, app)

		var postsCalls atomic.Int64
		app.OnModelValidate("posts").BindFunc(func(e *core.ModelEvent) error {
			postsCalls.Add(1)
			return errors.New("should not apply to _logs")
		})

		app.Logger().Error("good-log")
		app.Logger().Error("bad-log", "bad", make(chan int))
		if err := app.ClearBootstrap(); err != nil {
			t.Fatal(err)
		}
		if err := app.Bootstrap(); err != nil {
			t.Fatal(err)
		}

		if postsCalls.Load() != 0 {
			t.Fatalf("expected 0 calls to 'posts' tagged hook, got %d", postsCalls.Load())
		}
		if got := countLogs(t, app); got != 0 {
			t.Fatalf("expected 0 persisted logs after atomic fast-batch rollback, got %d", got)
		}
	})

	t.Run("applicable_logs_tagged_hook_uses_fallback", func(t *testing.T) {
		app, _ := tests.NewTestApp()
		defer app.Cleanup()
		app.UnbindModelEventCallHooks()
		enableLogPersistence(t, app)

		var logsCalls atomic.Int64
		app.OnModelValidate("_logs").BindFunc(func(e *core.ModelEvent) error {
			logsCalls.Add(1)
			if l, ok := e.Model.(*core.Log); ok && l.Message == "reject-log" {
				return errors.New("rejected _logs")
			}
			return e.Next()
		})

		app.Logger().Error("reject-log")
		app.Logger().Error("keep-log")
		if err := app.ClearBootstrap(); err != nil {
			t.Fatal(err)
		}
		if err := app.Bootstrap(); err != nil {
			t.Fatal(err)
		}

		if logsCalls.Load() != 2 {
			t.Fatalf("expected 2 calls to '_logs' tagged hook, got %d", logsCalls.Load())
		}
		if got := countLogs(t, app); got != 1 {
			t.Fatalf("expected 1 persisted log via fallback, got %d", got)
		}
	})

	t.Run("testapp_event_observers_preserved", func(t *testing.T) {
		app, _ := tests.NewTestApp()
		defer app.Cleanup()
		enableLogPersistence(t, app)
		app.ResetEventCalls()

		app.Logger().Error("observed-log")
		if err := app.ClearBootstrap(); err != nil {
			t.Fatal(err)
		}
		if err := app.Bootstrap(); err != nil {
			t.Fatal(err)
		}
		if app.EventCalls["OnModelCreate"] == 0 || app.EventCalls["OnModelValidate"] == 0 {
			t.Fatalf("expected TestApp EventCalls to be recorded when observers remain bound, got %v", app.EventCalls)
		}
	})
}

func TestLoggerBatchRollbackConcurrent(t *testing.T) {
	const workers = 4
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var ready sync.WaitGroup
	ready.Add(workers)
	start := make(chan struct{})
	var active atomic.Int64
	var maxActive atomic.Int64

	go func() {
		ready.Wait()
		close(start)
	}()

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(workerID int) {
			defer wg.Done()
			var readyOnce sync.Once
			markReady := func() { readyOnce.Do(ready.Done) }
			defer markReady()

			app, err := tests.NewTestApp()
			if err != nil {
				t.Errorf("worker %d NewTestApp: %v", workerID, err)
				cancel()
				return
			}
			defer app.Cleanup()
			app.UnbindModelEventCallHooks()
			enableLogPersistence(t, app)

			var afterErrCount atomic.Int64
			var afterSuccessCount atomic.Int64
			app.OnModelAfterCreateError().BindFunc(func(e *core.ModelErrorEvent) error {
				if _, ok := e.Model.(*core.Log); ok {
					afterErrCount.Add(1)
				}
				return e.Next()
			})
			app.OnModelAfterCreateSuccess().BindFunc(func(e *core.ModelEvent) error {
				if _, ok := e.Model.(*core.Log); ok {
					afterSuccessCount.Add(1)
				}
				return e.Next()
			})

			markReady()
			select {
			case <-start:
			case <-ctx.Done():
				t.Errorf("worker %d barrier cancelled/timed out: %v", workerID, ctx.Err())
				return
			}

			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer active.Add(-1)

			app.Logger().Error("concurrent-good-log", "worker", workerID)
			app.Logger().Error("concurrent-bad-log", "worker", workerID, "bad", make(chan int))

			if err := app.ClearBootstrap(); err != nil {
				t.Errorf("worker %d ClearBootstrap: %v", workerID, err)
				return
			}
			if err := app.Bootstrap(); err != nil {
				t.Errorf("worker %d Bootstrap: %v", workerID, err)
				return
			}

			if got := countLogs(t, app); got != 0 {
				t.Errorf("worker %d expected 0 persisted logs, got %d", workerID, got)
			}
			if afterSuccessCount.Load() != 0 {
				t.Errorf("worker %d expected 0 OnModelAfterCreateSuccess, got %d", workerID, afterSuccessCount.Load())
			}
			if afterErrCount.Load() != 2 {
				t.Errorf("worker %d expected 2 OnModelAfterCreateError, got %d", workerID, afterErrCount.Load())
			}
		}(w)
	}
	wg.Wait()

	if maxActive.Load() < 2 {
		t.Fatalf("expected actual concurrent worker overlap >= 2, got %d", maxActive.Load())
	}
	t.Logf("T02_CONC_OVERLAP max_concurrent=%d", maxActive.Load())
}

func TestLoggerConcurrentHookRegistrationAndLogging(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer app.ResetBootstrapState()
	enableLogPersistence(t, app)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			id := app.OnModelValidate("other_collection").BindFunc(func(e *core.ModelEvent) error { return e.Next() })
			app.OnModelValidate("other_collection").Unbind(id)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			app.Logger().Error("concurrent-hook-reg-log", "i", i)
		}
	}()
	wg.Wait()

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if got := countLogs(t, app); got != 50 {
		t.Fatalf("expected 50 persisted logs, got %d", got)
	}
}

func TestLoggerConcurrentApplicableLogsHookRegistration(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer app.ResetBootstrapState()
	enableLogPersistence(t, app)

	var afterSuccessCount atomic.Int64
	app.OnModelAfterCreateSuccess("_logs").BindFunc(func(e *core.ModelEvent) error {
		afterSuccessCount.Add(1)
		return e.Next()
	})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			idVal := app.OnModelValidate("_logs").BindFunc(func(e *core.ModelEvent) error { return e.Next() })
			idCreate := app.OnModelCreate().BindFunc(func(e *core.ModelEvent) error { return e.Next() })
			app.OnModelValidate("_logs").Unbind(idVal)
			app.OnModelCreate().Unbind(idCreate)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 220; i++ {
			app.Logger().Error("concurrent-applicable-logs-hook", "i", i)
		}
	}()
	wg.Wait()

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if got := countLogs(t, app); got != 220 {
		t.Fatalf("expected 220 persisted logs, got %d", got)
	}
	if afterSuccessCount.Load() != 220 {
		t.Fatalf("expected 220 OnModelAfterCreateSuccess calls, got %d", afterSuccessCount.Load())
	}
}

func TestLoggerBatchDeterministicHookContract(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer app.ResetBootstrapState()
	enableLogPersistence(t, app)

	var validateCalls atomic.Int64
	var createCalls atomic.Int64
	var createExecuteCalls atomic.Int64
	var afterSuccessCount atomic.Int64
	var afterErrCount atomic.Int64

	app.OnModelAfterCreateSuccess("_logs").BindFunc(func(e *core.ModelEvent) error {
		afterSuccessCount.Add(1)
		return e.Next()
	})
	app.OnModelAfterCreateError("_logs").BindFunc(func(e *core.ModelErrorEvent) error {
		afterErrCount.Add(1)
		return e.Next()
	})

	// Phase 1: Batch 1 admitted before custom _logs hooks are registered -> fast-batch path.
	app.Logger().Error("batch1-before-hook")
	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if got := countLogs(t, app); got != 1 {
		t.Fatalf("expected 1 persisted log from batch 1, got %d", got)
	}
	if afterSuccessCount.Load() != 1 {
		t.Fatalf("expected 1 OnModelAfterCreateSuccess from batch 1, got %d", afterSuccessCount.Load())
	}

	// Phase 2: Register applicable _logs validation + create hooks (happens-before Batch 2 admission).
	app.OnModelValidate("_logs").BindFunc(func(e *core.ModelEvent) error {
		validateCalls.Add(1)
		if l, ok := e.Model.(*core.Log); ok && l.Message == "reject-me" {
			return errors.New("rejected by _logs validate hook")
		}
		return e.Next()
	})
	app.OnModelCreate("_logs").BindFunc(func(e *core.ModelEvent) error {
		createCalls.Add(1)
		return e.Next()
	})
	app.OnModelCreateExecute("_logs").BindFunc(func(e *core.ModelEvent) error {
		createExecuteCalls.Add(1)
		return e.Next()
	})

	app.Logger().Error("keep-1")
	app.Logger().Error("reject-me")
	app.Logger().Error("keep-2")
	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	if got := countLogs(t, app); got != 3 {
		t.Fatalf("expected 3 total persisted logs (1 + 2), got %d", got)
	}
	if validateCalls.Load() != 3 {
		t.Fatalf("expected 3 OnModelValidate('_logs') calls on batch 2, got %d", validateCalls.Load())
	}
	if createCalls.Load() != 3 {
		t.Fatalf("expected 3 OnModelCreate('_logs') calls on batch 2 (before validation), got %d", createCalls.Load())
	}
	if createExecuteCalls.Load() != 2 {
		t.Fatalf("expected 2 OnModelCreateExecute('_logs') calls on batch 2 (after validation), got %d", createExecuteCalls.Load())
	}
	if afterSuccessCount.Load() != 3 {
		t.Fatalf("expected 3 total OnModelAfterCreateSuccess calls, got %d", afterSuccessCount.Load())
	}
	if afterErrCount.Load() != 1 {
		t.Fatalf("expected 1 OnModelAfterCreateError call for rejected log, got %d", afterErrCount.Load())
	}

	var persisted []string
	if err := app.AuxModelQuery(&core.Log{}).Select("message").OrderBy("created ASC", "id ASC").Column(&persisted); err != nil {
		t.Fatal(err)
	}
	for _, msg := range persisted {
		if msg == "reject-me" {
			t.Fatalf("rejected log 'reject-me' must not be persisted")
		}
	}
	if len(persisted) != 3 {
		t.Fatalf("expected 3 persisted messages, got %v", persisted)
	}
}

func TestLoggerBatchFastPathAtomicRollbackOnBootstrappedBaseApp(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: t.TempDir(),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap failed: %v", err)
	}
	defer app.ResetBootstrapState()
	enableLogPersistence(t, app)

	var afterErrCount atomic.Int64
	var afterSuccessCount atomic.Int64
	app.OnModelAfterCreateError().BindFunc(func(e *core.ModelErrorEvent) error {
		if _, ok := e.Model.(*core.Log); ok {
			afterErrCount.Add(1)
		}
		return e.Next()
	})
	app.OnModelAfterCreateSuccess().BindFunc(func(e *core.ModelEvent) error {
		if _, ok := e.Model.(*core.Log); ok {
			afterSuccessCount.Add(1)
		}
		return e.Next()
	})

	app.Logger().Error("good-log-on-baseapp")
	app.Logger().Error("bad-log-on-baseapp", "bad", make(chan int))

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	if got := countLogs(t, app); got != 0 {
		t.Fatalf("expected 0 persisted logs after fast-batch rollback on BaseApp, got %d", got)
	}
	if afterSuccessCount.Load() != 0 {
		t.Fatalf("expected 0 OnModelAfterCreateSuccess calls on rollback, got %d", afterSuccessCount.Load())
	}
	if afterErrCount.Load() != 2 {
		t.Fatalf("expected 2 OnModelAfterCreateError calls on rollback, got %d", afterErrCount.Load())
	}
}

func TestLoggerConcurrentShutdownAndRepeatedBootstrap(t *testing.T) {
	dataDir := t.TempDir()
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: dataDir,
	})
	app.OnBootstrap().Bind(&hook.Handler[*core.BootstrapEvent]{
		Func: func(e *core.BootstrapEvent) error {
			return e.Next()
		},
	})

	for cycle := 0; cycle < 3; cycle++ {
		if err := app.Bootstrap(); err != nil {
			t.Fatalf("cycle %d Bootstrap failed: %v", cycle, err)
		}
		enableLogPersistence(t, app)

		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 60; i++ {
					app.Logger().Error("concurrent-shutdown-log", "cycle", cycle, "worker", worker, "iter", i)
				}
			}(w)
		}

		// Concurrently trigger ClearBootstrap while goroutines are logging past BatchSize (200).
		if err := app.ClearBootstrap(); err != nil {
			t.Fatalf("cycle %d ClearBootstrap failed: %v", cycle, err)
		}
		// Calling ClearBootstrap a second time must be a safe no-op.
		if err := app.ClearBootstrap(); err != nil {
			t.Fatalf("cycle %d second ClearBootstrap failed: %v", cycle, err)
		}

		wg.Wait()
	}

	_ = logger.BlockKey
}
