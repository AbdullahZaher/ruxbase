// ruxbase: regression test for the cron lifecycle race found in post-merge
// CI (in-flight OTP cleanup job dereferencing a nilled DB builder during
// ClearBootstrap). Deterministic: channel-synchronized, no hourly-boundary
// wait. ClearBootstrap must drain the in-flight job (bounded) before DB
// teardown, so the job completes against the live DB and teardown errors
// are surfaced.
package core_test

import (
	"bytes"
	"context"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestClearBootstrapDrainsInflightCronJobBeforeDBTeardown(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Skipf("test application unavailable: %v", err)
	}
	defer app.Cleanup()

	// Capture recovered-panic log lines from FireAndForget goroutines.
	logBuf := &syncBuffer{}
	prevOut := log.Writer()
	log.SetOutput(logBuf)
	defer log.SetOutput(prevOut)

	started := make(chan struct{})
	release := make(chan struct{})
	jobDone := make(chan struct{})
	var releaseOnce sync.Once
	releaseJob := func() { releaseOnce.Do(func() { close(release) }) }
	// Cleanup on every failure path: unblock the job before app teardown.
	defer releaseJob()

	var firstRun atomic.Bool
	var completedNormally atomic.Bool
	var jobErr atomic.Value // error returned by DeleteExpiredOTPs, if any

	app.Cron().MustAdd("test-otp-drain", "* * * * *", func() {
		if !firstRun.CompareAndSwap(false, true) {
			return // subsequent ticks are no-ops in this test
		}
		defer close(jobDone)
		close(started)
		<-release
		if err := app.DeleteExpiredOTPs(); err != nil {
			jobErr.Store(err)
		}
		// Reached only when DeleteExpiredOTPs returned without panicking.
		completedNormally.Store(true)
	})
	app.Cron().SetInterval(10 * time.Millisecond)
	app.Cron().Start()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("cron job did not start")
	}

	clearErr := make(chan error, 1)
	go func() {
		clearErr <- app.ClearBootstrap()
	}()

	// ClearBootstrap must wait for the in-flight job (which still needs the
	// live DB builders) instead of tearing them down underneath it.
	select {
	case <-clearErr:
		t.Fatal("ClearBootstrap returned while the cron job was still in flight")
	case <-time.After(300 * time.Millisecond):
	}

	releaseJob()

	// The job must finish before bootstrap clearing completes.
	select {
	case <-jobDone:
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight cron job did not finish after release")
	}
	if !completedNormally.Load() {
		t.Fatal("in-flight job panicked instead of completing against the live DB")
	}
	if err := jobErr.Load(); err != nil {
		t.Fatalf("in-flight job failed against live DB: %v", err)
	}

	select {
	case err := <-clearErr:
		if err != nil {
			t.Fatalf("ClearBootstrap failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ClearBootstrap did not finish after the job completed")
	}

	if app.ConcurrentDB() != nil {
		t.Fatal("expected DB builders to be released after ClearBootstrap")
	}

	// Condition-based panic-log check: a recovered panic is logged by the
	// Fire-and-Forget recovery handler, which runs after the job's deferred
	// signals on panic unwinding. Poll for the marker (fail fast if it
	// appears); absence within the bounded window is the pass condition,
	// backed deterministically by completedNormally above.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if out := logBuf.String(); bytes.Contains([]byte(out), []byte("RECOVERED FROM PANIC")) {
			t.Fatalf("recovered panic during bootstrap clear:\n%s", out)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// When the bounded cron drain times out, ClearBootstrap must return an
// explicit error WITHOUT releasing the DB builders active jobs still need;
// a subsequent ClearBootstrap then completes safely once jobs finish.
func TestClearBootstrapDrainTimeoutRetainsDBsAndRetrySucceeds(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Skipf("test application unavailable: %v", err)
	}
	defer app.Cleanup()

	started := make(chan struct{})
	release := make(chan struct{})
	jobDone := make(chan struct{})
	var releaseOnce sync.Once
	releaseJob := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseJob()

	var firstRun atomic.Bool
	var completedNormally atomic.Bool
	var jobErr atomic.Value

	app.Cron().MustAdd("test-otp-drain-timeout", "* * * * *", func() {
		if !firstRun.CompareAndSwap(false, true) {
			return
		}
		defer close(jobDone)
		close(started)
		<-release
		if err := app.DeleteExpiredOTPs(); err != nil {
			jobErr.Store(err)
		}
		completedNormally.Store(true)
	})
	app.Cron().SetInterval(10 * time.Millisecond)
	app.Cron().Start()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("cron job did not start")
	}

	// First attempt: drain bound (15s in ClearBootstrap) expires with the
	// job still blocked; teardown must abort with DBs retained.
	firstErr := make(chan error, 1)
	go func() { firstErr <- app.ClearBootstrap() }()
	select {
	case err := <-firstErr:
		if err == nil {
			t.Fatal("ClearBootstrap with wedged job returned nil error")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("first ClearBootstrap did not return within bound + slack")
	}

	if app.ConcurrentDB() == nil {
		t.Fatal("DB builders released despite drain timeout (jobs can touch disposed builders)")
	}
	if !app.IsBootstrapped() {
		t.Fatal("app no longer bootstrapped after aborted teardown")
	}
	if app.Cron().HasStarted() {
		t.Fatal("cron scheduling not left stopped after aborted teardown")
	}

	releaseJob()

	select {
	case <-jobDone:
	case <-time.After(10 * time.Second):
		t.Fatal("job did not finish after release")
	}
	if !completedNormally.Load() {
		t.Fatal("job panicked instead of completing against retained DB")
	}
	if err := jobErr.Load(); err != nil {
		t.Fatalf("job failed against retained DB: %v", err)
	}

	// Subsequent shutdown attempt completes safely now that jobs finished.
	if err := app.ClearBootstrap(); err != nil {
		t.Fatalf("second ClearBootstrap after job finished: %v", err)
	}
	if app.ConcurrentDB() != nil {
		t.Fatal("expected DB builders released after successful retry")
	}
}

