package core

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/tools/logger"
)

func TestBaseAppLoggerLevelDevPrint(t *testing.T) {
	testLogLevel := 4

	scenarios := []struct {
		name            string
		isDev           bool
		levels          []int
		printedLevels   []int
		persistedLevels []int
	}{
		{
			"dev mode",
			true,
			[]int{testLogLevel - 1, testLogLevel, testLogLevel + 1},
			[]int{testLogLevel - 1, testLogLevel, testLogLevel + 1},
			[]int{testLogLevel, testLogLevel + 1},
		},
		{
			"nondev mode",
			false,
			[]int{testLogLevel - 1, testLogLevel, testLogLevel + 1},
			[]int{},
			[]int{testLogLevel, testLogLevel + 1},
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			const message = "logger-level-dev-print-fixture"
			var mu sync.Mutex
			var printedLevels, persistedLevels []int

			app := NewBaseApp(BaseAppConfig{
				DataDir: t.TempDir(),
				IsDev:   s.isDev,
			})
			// ruxbase: capture only this test\'s messages; cluster resync can log concurrently.
			app.logPrinter = func(log *logger.Log) {
				if log.Message == message {
					mu.Lock()
					printedLevels = append(printedLevels, int(log.Level))
					mu.Unlock()
				}
			}
			defer app.ClearBootstrap()

			if err := app.Bootstrap(); err != nil {
				t.Fatal(err)
			}

			// ruxbase: edit a detached copy rather than mutating shared Settings or dbx log funcs after Bootstrap starts cluster resync.
			settings, err := app.Settings().Clone()
			if err != nil {
				t.Fatal(err)
			}
			settings.Logs.MinLevel = testLogLevel
			if err := app.Save(settings); err != nil {
				t.Fatal(err)
			}

			ctx := context.WithValue(context.Background(), logger.BlockKey, true)

			// track persisted logs
			app.OnModelAfterCreateSuccess("_logs").BindFunc(func(e *ModelEvent) error {
				l, ok := e.Model.(*Log)
				if ok && l.Message == message {
					mu.Lock()
					persistedLevels = append(persistedLevels, l.Level)
					mu.Unlock()
				}
				return e.Next()
			})

			// write and persist logs
			for _, l := range s.levels {
				app.Logger().Log(ctx, slog.Level(l), message)
			}
			handler, ok := app.Logger().Handler().(*logger.BatchHandler)
			if !ok {
				t.Fatalf("Expected BatchHandler, got %v", app.Logger().Handler())
			}
			if err := handler.WriteAll(ctx); err != nil {
				t.Fatalf("Failed to write all logs: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			slices.Sort(persistedLevels)
			slices.Sort(printedLevels)
			if !slices.Equal(s.persistedLevels, persistedLevels) {
				t.Fatalf("Expected persisted levels %v, got %v", s.persistedLevels, persistedLevels)
			}
			if !slices.Equal(s.printedLevels, printedLevels) {
				t.Fatalf("Expected printed levels %v, got %v", s.printedLevels, printedLevels)
			}
		})
	}
}

// TestBaseAppLoggerConcurrentSettingsAndResync verifies that concurrent dev-mode
// logging, settings updates via Clone+Save, and cluster resync reloads do not
// race and that ClearBootstrap drains background reloads cleanly.
func TestBaseAppLoggerConcurrentSettingsAndResync(t *testing.T) {
	app := NewBaseApp(BaseAppConfig{
		DataDir: t.TempDir(),
		IsDev:   true,
	})
	app.logPrinter = func(*logger.Log) {}
	defer app.ClearBootstrap()

	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if ctx.Err() != nil {
					return
				}
				app.Logger().Debug("concurrent-resync-log", slog.Int("worker", worker), slog.Int("iter", j))
			}
		}(i)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 5; j++ {
			if ctx.Err() != nil {
				return
			}
			settings, err := app.Settings().Clone()
			if err != nil {
				t.Errorf("Clone failed: %v", err)
				return
			}
			settings.Logs.MinLevel = j % 2
			if err := app.Save(settings); err != nil {
				t.Errorf("Save failed: %v", err)
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 5; j++ {
			if ctx.Err() != nil {
				return
			}
			if err := app.ReloadSettings(); err != nil {
				t.Errorf("ReloadSettings failed: %v", err)
				return
			}
		}
	}()

	wg.Wait()

	if err := app.ClearBootstrap(); err != nil {
		t.Fatalf("ClearBootstrap failed: %v", err)
	}
}
