package core_test

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestBaseAppBackgroundTaskAdmissionAndDrain(t *testing.T) {
	t.Parallel()

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy",
	})

	started := make(chan struct{})
	release := make(chan struct{})
	var completed atomic.Bool

	if !app.RunBackgroundTask(func(ctx context.Context) {
		close(started)
		<-release
		completed.Store(true)
	}) {
		t.Fatal("expected initial RunBackgroundTask admission to succeed")
	}

	<-started

	var drainWg sync.WaitGroup
	drainWg.Add(1)
	go func() {
		defer drainWg.Done()
		app.WaitBackgroundTasks()
	}()

	// Wait until WaitBackgroundTasks has closed admission.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !app.RunBackgroundTask(func(context.Context) {}) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if app.RunBackgroundTask(func(context.Context) {}) {
		t.Fatal("expected RunBackgroundTask to be rejected once WaitBackgroundTasks began")
	}

	// Drain must still be waiting on the in-flight admitted task.
	if completed.Load() {
		t.Fatal("task completed prematurely")
	}
	close(release)
	drainWg.Wait()

	if !completed.Load() {
		t.Fatal("WaitBackgroundTasks returned before admitted task completed")
	}
}

func TestBaseAppBackgroundTaskConcurrentAdmissionRace(t *testing.T) {
	t.Parallel()

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy",
	})

	var admitted atomic.Int32
	var completed atomic.Int32

	var callers sync.WaitGroup
	for range 24 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			for range 10 {
				if app.RunBackgroundTask(func(ctx context.Context) {
					admitted.Add(1)
					time.Sleep(time.Millisecond)
					completed.Add(1)
				}) {
					// admitted
				}
			}
		}()
	}

	time.Sleep(2 * time.Millisecond)
	app.WaitBackgroundTasks()
	callers.Wait()

	if gotAdmitted, gotCompleted := admitted.Load(), completed.Load(); gotAdmitted != gotCompleted {
		t.Fatalf("admitted=%d != completed=%d after WaitBackgroundTasks", gotAdmitted, gotCompleted)
	}
	if app.RunBackgroundTask(func(context.Context) {}) {
		t.Fatal("expected admission to remain closed after WaitBackgroundTasks")
	}
}

func TestPostgreSQL_BaseApp_BackgroundTasksClearBootstrapAndRebootstrap(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	var completed1 atomic.Bool
	if !app.RunBackgroundTask(func(ctx context.Context) {
		// Verify DB is still open while WaitBackgroundTasks drains in ClearBootstrap.
		if app.DB() == nil {
			t.Error("expected non-nil DB during ClearBootstrap drain")
		}
		time.Sleep(20 * time.Millisecond)
		completed1.Store(true)
	}) {
		t.Fatal("expected admission on bootstrapped app")
	}

	if err := app.ClearBootstrap(); err != nil {
		t.Fatalf("ClearBootstrap failed: %v", err)
	}
	if !completed1.Load() {
		t.Fatal("ClearBootstrap returned before admitted background task finished")
	}
	if app.RunBackgroundTask(func(context.Context) {}) {
		t.Fatal("expected RunBackgroundTask to be rejected after ClearBootstrap")
	}

	// Repeated Bootstrap must reopen background task admission.
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("re-Bootstrap failed: %v", err)
	}
	var completed2 atomic.Bool
	if !app.RunBackgroundTask(func(ctx context.Context) {
		completed2.Store(true)
	}) {
		t.Fatal("expected RunBackgroundTask to succeed after re-Bootstrap")
	}
	app.WaitBackgroundTasks()
	if !completed2.Load() {
		t.Fatal("expected second task to complete before WaitBackgroundTasks returned")
	}
}
