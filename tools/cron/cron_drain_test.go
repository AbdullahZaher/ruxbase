// ruxbase: regression tests for the cron shutdown lifecycle race (in-flight
// jobs vs Stop/ClearBootstrap DB teardown) and the lifecycle redesign that
// separates scheduling cancellation (Stop) from coordinated draining
// (Drain). Deterministic channel synchronization; no fixed sleeps except
// bounded context deadlines.
package cron

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Stop stops scheduling without waiting; Drain waits for the jobs that were
// in flight when it was called.
func TestCronDrainWaitsInflightJob(t *testing.T) {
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

	c.runDue(c.currentGen(), time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	// Stop returns promptly and stops scheduling even while a job runs.
	stopReturned := make(chan struct{})
	go func() {
		c.Stop()
		close(stopReturned)
	}()
	select {
	case <-stopReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop blocked on in-flight job (Stop must only cancel scheduling)")
	}
	if c.HasStarted() {
		t.Fatal("cron still started after Stop")
	}

	drained := make(chan error, 1)
	go func() { drained <- c.Drain(context.Background()) }()

	select {
	case <-drained:
		t.Fatal("Drain returned while the job was still in flight")
	case <-time.After(200 * time.Millisecond):
	}

	close(release)

	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Drain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Drain did not return after the in-flight job finished")
	}

	select {
	case <-jobDone:
	default:
		t.Fatal("Drain returned before the in-flight job completed")
	}
}

// Drain with a bounded context returns the context error instead of waiting
// forever for a wedged job.
func TestCronDrainHonorsContextTimeout(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	release := make(chan struct{})
	c.MustAdd("slow", "* * * * *", func() {
		close(started)
		<-release
	})
	defer func() {
		close(release)
		c.Stop()
		_ = c.Drain(context.Background())
	}()

	c.runDue(c.currentGen(), time.Now())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := c.Drain(ctx); err == nil {
		t.Fatal("Drain with timeout context returned nil while job still in flight")
	}
}

