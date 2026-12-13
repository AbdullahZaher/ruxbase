// Package cron implements a crontab-like service to execute and schedule
// repeative tasks/jobs.
//
// Example:
//
//	c := cron.New()
//	c.MustAdd("dailyReport", "0 0 * * *", func() { ... })
//	c.Start()
package cron

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/AbdullahZaher/ruxbase/tools/routine"
)

// Cron is a crontab-like struct for tasks/jobs scheduling.
//
// ruxbase: the claim field (see ClaimFunc)
type Cron struct {
	timezone   *time.Location
	ticker     *time.Ticker
	startTimer *time.Timer
	// ruxbase: stopCh is closed on Stop() to reliably signal cancellation without deadlock (RB-CRON-01)
	stopCh   chan struct{}
	jobs     []*Job
	interval time.Duration
	claim    ClaimFunc
	mux      sync.Mutex
	// ruxbase: stopped is set by stop() and cleared by Start(); runDue checks
	// it under mux so no job is launched once stopped (cron drain fix).
	stopped bool
	// ruxbase: gen identifies the current Start generation; ticks from an
	// older generation (Stop/Start in between) are rejected by runDue so a
	// stale tick cannot launch jobs after a restart (cron drain fix).
	gen uint64
	// ruxbase: inflight counts launched jobs not yet finished; idleCh is
	// non-nil exactly while inflight > 0 and is closed when it reaches 0,
	// which is what Drain waits on (cron drain fix).
	inflight int
	idleCh   chan struct{}
	// ruxbase: drainRefs counts active StopAndDrain callers (mirrors the
	// bgTaskScope closing pattern in core); Start is a no-op while any drain
	// is active so concurrent callers cannot reopen admission across the
	// protected teardown boundary. Admission reopens only via an explicit
	// Start after the last drain finishes (cron drain fix).
	drainRefs int
	// ruxbase: teardownHolds counts active BeginTeardown holders; Start is
	// also a no-op while any hold is active, spanning from drain start
	// until EndTeardown after the caller's teardown completes, so no
	// scheduling is admitted in the drain-to-teardown window (cron drain fix).
	teardownHolds int
}

// ClaimFunc is called before running a scheduled job.
//
// slot is the scheduled tick time (truncated to the cron interval) and
// it is the same for all instances with the same schedule.
//
// The job execution is skipped if it returns false (eg. because the job
// was already executed for the same slot by another app instance).
//
// ruxbase: used to run each scheduled job by a single app instance (node)
type ClaimFunc func(jobId string, slot time.Time) bool

// New create a new Cron struct with default tick interval of 1 minute
// and timezone in UTC.
//
// You can change the default tick interval with Cron.SetInterval().
// You can change the default timezone with Cron.SetTimezone().
func New() *Cron {
	return &Cron{
		interval: 1 * time.Minute,
		timezone: time.UTC,
		jobs:     []*Job{},
	}
}

// SetInterval changes the current cron tick interval
// (it usually should be >= 1 minute).
func (c *Cron) SetInterval(d time.Duration) {
	// update interval
	c.mux.Lock()
	wasStarted := c.ticker != nil || c.startTimer != nil
	c.interval = d
	c.mux.Unlock()

	// restart the ticker
	if wasStarted {
		c.Start()
	}
}

// SetClaimFunc registers an optional function that is called before
// running each scheduled job (see [ClaimFunc]).
//
// It is not called for the jobs that are executed manually with [Job.Run].
func (c *Cron) SetClaimFunc(fn ClaimFunc) {
	c.mux.Lock()
	defer c.mux.Unlock()

	c.claim = fn
}

// SetTimezone changes the current cron tick timezone.
func (c *Cron) SetTimezone(l *time.Location) {
	c.mux.Lock()
	defer c.mux.Unlock()

	c.timezone = l
}

// MustAdd is similar to Add() but panic on failure.
func (c *Cron) MustAdd(jobId string, cronExpr string, run func()) {
	if err := c.Add(jobId, cronExpr, run); err != nil {
		panic(err)
	}
}

// Add registers a single cron job.
//
// If there is already a job with the provided id, then the old job
// will be replaced with the new one.
//
// cronExpr is a regular cron expression, eg. "0 */3 * * *" (aka. at minute 0 past every 3rd hour).
// Check cron.NewSchedule() for the supported tokens.
func (c *Cron) Add(jobId string, cronExpr string, fn func()) error {
	if fn == nil {
		return errors.New("failed to add new cron job: fn must be non-nil function")
	}

	schedule, err := NewSchedule(cronExpr)
	if err != nil {
		return fmt.Errorf("failed to add new cron job: %w", err)
	}

	c.mux.Lock()
	defer c.mux.Unlock()

	// remove previous (if any)
	c.jobs = slices.DeleteFunc(c.jobs, func(j *Job) bool {
		return j.Id() == jobId
	})

	// add new
	c.jobs = append(c.jobs, &Job{
		id:       jobId,
		fn:       fn,
		schedule: schedule,
	})

	return nil
}

