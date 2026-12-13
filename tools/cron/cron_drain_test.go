// ruxbase: regression tests for the cron shutdown lifecycle race (in-flight
// jobs vs Stop/ClearBootstrap DB teardown), added for the cron-drain fix.
package cron

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Stop must not return while a launched job is still in flight: the job may
// be using resources (e.g. the app database builders) that bootstrap
// teardown releases right after Stop.
func TestCronStopDrainsInflightJob(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	release := make(chan struct{})
	jobDone := make(chan struct{})

	c.MustAdd("slow", "* * * * *", func() {
		close(started)
		<-release
		close(jobDone)
	})

	c.runDue(time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	stopped := make(chan struct{})
	go func() {
		c.Stop()
		close(stopped)
	}()

	select {
	case <-stopped:
		t.Fatal("Stop returned while the job was still in flight")
	case <-time.After(200 * time.Millisecond):
	}

	close(release)

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the in-flight job finished")
	}

	select {
	case <-jobDone:
	default:
		t.Fatal("Stop returned before the in-flight job completed")
	}
}

// A job that stops its own Cron must not deadlock waiting for itself.
func TestCronStopFromWithinJobDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := New()
	returned := make(chan struct{})

	c.MustAdd("selfstop", "* * * * *", func() {
		c.Stop()
		close(returned)
	})

	c.runDue(time.Now())

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("job calling Cron.Stop deadlocked")
	}
}

// Rapid Start/Stop cycles with in-flight jobs must remain safe.
func TestCronStartStopCyclesWithInflightJobs(t *testing.T) {
	t.Parallel()

	c := New()
	c.SetInterval(5 * time.Millisecond)

	var runs atomic.Int64
	var once sync.Once
	release := make(chan struct{})
	c.MustAdd("quick", "* * * * *", func() {
		runs.Add(1)
		once.Do(func() { <-release })
	})

	c.Start()
	c.runDue(time.Now())
	time.Sleep(50 * time.Millisecond)
	close(release)

	for range 10 {
		c.Stop()
		c.Start()
		c.runDue(time.Now())
	}
	c.Stop()

	if runs.Load() == 0 {
		t.Fatal("expected at least one job run")
	}
}