// A job calling Stop (directly or while another goroutine drains) must
// return promptly: Stop only cancels scheduling.
func TestCronJobStopDuringExternalDrainDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	jobStopRequested := make(chan struct{})
	jobStopReturned := make(chan struct{})
	release := make(chan struct{})

	c.MustAdd("slow", "* * * * *", func() {
		close(started)
		<-jobStopRequested
		c.Stop()
		close(jobStopReturned)
		<-release
	})

	c.runDue(c.currentGen(), time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	externalDrained := make(chan error, 1)
	go func() { externalDrained <- c.Drain(context.Background()) }()

	close(jobStopRequested)

	select {
	case <-jobStopReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("job calling Stop during external drain deadlocked")
	}

	close(release)

	select {
	case err := <-externalDrained:
		if err != nil {
			t.Fatalf("external Drain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external Drain did not return after job finished")
	}
}

// A job calling Start while another goroutine drains must not deadlock or
// resurrect scheduling that the drain is waiting on.
func TestCronJobStartDuringExternalDrainDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	jobStartRequested := make(chan struct{})
	jobStartReturned := make(chan struct{})
	release := make(chan struct{})

	c.MustAdd("slow", "* * * * *", func() {
		close(started)
		<-jobStartRequested
		c.Start()
		close(jobStartReturned)
		<-release
	})
	defer func() {
		c.Stop()
		_ = c.Drain(context.Background())
	}()

	c.runDue(c.currentGen(), time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	externalDrained := make(chan error, 1)
	go func() { externalDrained <- c.Drain(context.Background()) }()

	close(jobStartRequested)

	select {
	case <-jobStartReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("job calling Start during external drain deadlocked")
	}

	close(release)

	select {
	case err := <-externalDrained:
		if err != nil {
			t.Fatalf("external Drain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external Drain did not return after job finished")
	}
}

// A job spawning a child goroutine that calls Stop while an external drain
// waits for the parent job must not deadlock the shutdown.
func TestCronChildGoroutineStopDuringDrainDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	childReturned := make(chan struct{})
	release := make(chan struct{})

	c.MustAdd("slow", "* * * * *", func() {
		close(started)
		childDone := make(chan struct{})
		go func() {
			defer close(childDone)
			c.Stop()
			close(childReturned)
		}()
		<-childDone
		<-release
	})

	c.runDue(c.currentGen(), time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	externalDrained := make(chan error, 1)
	go func() { externalDrained <- c.Drain(context.Background()) }()

	select {
	case <-childReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("child goroutine calling Stop during drain deadlocked")
	}

	close(release)

	select {
	case err := <-externalDrained:
		if err != nil {
			t.Fatalf("external Drain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external Drain did not return after job finished")
	}
}

// A job draining its own Cron with a bounded context gets the context error
// instead of deadlocking on itself.
func TestCronJobDrainFromWithinJobIsBounded(t *testing.T) {
	t.Parallel()

	c := New()
	drainErr := make(chan error, 1)

	c.MustAdd("selfdrain", "* * * * *", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		drainErr <- c.Drain(ctx)
	})

	c.runDue(c.currentGen(), time.Now())

	select {
	case err := <-drainErr:
		if err == nil {
			t.Fatal("job Drain returned nil while waiting on itself")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("job Drain deadlocked")
	}

	c.Stop()
	if err := c.Drain(context.Background()); err != nil {
		t.Fatalf("post-job Drain error: %v", err)
	}
}

// Ticks belonging to a previous Start generation must not launch jobs after
// a Stop/Start cycle cleared the stopped flag.
func TestCronStaleTickRejectedAfterRestart(t *testing.T) {
	t.Parallel()

	c := New()
	var runs atomic.Int64
	launched := make(chan struct{}, 4)

	c.MustAdd("counted", "* * * * *", func() {
		runs.Add(1)
		select {
		case launched <- struct{}{}:
		default:
		}
	})

	c.Start()
	staleGen := c.currentGen()
	c.Stop()
	c.Start()
	defer func() {
		c.Stop()
		_ = c.Drain(context.Background())
	}()
	currentGen := c.currentGen()
	if staleGen == currentGen {
		t.Fatal("generation did not change across Stop/Start")
	}

	c.runDue(staleGen, time.Now())   // stale tick: must be dropped
	c.runDue(currentGen, time.Now()) // current tick: must launch exactly once

	select {
	case <-launched:
	case <-time.After(5 * time.Second):
		t.Fatal("current-generation tick did not launch the job")
	}

	if err := c.Drain(context.Background()); err != nil {
		t.Fatalf("Drain error: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected exactly 1 job launch, got %d (stale tick leaked)", got)
	}
}

// Rapid Start/Stop cycles overlapping a genuinely blocked in-flight job
// must remain safe and must not complete the cycles wait by releasing it.
func TestCronStartStopCyclesWithInflightJobs(t *testing.T) {
	t.Parallel()

	c := New()
	c.SetInterval(5 * time.Millisecond)

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var runs atomic.Int64
	c.MustAdd("quick", "* * * * *", func() {
		runs.Add(1)
		once.Do(func() {
			close(started)
			<-release
		})
	})

	c.Start()
	c.runDue(c.currentGen(), time.Now())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	cyclesDone := make(chan struct{})
	go func() {
		defer close(cyclesDone)
		for range 10 {
			c.Stop()
			c.Start()
			c.runDue(c.currentGen(), time.Now())
		}
	}()

	select {
	case <-cyclesDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Start/Stop cycles deadlocked with in-flight job")
	}

	// The job must still be blocked: cycles completed without releasing it.
	select {
	case <-started:
	default:
		t.Fatal("job start signal lost")
	}
	close(release)

	c.Stop()
	if err := c.Drain(context.Background()); err != nil {
		t.Fatalf("Drain error: %v", err)
	}
	if runs.Load() == 0 {
		t.Fatal("expected at least one job run")
	}
}
