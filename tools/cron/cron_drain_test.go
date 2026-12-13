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

// StopAndDrain with a bounded context returns the context error while a job
// is wedged, leaves scheduling stopped, and a later StopAndDrain succeeds
// once the job finishes.
func TestCronStopAndDrainTimeoutThenSuccess(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	c.MustAdd("slow", "* * * * *", func() {
		once.Do(func() { close(started) })
		<-release
	})

	c.runDue(c.currentGen(), time.Now())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := c.StopAndDrain(ctx); err == nil {
		t.Fatal("StopAndDrain with timeout returned nil while job in flight")
	}
	if c.HasStarted() {
		t.Fatal("cron scheduling not stopped after StopAndDrain timeout")
	}

	close(release)

	if err := c.StopAndDrain(context.Background()); err != nil {
		t.Fatalf("second StopAndDrain after job finished: %v", err)
	}
}

// While a StopAndDrain is waiting, concurrent Start must not resurrect
// scheduling (no new launches, no deadlock); Start works again afterwards.
func TestCronStartRejectedDuringStopAndDrain(t *testing.T) {
	t.Parallel()

	c := New()
	c.SetInterval(10 * time.Millisecond)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var runs atomic.Int64

	c.MustAdd("slow", "* * * * *", func() {
		runs.Add(1)
		once.Do(func() { close(started) })
		<-release
	})

	c.runDue(c.currentGen(), time.Now())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	drainDone := make(chan error, 1)
	go func() { drainDone <- c.StopAndDrain(context.Background()) }()

	startReturned := make(chan struct{})
	go func() {
		c.Start()
		close(startReturned)
	}()
	select {
	case <-startReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("Start during StopAndDrain deadlocked")
	}

	close(release)

	select {
	case err := <-drainDone:
		if err != nil {
			t.Fatalf("StopAndDrain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StopAndDrain did not return after job finished")
	}

	if got := runs.Load(); got != 1 {
		t.Fatalf("Start during drain launched jobs: runs=%d, want 1", got)
	}

	// Scheduling admission works again after the drain completes.
	c.Start()
	defer c.Stop()
	c.runDue(c.currentGen(), time.Now())
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// The restarted ticker may launch further runs; admission is proven by >= 2.
	if runs.Load() < 2 {
		t.Fatalf("expected job to run again after post-drain Start, runs=%d", runs.Load())
	}
	_ = c.Drain(context.Background())
}

// While any StopAndDrain drain is active, Start must not resurrect
// scheduling — not even after an earlier concurrent StopAndDrain caller has
// already timed out and returned. Admission reopens only via an explicit
// Start after all drains complete.
func TestCronConcurrentStopAndDrainKeepsAdmissionClosed(t *testing.T) {
	t.Parallel()

	c := New()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var runs atomic.Int64

	c.MustAdd("slow", "* * * * *", func() {
		runs.Add(1)
		once.Do(func() { close(started) })
		<-release
	})

	c.runDue(c.currentGen(), time.Now())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}

	// First drainer times out quickly; second drainer stays active.
	firstDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		firstDone <- c.StopAndDrain(ctx)
	}()
	secondDone := make(chan error, 1)
	go func() { secondDone <- c.StopAndDrain(context.Background()) }()

	select {
	case err := <-firstDone:
		if err == nil {
			t.Fatal("first StopAndDrain returned nil while job in flight")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first StopAndDrain did not time out")
	}

	// The second drain is still active: Start must be rejected (no-op).
	c.Start()
	if c.HasStarted() {
		t.Fatal("Start resurrected scheduling while second drain still active")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("job launched while admission should be closed: runs=%d", got)
	}

	close(release)

	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("second StopAndDrain error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second StopAndDrain did not return after job finished")
	}

	// Explicit safe restart reopens admission.
	c.Start()
	defer c.Stop()
	if !c.HasStarted() {
		t.Fatal("explicit Start after drains completed did not restart scheduling")
	}
	_ = c.Drain(context.Background())
}

// BeginTeardown holds scheduling admission from drain start until
// EndTeardown, across concurrent holders (refcounted), while StopAndDrain's
// transient drain alone does not hold admission after it returns.
func TestCronBeginTeardownHoldsAdmission(t *testing.T) {
	t.Parallel()

	c := New()
	defer c.Stop()

	if err := c.BeginTeardown(context.Background()); err != nil {
		t.Fatalf("BeginTeardown: %v", err)
	}
	c.Start()
	if c.HasStarted() {
		t.Fatal("Start admitted while teardown hold active")
	}

	if err := c.BeginTeardown(context.Background()); err != nil {
		t.Fatalf("second BeginTeardown: %v", err)
	}
	c.EndTeardown()
	c.Start()
	if c.HasStarted() {
		t.Fatal("Start admitted while second teardown hold still active")
	}

	c.EndTeardown()
	c.Start()
	if !c.HasStarted() {
		t.Fatal("explicit Start after all holds released did not restart scheduling")
	}
}
