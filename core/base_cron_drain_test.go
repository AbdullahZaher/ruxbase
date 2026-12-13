// ruxbase: regression test for the cron lifecycle race found in post-merge
// CI (in-flight OTP cleanup job dereferencing a nilled DB builder during
// ClearBootstrap). Deterministic: channel-synchronized, no hourly-boundary
// wait.
package core_test

import (
	"bytes"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	var once sync.Once
	var firstRun atomic.Bool
	var jobErr atomic.Value // error returned by DeleteExpiredOTPs

	app.Cron().MustAdd("test-otp-drain", "* * * * *", func() {
		if !firstRun.CompareAndSwap(false, true) {
			return // subsequent ticks are no-ops in this test
		}
		defer close(jobDone)
		once.Do(func() { close(started) })
		<-release
		if err := app.DeleteExpiredOTPs(); err != nil {
			jobErr.Store(err)
		}
	})
	app.Cron().SetInterval(10 * time.Millisecond)
	app.Cron().Start()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("cron job did not start")
	}

	clearDone := make(chan struct{})
	go func() {
		_ = app.ClearBootstrap()
		close(clearDone)
	}()

	// ClearBootstrap must wait for the in-flight job (which still needs the
	// live DB builders) instead of tearing them down underneath it.
	select {
	case <-clearDone:
		t.Fatal("ClearBootstrap returned while the cron job was still in flight")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)

	select {
	case <-jobDone:
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight cron job did not finish after release")
	}
	if err := jobErr.Load(); err != nil {
		t.Fatalf("in-flight job failed against live DB: %v", err)
	}

	select {
	case <-clearDone:
	case <-time.After(10 * time.Second):
		t.Fatal("ClearBootstrap did not finish after the job completed")
	}

	if app.ConcurrentDB() != nil {
		t.Fatal("expected DB builders to be released after ClearBootstrap")
	}

	if out := logBuf.String(); bytes.Contains([]byte(out), []byte("RECOVERED FROM PANIC")) {
		t.Fatalf("recovered panic during bootstrap clear:\n%s", out)
	}
}
