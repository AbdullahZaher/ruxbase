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
	"errors"
	"fmt"
	"runtime"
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
	mux      sync.RWMutex
	// ruxbase: lifecycleMux serializes Start/Stop (incl. the Stop drain wait)
	// so concurrent Stop/Start cannot race job tracking (cron drain fix).
	lifecycleMux sync.Mutex
	// ruxbase: stopped is set by stop() and cleared by Start(); runDue checks
	// it under mux.RLock so no job can be launched (WaitGroup.Add) while Stop
	// is draining (cron drain fix).
	stopped bool
	// ruxbase: jobsWG tracks in-flight runDue jobs so Stop can drain them
	// before callers release resources the jobs may use (cron drain fix).
	jobsWG sync.WaitGroup
	// ruxbase: jobGIDs holds goroutine ids of in-flight jobs so a job that
	// calls Stop itself does not deadlock waiting for itself (cron drain fix).
	jobGIDs map[int]struct{}
	gidMux  sync.Mutex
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
	c.mux.RLock()
	defer c.mux.RUnlock()

	return len(c.jobs)
}

// Jobs returns a shallow copy of the currently registered cron jobs.
func (c *Cron) Jobs() []*Job {
	c.mux.RLock()
	defer c.mux.RUnlock()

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
// ruxbase: Stop also drains in-flight jobs (outside a job goroutine) so no job
// can touch resources released right after Stop, e.g. DB builders during
// bootstrap teardown (cron drain fix). Calling Stop from within a job only
// stops scheduling and returns without self-waiting.
func (c *Cron) Stop() {
	// ruxbase: a job stopping its own Cron must not block on lifecycleMux:
	// an external Stop may hold it while draining (waiting for this job).
	// Stop scheduling and return instead (cron drain fix).
	if c.isJobGoroutine(currentGoroutineID()) {
		c.mux.Lock()
		c.stop()
		c.mux.Unlock()
		return
	}

	c.lifecycleMux.Lock()
	defer c.lifecycleMux.Unlock()

	c.mux.Lock()
	c.stop()
	c.mux.Unlock()

	c.jobsWG.Wait()
}

// Start starts the cron ticker.
//
// Calling Start() on already started cron will restart the ticker.
//
// ruxbase: atomically stops previous run and initializes cancellation channel (RB-CRON-01)
// ruxbase: serialized with Stop via lifecycleMux; clears the stopped flag (cron drain fix)
func (c *Cron) Start() {
	// ruxbase: a job starting its own Cron while an external Stop is
	// draining would deadlock on lifecycleMux (the drain waits for this
	// job); skip the start instead (cron drain fix).
	if c.isJobGoroutine(currentGoroutineID()) {
		if !c.lifecycleMux.TryLock() {
			return
		}
	} else {
		c.lifecycleMux.Lock()
	}
	defer c.lifecycleMux.Unlock()

	c.mux.Lock()
	defer c.mux.Unlock()

	c.stop()
	c.stopped = false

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
			c.runDue(time.Now())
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
						c.runDue(t)
					}
				}
			}
		})
	})
}

// HasStarted checks whether the current Cron ticker has been started.
func (c *Cron) HasStarted() bool {
	c.mux.RLock()
	defer c.mux.RUnlock()

	return c.ticker != nil || c.startTimer != nil
}

// runDue runs all registered jobs that are scheduled for the provided time.
func (c *Cron) runDue(t time.Time) {
	c.mux.RLock()
	defer c.mux.RUnlock()

	// ruxbase: never launch new jobs once stopped (keeps WaitGroup.Add
	// serialized against Stop's drain wait) (cron drain fix)
	if c.stopped {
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

		if claim == nil {
			c.runTracked(j.Run)
			continue
		}

		c.runTracked(func() {
			if claim(j.id, slot) {
				j.Run()
			}
		})
	}
}

// ruxbase: runTracked launches fn as a tracked in-flight job so Stop can
// drain it; the caller (runDue) holds mux.RLock, which serializes Add
// against Stop (cron drain fix).
func (c *Cron) runTracked(fn func()) {
	c.jobsWG.Add(1)

	routine.FireAndForget(func() {
		gid := currentGoroutineID()

		c.gidMux.Lock()
		if c.jobGIDs == nil {
			c.jobGIDs = make(map[int]struct{})
		}
		c.jobGIDs[gid] = struct{}{}
		c.gidMux.Unlock()

		defer func() {
			c.gidMux.Lock()
			delete(c.jobGIDs, gid)
			c.gidMux.Unlock()
			c.jobsWG.Done()
		}()

		fn()
	})
}

// ruxbase: isJobGoroutine reports whether gid belongs to an in-flight job
// launched by runTracked (cron drain fix).
func (c *Cron) isJobGoroutine(gid int) bool {
	c.gidMux.Lock()
	defer c.gidMux.Unlock()

	_, ok := c.jobGIDs[gid]
	return ok
}

// ruxbase: currentGoroutineID returns the goroutine id parsed from
// runtime.Stack (cron drain fix).
func currentGoroutineID() int {
	buf := make([]byte, 64)
	n := runtime.Stack(buf, false)

	var id int
	if _, err := fmt.Sscanf(string(buf[:n]), "goroutine %d", &id); err != nil {
		return -1
	}
	return id
}
