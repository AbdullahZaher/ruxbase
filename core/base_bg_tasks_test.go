package core_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
)

func TestBaseAppWaitBackgroundTasks(t *testing.T) {
	t.Parallel()

	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy",
	})
	wg := app.BackgroundWaitGroup()
	if wg == nil {
		t.Fatal("expected non-nil BackgroundWaitGroup")
	}

	var completed atomic.Bool
	routine.FireAndForget(func() {
		time.Sleep(25 * time.Millisecond)
		completed.Store(true)
	}, wg)

	app.WaitBackgroundTasks()
	if !completed.Load() {
		t.Fatal("WaitBackgroundTasks returned before tracked FireAndForget task completed")
	}
}