// Remove removes a single cron job by its id.
func (c *Cron) Remove(jobId string) {
	c.mux.Lock()
	defer c.mux.Unlock()

	if c.jobs == nil {
		return // nothing to remove
	}

	c.jobs = slices.DeleteFunc(c.jobs, func(j *Job) bool {
		return j.Id() == jobId
	})
}

// RemoveAll removes all registered cron jobs.
func (c *Cron) RemoveAll() {
	c.mux.Lock()
	defer c.mux.Unlock()

	c.jobs = []*Job{}
}

// Total returns the current total number of registered cron jobs.
func (c *Cron) Total() int {
	c.mux.Lock()
	defer c.mux.Unlock()

	return len(c.jobs)
}

// Jobs returns a shallow copy of the currently registered cron jobs.
func (c *Cron) Jobs() []*Job {
	c.mux.Lock()
	defer c.mux.Unlock()

	copy := make([]*Job, len(c.jobs))
	for i, j := range c.jobs {
		copy[i] = j
	}

	return copy
}

// stop stops any pending timer, closes stopCh, and stops any active ticker.
// Assumes c.mux.Lock() is held by the caller.
//
// ruxbase: non-blocking cancellation helper (RB-CRON-01)
// ruxbase: also marks the cron stopped so runDue launches no new jobs (cron drain fix)
func (c *Cron) stop() {
	c.stopped = true

	if c.startTimer != nil {
		c.startTimer.Stop()
		c.startTimer = nil
	}

	if c.stopCh != nil {
		close(c.stopCh)
		c.stopCh = nil
	}

	if c.ticker != nil {
		c.ticker.Stop()
		c.ticker = nil
	}
}

// Stop stops the current cron ticker (if not already).
//
// You can resume the ticker by calling Start().
//
// ruxbase: fix deadlock in Stop() by closing stopCh instead of blocking chan send (RB-CRON-01)
// ruxbase: scheduling cancellation is deliberately separated from draining:
// Stop only stops scheduling and returns immediately (safe from any
// goroutine, including jobs and their children); shutdown paths that must
// wait for in-flight jobs call Drain with a bounded context (cron drain fix).
func (c *Cron) Stop() {
	c.mux.Lock()
	c.stop()
	c.mux.Unlock()
}

// StopAndDrain stops scheduling atomically with marking the cron draining
// (Start is a no-op until the drain finishes, so no new jobs can be admitted
// across the teardown boundary), then waits for the jobs in flight at
// snapshot time or ctx expiry.
//
// ruxbase: on ctx expiry it returns the context error with scheduling left
// stopped and resources untouched, so a later StopAndDrain (or Start) can
// complete safely (cron drain fix).
func (c *Cron) StopAndDrain(ctx context.Context) error {
	c.mux.Lock()
	c.stop()
	c.drainRefs++
	ch := c.idleCh
	c.mux.Unlock()

	if ch == nil {
		c.mux.Lock()
		c.drainRefs--
		c.mux.Unlock()
		return nil
	}

	var err error
	select {
	case <-ch:
	case <-ctx.Done():
		err = ctx.Err()
	}

	c.mux.Lock()
	c.drainRefs--
	c.mux.Unlock()

	return err
}

// BeginTeardown stops scheduling, registers a teardown hold (Start stays a
// no-op while any hold is active), then waits for in-flight jobs like Drain.
//
// ruxbase: the caller MUST call EndTeardown exactly once after a successful
// BeginTeardown, once its teardown completes; on ctx expiry BeginTeardown
// releases its own hold and returns the error with scheduling left stopped,
// so a later BeginTeardown can retry safely (cron drain fix).
func (c *Cron) BeginTeardown(ctx context.Context) error {
	c.mux.Lock()
	c.stop()
	c.teardownHolds++
	ch := c.idleCh
	c.mux.Unlock()

	if ch == nil {
		return nil
	}

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		c.mux.Lock()
		c.teardownHolds--
		c.mux.Unlock()
		return ctx.Err()
	}
}

// EndTeardown releases one BeginTeardown hold, reopening Start admission
// (scheduling itself still requires an explicit Start).
//
// ruxbase: counterpart of BeginTeardown (cron drain fix).
func (c *Cron) EndTeardown() {
	c.mux.Lock()
	if c.teardownHolds > 0 {
		c.teardownHolds--
	}
	c.mux.Unlock()
}