// blockingShutdownModule deterministically parks teardown inside
// shutdownModules (after cron drain, before DB builders are released).
type blockingShutdownModule struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (m *blockingShutdownModule) Name() string            { return "test-teardown-window" }
func (m *blockingShutdownModule) Init(app core.App) error { return nil }
func (m *blockingShutdownModule) Shutdown(ctx context.Context) error {
	m.once.Do(func() { close(m.entered) })
	<-m.release
	return nil
}

// While ClearBootstrap is between drain completion and DB teardown, Start
// must not resurrect scheduling: a job launched in that window would run
// against builders being released.
func TestClearBootstrapTeardownWindowRejectsStartAdmission(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Skipf("test application unavailable: %v", err)
	}
	defer app.Cleanup()

	mod := &blockingShutdownModule{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseModule := func() { releaseOnce.Do(func() { close(mod.release) }) }
	defer releaseModule()

	if err := app.RegisterModule(mod); err != nil {
		t.Fatalf("register blocking module: %v", err)
	}

	var runs atomic.Int64
	app.Cron().MustAdd("test-window-job", "* * * * *", func() { runs.Add(1) })

	clearErr := make(chan error, 1)
	go func() { clearErr <- app.ClearBootstrap() }()

	select {
	case <-mod.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("teardown did not reach module shutdown")
	}

	// Drain has completed; teardown is parked in shutdownModules. Start
	// must be rejected here.
	app.Cron().Start()
	if app.Cron().HasStarted() {
		t.Fatal("Start resurrects scheduling during teardown window")
	}

	releaseModule()

	select {
	case err := <-clearErr:
		if err != nil {
			t.Fatalf("ClearBootstrap: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ClearBootstrap did not finish after module release")
	}

	if app.ConcurrentDB() != nil {
		t.Fatal("expected DB builders released after teardown")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("job launched during teardown window: runs=%d", got)
	}
}