// Drain waits until the jobs that were in flight when Drain was called have
// finished, or ctx is done.
//
// ruxbase: the wait touches no lifecycle lock (it snapshots idleCh under mux
// and then selects), so concurrent Start/Stop/Drain and job/child lifecycle
// calls cannot deadlock; a wedged or self-draining job is bounded by ctx
// (cron drain fix).
func (c *Cron) Drain(ctx context.Context) error {
	c.mux.Lock()
	ch := c.idleCh
	c.mux.Unlock()

	if ch == nil {
		return nil
	}

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start starts the cron ticker.
//
// Calling Start() on already started cron will restart the ticker.
//
// ruxbase: atomically stops previous run and initializes cancellation channel (RB-CRON-01)
// ruxbase: each Start bumps the generation so ticks from a previous run are
// rejected by runDue instead of launching after a restart (cron drain fix)
func (c *Cron) Start() {
	c.mux.Lock()
	defer c.mux.Unlock()

	// ruxbase: no new scheduling while any StopAndDrain drain or teardown
	// hold is active; concurrent holders keep admission closed refcounted
	// (cron drain fix).
	if c.drainRefs > 0 || c.teardownHolds > 0 {
		return
	}

	c.stop()
	c.gen++
	c.stopped = false
	myGen := c.gen

	// delay the ticker to start at 00 of 1 c.interval duration
	now := time.Now()
	next := now.Add(c.interval).Truncate(c.interval)
	delay := next.Sub(now)

	stopCh := make(chan struct{})
	c.stopCh = stopCh

	c.startTimer = time.AfterFunc(delay, func() {
		c.mux.Lock()
		select {
		case <-stopCh:
			c.mux.Unlock()
			return
		default:
		}

		ticker := time.NewTicker(c.interval)
		c.ticker = ticker
		c.startTimer = nil
		c.mux.Unlock()

		// run immediately at 00 if not stopped
		select {
		case <-stopCh:
			return
		default:
			c.runDue(myGen, time.Now())
		}

		// run after each tick
		routine.FireAndForget(func() {
			for {
				select {
				case <-stopCh:
					return
				case t, ok := <-ticker.C:
					if !ok {
						return
					}
					// Double check stopCh in case Go select chose ticker.C concurrently
					select {
					case <-stopCh:
						return
					default:
						c.runDue(myGen, t)
					}
				}
			}
		})
	})
}

// HasStarted checks whether the current Cron ticker has been started.
func (c *Cron) HasStarted() bool {
	c.mux.Lock()
	defer c.mux.Unlock()

	return c.ticker != nil || c.startTimer != nil
}

// runDue runs all registered jobs that are scheduled for the provided time.
//
// ruxbase: gen is the Start generation that scheduled the tick; ticks from
// an older generation (a Stop/Start happened in between) are rejected so a
// stale tick cannot launch jobs after a restart (cron drain fix).
func (c *Cron) runDue(gen uint64, t time.Time) {
	c.mux.Lock()
	defer c.mux.Unlock()

	if c.stopped || gen != c.gen {
		return
	}

	moment := NewMoment(t.In(c.timezone))

	// ruxbase: the due jobs are claimed before running (see SetClaimFunc)
	slot := t.Truncate(c.interval)
	claim := c.claim

	for _, j := range c.jobs {
		if !j.schedule.IsDue(moment) {
			continue
		}

		fn := j.Run
		if claim != nil {
			claimFn := claim
			jobID := j.id
			fn = func() {
				if claimFn(jobID, slot) {
					j.Run()
				}
			}
		}

		// ruxbase: track the launch under mux (inflight/idleCh) so Drain
		// can wait for exactly the jobs in flight at snapshot time; no
		// WaitGroup Add/Wait race is possible (cron drain fix).
		c.inflight++
		if c.inflight == 1 {
			c.idleCh = make(chan struct{})
		}
		routine.FireAndForget(func() {
			defer c.jobFinished()
			fn()
		})
	}
}

// ruxbase: jobFinished decrements the in-flight count and wakes Drain
// waiters when it reaches zero (cron drain fix).
func (c *Cron) jobFinished() {
	c.mux.Lock()
	c.inflight--
	if c.inflight == 0 && c.idleCh != nil {
		close(c.idleCh)
		c.idleCh = nil
	}
	c.mux.Unlock()
}

// ruxbase: currentGen returns the current Start generation (cron drain fix).
func (c *Cron) currentGen() uint64 {
	c.mux.Lock()
	defer c.mux.Unlock()

	return c.gen
}
