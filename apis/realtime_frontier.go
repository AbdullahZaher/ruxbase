package apis

import (
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Durable resume frontier (hooks realtime source).
//
// A live frame carries the journal cursor of its own row, and a reconnecting
// client resumes after the cursor of the last frame it parsed. That is only
// safe when every applicable row that sorts before the frame was already
// queued on the same connection. Concurrent writers do not provide it: the
// journal insert of an earlier row can become visible after a later row, and
// the fan-out of an earlier committed row can finish after a later one.
//
// The frontier restores the invariant with three pieces:
//
//  1. Commit-safe order. Journal rows are ordered by (commit_xid, created, id).
//     A row is released only when commit_xid < pg_snapshot_xmin, i.e. every
//     transaction that could still insert a row ordered before it has finished.
//  2. One ordered release path per node. A single goroutine reads the journal
//     past its position, in order, and fans every row out before the next one.
//     NOTIFY and local writes only wake it; the journal is the inventory, so a
//     lost notification delays delivery but cannot drop it.
//  3. A fenced replay-to-live transition. A reconnecting client holds back live
//     frames (bounded) while the replay covers (cursor, fence]; the fence is the
//     released position read atomically with the gate installation.
//
// Retention, known gaps and unreadable anchors still end in an explicit
// PB_RESYNC_REQUIRED. A stalled journal insert delays live delivery for every
// client until it ends; the stall is logged but not bypassed, because bypassing
// it would reintroduce the lost-event window.
const (
	realtimeFrontierBatch       = 100
	realtimeFrontierIdlePoll    = 500 * time.Millisecond
	realtimeFrontierBlockedPoll = 20 * time.Millisecond
	// A writer waits this long for its own row to be released so local clients
	// still see the event before the API call returns. It does not wait while
	// the release loop is held by an unresolved transaction.
	realtimeFrontierWriteWait = 2 * time.Second
	realtimeFrontierStalled   = 500 * time.Millisecond
	realtimeFrontierStallWarn = 5 * time.Second
	// After this many consecutive errors the release is reported as failing and
	// writers stop waiting for it. The loop itself never gives up.
	realtimeFrontierFailingErrors = 20
	realtimeFrontierErrorStep     = 50 * time.Millisecond
	realtimeFrontierMaxBackoff    = time.Second
	realtimeGateMaxHold           = 10 * time.Second
	// A journal insert holds the release of later rows until it ends; bound it.
	realtimeJournalInsertTimeout = 15 * time.Second

	realtimeClientGateKey = "pbRealtimeClientGate"
)

var realtimeFrontiers sync.Map // *subscriptions.Broker -> *realtimeFrontier

func realtimeFrontierFor(app core.App) *realtimeFrontier {
	if v, ok := realtimeFrontiers.Load(app.SubscriptionsBroker()); ok {
		return v.(*realtimeFrontier)
	}
	return nil
}

type realtimeFrontierRow struct {
	realtimeReplayStoredEvent
	Resolved    bool   `db:"resolved"`
	CreatedText string `db:"created_text"`
}

type realtimeFrontier struct {
	app core.App

	mu sync.Mutex // guards pos, posText and advanced
	// ruxbase: held for a whole fan-out batch; writers never take it, so their
	// bounded wait for a release is not extended by a slow delivery.
	batchMu  sync.Mutex
	pos      realtimeJournalKey
	posText  RealtimeJournalPosition // pos as the qualification observer renders it
	advanced chan struct{}

	startMu sync.Mutex
	inited  bool
	running bool
	done    chan struct{}
	loop    sync.WaitGroup // the release loop, so stop can wait before the database is cleared

	wakeCh  chan struct{}
	stalled atomic.Bool

	// journal id -> what this node knows about a row it wrote itself. Rows of
	// other writers are recovered directly from the transactional journal.
	local sync.Map
	// number of local entries that still hold a record clone
	cloneCount atomic.Int64

	stats realtimeFrontierStats

	readFailSince time.Time // only the release loop reads or writes it
	readFault     atomic.Pointer[func() error]

	gapMu       sync.Mutex
	pendingGaps map[string]time.Time // collection -> time of the failure whose gap could not be persisted
}

// pendGap remembers a replay gap that could not be written (the database was unavailable).
func (f *realtimeFrontier) pendGap(collection string, at time.Time) {
	f.gapMu.Lock()
	defer f.gapMu.Unlock()
	if f.pendingGaps == nil {
		f.pendingGaps = map[string]time.Time{}
	}
	if old, ok := f.pendingGaps[collection]; !ok || at.After(old) {
		f.pendingGaps[collection] = at
	}
	f.wake()
}

func (f *realtimeFrontier) hasPendingGap(collections []any, since time.Time) bool {
	f.gapMu.Lock()
	defer f.gapMu.Unlock()
	for _, c := range collections {
		if id, ok := c.(string); ok {
			if at, found := f.pendingGaps[id]; found && !at.Before(since) {
				return true
			}
		}
	}
	return false
}

// flushGaps persists the pending gaps; the ones that still fail stay pending.
func (f *realtimeFrontier) flushGaps() {
	f.gapMu.Lock()
	pending := make(map[string]time.Time, len(f.pendingGaps))
	for k, v := range f.pendingGaps {
		pending[k] = v
	}
	f.gapMu.Unlock()
	for collection, at := range pending {
		if realtimeInsertReplayGap(f.app, collection, at) == nil {
			f.gapMu.Lock()
			if f.pendingGaps[collection].Equal(at) {
				delete(f.pendingGaps, collection)
			}
			f.gapMu.Unlock()
		}
	}
}

func (f *realtimeFrontier) hasGaps() bool {
	f.gapMu.Lock()
	defer f.gapMu.Unlock()
	return len(f.pendingGaps) > 0
}

// realtimeFrontierStats are cheap cumulative counters for local diagnostics.
type realtimeFrontierStats struct {
	// blockedPolls counts loop turns that found rows beyond the horizon; errors counts loop errors.
	blockedPolls, errors                           atomic.Int64
	lastError                                      atomic.Value // string
	steps, emptySteps, rows, maxBatch              atomic.Int64
	horizonNs, rowsNs, loadNs, prepareNs, fanoutNs atomic.Int64
}

// realtimeLocalOp is the node-local context of a journal row written here.
type realtimeLocalOp struct {
	// rec is the record exactly as the mutation produced it, so a create/update
	// followed quickly by further changes still emits its own state.
	rec atomic.Pointer[core.Record]
	// deleteKey is the dry-cache key of the pre-authorized messages of a delete.
	deleteKey string
	at        time.Time
}

const (
	realtimeFrontierMaxClones = 50000
	realtimeFrontierCloneTTL  = time.Minute
	realtimeFrontierLocalTTL  = 10 * time.Minute
	// realtimeFrontierReadRetry bounds how long a batch whose records cannot be read is retried.
	realtimeFrontierReadRetry = 30 * time.Second
)

// registerLocal records a row this node is about to insert. The record clone is
// bounded: past the limit the release reads the current record instead.
func (f *realtimeFrontier) registerLocal(journalID string, rec *core.Record, deleteKey string) {
	op := &realtimeLocalOp{deleteKey: deleteKey, at: time.Now()}
	if rec != nil && f.cloneCount.Load() < realtimeFrontierMaxClones {
		f.cloneCount.Add(1)
		op.rec.Store(rec.Clone())
	}
	// Concurrent post-commit discovery can name the same captured row.
	// Replacement must release the previous clone's accounting as well.
	if old, replaced := f.local.Swap(journalID, op); replaced && old.(*realtimeLocalOp).rec.Load() != nil {
		f.cloneCount.Add(-1)
	}
}

func (f *realtimeFrontier) takeLocal(journalID string) *realtimeLocalOp {
	v, ok := f.local.LoadAndDelete(journalID)
	if !ok {
		return nil
	}
	op := v.(*realtimeLocalOp)
	if op.rec.Load() != nil {
		f.cloneCount.Add(-1)
	}
	return op
}

// restoreLocal puts back the context of a row whose release was postponed.
func (f *realtimeFrontier) restoreLocal(journalID string, op *realtimeLocalOp) {
	if op.rec.Load() != nil {
		f.cloneCount.Add(1)
	}
	f.local.Store(journalID, op)
}

// holdUnreadable reports whether the release must wait: the collections or the records of the batch
// could not be read (a database interruption), which is not the same as "deleted". The position stays
// where it is and the same rows are retried, so that no row is skipped without being delivered. The
// wait is bounded: after realtimeFrontierReadRetry the rows are skipped with a recorded replay gap
// (an explicit resynchronization for any client that resumes), so that a read that can never succeed
// cannot hold the delivery of the whole node.
func (f *realtimeFrontier) holdUnreadable(err error) bool {
	if err == nil {
		// Success in just one read phase must not restart the retry budget.
		// Reset only after the entire batch has been handled.
		return false
	}
	if f.readFailSince.IsZero() {
		f.readFailSince = time.Now()
	}
	if time.Since(f.readFailSince) >= realtimeFrontierReadRetry {
		return false
	}
	f.app.Logger().Debug("Realtime release postponed: the rows could not be read", slog.String("error", err.Error()))
	return true
}

// sweepLocal bounds the memory of rows that were never released here.
func (f *realtimeFrontier) sweepLocal() {
	now := time.Now()
	f.local.Range(func(k, v any) bool {
		op := v.(*realtimeLocalOp)
		if rec := op.rec.Load(); rec != nil && now.Sub(op.at) > realtimeFrontierCloneTTL && op.rec.CompareAndSwap(rec, nil) {
			f.cloneCount.Add(-1)
		}
		if now.Sub(op.at) > realtimeFrontierLocalTTL {
			f.takeLocal(k.(string))
		}
		return true
	})
}

func bindRealtimeFrontier(app core.App) *realtimeFrontier {
	f := &realtimeFrontier{
		app:      app,
		advanced: make(chan struct{}),
		wakeCh:   make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	realtimeFrontiers.Store(app.SubscriptionsBroker(), f)
	// Start before any client or writer so the released position precedes every row it must deliver.
	if err := f.ensure(); err != nil {
		app.Logger().Warn("Realtime release not started, retrying", slog.String("error", err.Error()))
		f.startWhenReady()
	}
	app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		f.stop()
		realtimeFrontiers.Delete(app.SubscriptionsBroker())
		return e.Next()
	})
	return f
}

// startWhenReady retries a failed start until it succeeds or the frontier stops.
// Rows released before the start are never delivered live, so the clients
// connected by then are disconnected to make them reload.
func (f *realtimeFrontier) startWhenReady() {
	f.stalled.Store(true) // writers don't wait for a release that isn't running
	f.loop.Add(1)
	go func() {
		defer f.loop.Done()
		for attempt := 1; ; attempt++ {
			f.backoff(min(time.Duration(attempt)*realtimeFrontierErrorStep, realtimeFrontierMaxBackoff))
			select {
			case <-f.done:
				return
			default:
			}
			if err := f.ensure(); err != nil {
				f.app.Logger().Debug("Realtime release start postponed", slog.String("error", err.Error()))
				continue
			}
			realtimeDiscardClients(f.app)
			return
		}
	}()
}

// stop ends the release loop and waits (bounded) for it, so that it never
// touches the database handles the application clears right after termination.
func (f *realtimeFrontier) stop() {
	f.startMu.Lock()
	select {
	case <-f.done:
	default:
		close(f.done)
	}
	f.startMu.Unlock()

	exited := make(chan struct{})
	go func() {
		f.loop.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
	}
}

func (f *realtimeFrontier) wake() {
	select {
	case f.wakeCh <- struct{}{}:
	default:
	}
}

// ensure initializes the released position (once) and starts the release loop.
// It must run before the first journal row it is expected to deliver is inserted
// or notified; rows already released before initialization are never delivered live.
func (f *realtimeFrontier) ensure() error {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	select {
	case <-f.done:
		return errors.New("realtime frontier stopped")
	default:
	}
	if !f.inited {
		// Materialize the first bounded cohort before serving legacy
		// timestamp recovery; direct SQL may predate API/router binding.
		if _, err := realtimeObserveCapturedCommits(f.app); err != nil {
			return err
		}
		pos, posText, err := f.currentEndPosition()
		if err != nil {
			return err
		}
		f.mu.Lock()
		f.pos, f.posText = pos, posText
		f.mu.Unlock()
		f.inited = true
	}
	if !f.running {
		f.running = true
		f.loop.Add(1)
		go f.run()
	}
	return nil
}

// currentEndPosition is the greatest resolved hooks row (zero key if none), also
// rendered the way the qualification observer does. Each source is bounded by its
// own newest-first probe below the horizon, so the read never sorts the whole
// retained journal; the greatest of the two probes is the greatest retained row.
func (f *realtimeFrontier) currentEndPosition() (realtimeJournalKey, RealtimeJournalPosition, error) {
	db := f.app.ConcurrentDB()
	if db == nil {
		return realtimeJournalKey{}, RealtimeJournalPosition{Empty: true}, errors.New("app database is closed")
	}
	horizon, _, err := realtimeJournalHorizons(db)
	if err != nil {
		return realtimeJournalKey{}, RealtimeJournalPosition{Empty: true}, err
	}
	var rows []struct {
		realtimeJournalAnchor
		CreatedText string `db:"created_text"`
	}
	err = db.NewQuery(`
		SELECT [[id]], [[created]], [[commit_xid]]::text AS [[xid_text]], [[created]]::text AS [[created_text]]
		FROM (
		 (SELECT id,created,commit_xid FROM {{_realtime_events}}
		  WHERE source={:source} AND commit_xid < {:horizon}::text::xid8
		  ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1)
		 UNION ALL
		 (SELECT pruned_id,pruned_created,pruned_xid FROM {{_realtime_replay_gaps}}
		  WHERE pruned_id<>'' AND pruned_xid < {:horizon}::text::xid8
		  ORDER BY pruned_xid DESC, pruned_created DESC, pruned_id COLLATE "C" DESC LIMIT 1)
		) AS retained_positions
		ORDER BY [[commit_xid]] DESC, [[created]] DESC, [[id]] COLLATE "C" DESC
		LIMIT 1
	`).Bind(map[string]any{"source": realtimeSourceHooks, "horizon": horizon}).All(&rows)
	if err != nil || len(rows) == 0 {
		return realtimeJournalKey{}, RealtimeJournalPosition{Empty: true}, err
	}
	r := rows[0]
	return r.key(), RealtimeJournalPosition{Created: r.CreatedText, ID: r.Id, Xid: r.Xid}, nil
}

func (f *realtimeFrontier) position() realtimeJournalKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pos
}

// waitReleased waits until the row is released (or already was). It reports whether it was.
func (f *realtimeFrontier) waitReleased(key realtimeJournalKey, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		f.mu.Lock()
		released := !key.after(f.pos)
		ch := f.advanced
		f.mu.Unlock()
		if released {
			return true
		}
		select {
		case <-ch:
		case <-timer.C:
			return false
		case <-f.done:
			return false
		}
	}
}

// publish wakes the release loop for a row this node just inserted.
func (f *realtimeFrontier) publish(a realtimeJournalAnchor) {
	f.wake()
	if f.stalled.Load() {
		return
	}
	f.waitReleased(a.key(), realtimeFrontierWriteWait)
}

func (f *realtimeFrontier) run() {
	defer f.loop.Done()
	defer func() {
		f.startMu.Lock()
		f.running = false
		f.startMu.Unlock()
	}()
	var blockedSince time.Time
	var lastWarn time.Time
	lastSweep := time.Now()
	var lastCaptureObservation time.Time
	captureMore := false
	errCount := 0
	var failingSince time.Time
	for {
		if time.Since(lastSweep) > realtimeFrontierCloneTTL/2 {
			lastSweep = time.Now()
			f.sweepLocal()
		}
		select {
		case <-f.done:
			return
		default:
		}
		if f.app.ConcurrentDB() == nil {
			return
		}
		if f.hasGaps() {
			f.flushGaps()
		}
		wait := realtimeFrontierIdlePoll
		if f.hasGaps() {
			wait = realtimeFrontierBlockedPoll * 5
		}
		if f.app.SubscriptionsBroker().TotalClients() == 0 && !f.hasGaps() {
			wait = 4 * realtimeFrontierIdlePoll
		}
		// Discovery is per node at the existing idle cadence, even while the
		// horizon is blocked and its separate release loop polls more often.
		if captureMore || time.Since(lastCaptureObservation) >= realtimeFrontierIdlePoll {
			more, err := realtimeObserveCapturedCommits(f.app)
			if err != nil {
				f.stats.errors.Add(1)
				f.app.Cluster().AddRealtimeFailure()
				f.app.Logger().Debug("Realtime capture observation postponed", slog.String("error", err.Error()))
			}
			// The row itself is already durable. Pending observations are
			// included conservatively by timestamp recovery; exact delivery
			// continues through its existing read/authorization failure checks.
			captureMore = err == nil && more
			lastCaptureObservation = time.Now()
		}
		if realtimeFromReplication(f.app) {
			// The replication pipeline owns live delivery; keep the position.
			if captureMore {
				continue
			}
			f.sleep(wait)
			continue
		}
		released, more, blocked, err := f.step()
		if err != nil {
			// The position is kept: the rows are delivered once reads work again,
			// and history pruned meanwhile ends in PB_RESYNC_REQUIRED.
			errCount++
			if failingSince.IsZero() {
				failingSince = time.Now()
			}
			f.stats.errors.Add(1)
			f.stats.lastError.Store(err.Error())
			if errCount == realtimeFrontierFailingErrors {
				f.stalled.Store(true)
				f.app.Logger().Warn("Realtime release is failing, retrying", slog.String("error", err.Error()))
			}
			// local writes and notifications must not shorten the backoff
			f.backoff(min(time.Duration(errCount)*realtimeFrontierErrorStep, realtimeFrontierMaxBackoff))
			continue
		}
		if errCount >= realtimeFrontierFailingErrors {
			f.app.Logger().Info("Realtime release recovered", slog.Int64("failedMs", time.Since(failingSince).Milliseconds()))
		}
		errCount = 0
		failingSince = time.Time{}
		if released && more {
			blockedSince = time.Time{}
			f.stalled.Store(false)
			continue
		}
		if released {
			blockedSince = time.Time{}
			f.stalled.Store(false)
		}
		if blocked {
			f.stats.blockedPolls.Add(1)
			if blockedSince.IsZero() {
				blockedSince = time.Now()
			}
			f.stalled.Store(time.Since(blockedSince) > realtimeFrontierStalled)
			if time.Since(blockedSince) > realtimeFrontierStallWarn && time.Since(lastWarn) > 30*time.Second {
				lastWarn = time.Now()
				f.app.Cluster().AddRealtimeFailure()
				realtimeWarnStalled(f.app, time.Since(blockedSince))
			}
			wait = realtimeFrontierBlockedPoll
		} else {
			blockedSince = time.Time{}
			f.stalled.Store(false)
		}
		if captureMore {
			continue
		}
		f.sleep(wait)
	}
}

// realtimeWarnStalled logs that live delivery is held by an unresolved journal write. The duration is
// logged as milliseconds: the log writer cannot persist a time.Duration attribute, and a batch with one
// would be dropped with every other entry in it.
func realtimeWarnStalled(app core.App, held time.Duration) {
	app.Logger().Warn("Realtime delivery is held by an unresolved write transaction", slog.Int64("heldMs", held.Milliseconds()))
}

func (f *realtimeFrontier) sleep(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-f.wakeCh:
	case <-timer.C:
	case <-f.done:
	}
}

// backoff waits after an error, ignoring wake-ups.
func (f *realtimeFrontier) backoff(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-f.done:
	}
}

// step releases the resolved prefix of the rows after the position.
func (f *realtimeFrontier) step() (released, more, blocked bool, err error) {
	db := f.app.ConcurrentDB()
	if db == nil {
		return false, false, false, errors.New("app database is closed")
	}
	if f.app.SubscriptionsBroker().TotalClients() == 0 {
		// Nobody to deliver to: rows resolved before the next client connects are history for it.
		end, endText, endErr := f.currentEndPosition()
		if endErr != nil {
			return false, false, false, endErr
		}
		if f.app.SubscriptionsBroker().TotalClients() == 0 {
			f.mu.Lock()
			f.readFailSince = time.Time{} // no connection is waiting for this batch
			if end.after(f.pos) {
				f.pos, f.posText = end, endText
				close(f.advanced)
				f.advanced = make(chan struct{})
			}
			f.mu.Unlock()
			return false, false, false, nil
		}
	}
	pos := f.position()
	var rows []realtimeFrontierRow
	// The horizon is read in its own statement, before the rows: every
	// transaction that is not in flight at that moment is visible to the next one.
	t0 := time.Now()
	horizon, xmax, err := realtimeJournalHorizons(db)
	if err != nil {
		return false, false, false, err
	}
	f.stats.steps.Add(1)
	f.stats.horizonNs.Add(int64(time.Since(t0)))
	t1 := time.Now()
	params := pos.params()
	params["source"] = realtimeSourceHooks
	params["limit"] = realtimeFrontierBatch
	params["horizon"] = horizon
	params["xmax"] = xmax
	err = db.NewQuery(`
		SELECT [[id]], [[created]], [[commit_xid]]::text AS [[xid_text]], [[op]], [[collection_id]], [[record_id]],
			CASE WHEN [[commit_xid]] < {:horizon}::text::xid8 THEN coalesce([[snapshot]]::text, '') ELSE '' END AS [[snapshot]],
			([[commit_xid]] < {:horizon}::text::xid8) AS [[resolved]], [[created]]::text AS [[created_text]]
		FROM {{_realtime_events}}
		WHERE [[source]] = {:source} AND [[commit_xid]] < {:xmax}::text::xid8
			AND ` + realtimeJournalKeySQL + ` > ({:kx}::text::xid8, {:kc}, {:ki})
		ORDER BY [[commit_xid]], [[created]], [[id]] COLLATE "C"
		LIMIT {:limit}
	`).Bind(params).All(&rows)
	if err != nil {
		return false, false, false, err
	}
	if err := f.checkPrunedHistory(pos); err != nil {
		return false, false, false, err
	}
	f.stats.rowsNs.Add(int64(time.Since(t1)))
	ready := make([]realtimeReplayStoredEvent, 0, len(rows))
	var lastText string // created text of the last released row, the only one the position keeps
	for _, row := range rows {
		if !row.Resolved {
			blocked = true
			break
		}
		ready = append(ready, row.realtimeReplayStoredEvent)
		lastText = row.CreatedText
	}
	if len(ready) == 0 {
		f.stats.emptySteps.Add(1)
		return false, false, blocked, nil
	}
	f.stats.rows.Add(int64(len(ready)))
	for {
		m := f.stats.maxBatch.Load()
		if int64(len(ready)) <= m || f.stats.maxBatch.CompareAndSwap(m, int64(len(ready))) {
			break
		}
	}
	t2 := time.Now()

	cols := make(map[string]*core.Collection)
	checked := make(map[string]struct{})
	collectionErrors := make(map[string]error)
	var readErr error
	for _, ev := range ready {
		if _, ok := checked[ev.CollectionId]; ok {
			continue
		}
		checked[ev.CollectionId] = struct{}{}
		col, cerr := f.app.FindCachedCollectionByNameOrId(ev.CollectionId)
		switch {
		case cerr == nil && col != nil:
			cols[ev.CollectionId] = col
		case cerr != nil && !errors.Is(cerr, sql.ErrNoRows):
			readErr = cerr // not "the collection was deleted": the lookup itself failed
			collectionErrors[ev.CollectionId] = cerr
		}
	}
	if f.holdUnreadable(readErr) {
		return false, false, true, nil
	}
	// Rows this node wrote carry their own record; the others are read back.
	ops := make(map[string]*realtimeLocalOp, len(ready))
	var remote []realtimeReplayStoredEvent
	for _, ev := range ready {
		op := f.takeLocal(ev.Id)
		if op != nil {
			ops[ev.Id] = op
		}
		if op == nil || (ev.Op != "delete" && op.rec.Load() == nil) {
			remote = append(remote, ev)
		}
	}
	loaded, loadErr := f.loadRecords(cols, remote)
	var repeated map[realtimeDeleteTarget]bool
	if loadErr == nil {
		repeated, loadErr = realtimeRepeatedDeletes(db, ready)
	}
	if f.holdUnreadable(loadErr) {
		for id, op := range ops { // the rows are retried: give their local context back
			f.restoreLocal(id, op)
		}
		return false, false, true, nil
	}
	f.stats.loadNs.Add(int64(time.Since(t2)))
	t3 := time.Now()

	// Prepare in journal order, then fan the whole batch out at once: clients are
	// processed in parallel and each one sees the rows in order. batchMu is held
	// until the batch is done so that the observer boundary never lands inside a
	// half-delivered batch.
	deliveries := make([]realtimeClientDelivery, 0, len(ready))
	for _, ev := range ready {
		if d := f.prepare(ev, ops[ev.Id], cols, loaded, collectionErrors[ev.CollectionId], loadErr, repeated[realtimeDeleteTargetOf(ev)]); d.commit != nil {
			deliveries = append(deliveries, d)
		}
	}
	f.stats.prepareNs.Add(int64(time.Since(t3)))
	select {
	case <-f.done:
		return false, false, blocked, nil
	default:
	}
	last := ready[len(ready)-1]
	t4 := time.Now()
	f.batchMu.Lock()
	defer f.batchMu.Unlock()
	if readErr != nil || loadErr != nil {
		// The retry budget expired. prepare recorded the affected replay gaps.
		// Never let an existing connection advance past a batch we could not
		// read. Close it so it resumes from its last parsed cursor. We cannot
		// safely narrow the affected subscriptions using a failed database read.
		realtimeDiscardClients(f.app)
	}
	if err := realtimeFanOut(f.app, deliveries, true); err != nil {
		f.app.Logger().Debug("Realtime fan-out failed", slog.String("error", err.Error()))
	}
	f.stats.fanoutNs.Add(int64(time.Since(t4)))
	f.mu.Lock()
	f.pos = last.key()
	f.readFailSince = time.Time{} // next batch gets its own bounded retry budget
	f.posText = RealtimeJournalPosition{Created: lastText, ID: last.Id, Xid: last.Xid}
	close(f.advanced)
	f.advanced = make(chan struct{})
	f.mu.Unlock()
	// A full batch means there may be more rows; otherwise a write wakes the loop.
	return true, len(ready) >= realtimeFrontierBatch, blocked, nil
}

// SetRealtimeFrontierReadFault makes the record reads of the node's ordered release fail while fn
// returns an error. It exists for the tests that interrupt the database.
func SetRealtimeFrontierReadFault(app core.App, fn func() error) {
	if f := realtimeFrontierFor(app); f != nil {
		if fn == nil {
			f.readFault.Store(nil)
		} else {
			f.readFault.Store(&fn)
		}
	}
}

func (f *realtimeFrontier) loadRecords(cols map[string]*core.Collection, events []realtimeReplayStoredEvent) (map[string]map[string]realtimeStoredRecord, error) {
	var err error
	for attempt := 1; attempt <= 4; attempt++ {
		var loaded map[string]map[string]realtimeStoredRecord
		err = nil
		if fault := f.readFault.Load(); fault != nil && len(events) > 0 {
			err = (*fault)()
		}
		if err == nil {
			loaded, err = realtimeBatchLoadRecords(f.app, cols, events)
		}
		if err == nil {
			return loaded, nil
		}
		select {
		case <-f.done:
			return nil, err
		case <-time.After(time.Duration(attempt) * 50 * time.Millisecond):
		}
	}
	return nil, err
}

// ruxbase: realtimeContentAccessCheck extends an access check of the current row to the content that
// is sent: when the row differs from the captured snapshot, the snapshot has to pass the rules too.
// The row is compared after every check, because it can change between two subscribers of one event.
func realtimeContentAccessCheck(app core.App, snapshot string, current realtimeAccessCheck) realtimeAccessCheck {
	return func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		allowed, err := current(record, requestInfo, rule)
		if err != nil || !allowed || snapshot == "" || realtimeAllowsAnyContent(record, requestInfo, rule) {
			return allowed, err
		}
		return realtimeSentContentAccess(app, record, snapshot, requestInfo, rule)
	}
}

// ruxbase: realtimeCommittedContentAccessCheck is realtimeContentAccessCheck for
// content read after its commit. When the rule query judged the very row version
// that holds that content, its decision is enough. A transaction can keep one
// version number across several contents, so it must not be used inside one.
func realtimeCommittedContentAccessCheck(app core.App, snapshot string, current realtimeAccessCheck) realtimeAccessCheck {
	var once sync.Once
	var sent string // the row version with the sent content

	return func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		if snapshot == "" || realtimeAllowsAnyContent(record, requestInfo, rule) {
			return current(record, requestInfo, rule)
		}

		once.Do(func() { sent = realtimeContentVersion(app, record.Collection(), record.Id, snapshot) })

		var judged string
		requestInfo.RowVersionSink = &judged
		allowed, err := current(record, requestInfo, rule)
		requestInfo.RowVersionSink = nil
		if err != nil || !allowed {
			return allowed, err
		}
		// a client filter is checked by its own query, possibly of a newer row
		if sent != "" && judged == sent && requestInfo.Query[search.FilterQueryParam] == "" {
			return true, nil
		}
		return realtimeSentContentAccess(app, record, snapshot, requestInfo, rule)
	}
}

// ruxbase: realtimeContentVersion returns the version of the row if it has the
// content of the snapshot, and "" otherwise.
func realtimeContentVersion(app core.App, collection *core.Collection, id, snapshot string) string {
	var row struct {
		Version  string `db:"version"`
		Snapshot string `db:"snapshot"`
	}
	err := app.ConcurrentDB().
		NewQuery("SELECT [[t.xmin]]::text AS [[version]], to_jsonb([[t]].*)::text AS [[snapshot]] FROM {{" +
			inflector.Columnify(collection.Name) + "}} [[t]] WHERE [[t.id]] = {:id}").
		Bind(dbx.Params{"id": id}).
		One(&row)
	if err != nil || row.Snapshot != snapshot {
		return ""
	}
	return row.Version
}

// ruxbase: realtimeSentContentAccess judges the content that is sent, the row
// may have changed since it was read.
func realtimeSentContentAccess(app core.App, record *core.Record, snapshot string, requestInfo *core.RequestInfo, rule *string) (bool, error) {
	allowed, err := realtimeCheckRecordSnapshotAccess(app, record, snapshot, requestInfo, rule)
	if err == nil && allowed && rule != nil && !requestInfo.HasSuperuserAuth() {
		// ruxbase: an older content that names a removed row would be judged as
		// null; the event of that removal follows, so it is skipped
		dangling, err := realtimeDanglingRelation(app, record.Collection(), snapshot, *rule)
		if err != nil {
			return false, err // never "allowed" with an error
		}
		if !dangling {
			return true, nil
		}
		stored, exists, err := realtimeStoredSnapshot(app, record.Collection(), record.Id)
		return exists && stored == snapshot, err
	}
	if err == nil && (allowed || !realtimeUsesBackRelation(requestInfo, rule)) {
		return allowed, nil
	}
	// ruxbase: see above, also for the captures that lost related data
	// back relations do not resolve against a snapshot: an unchanged row was
	// already authorized by the caller
	stored, storedErr := realtimeRecordSnapshot(app, record.Collection(), record.Id)
	if storedErr != nil && !errors.Is(storedErr, sql.ErrNoRows) {
		return false, errors.Join(err, storedErr) // a failed read is not a denial
	}
	if storedErr == nil && stored == snapshot {
		return true, nil
	}
	return allowed, err
}

// ruxbase: realtimeAllowsAnyContent reports whether no content of the record can be excluded for the
// subscriber, so that checking the current row is enough.
func realtimeAllowsAnyContent(record *core.Record, requestInfo *core.RequestInfo, rule *string) bool {
	if requestInfo.HasSuperuserAuth() {
		return true
	}
	return rule != nil && *rule == "" && requestInfo.Query[search.FilterQueryParam] == "" &&
		!record.Collection().IsTenantScoped()
}

func realtimeUsesBackRelation(requestInfo *core.RequestInfo, rule *string) bool {
	const marker = "_via_"
	return (rule != nil && strings.Contains(*rule, marker)) || strings.Contains(requestInfo.Query[search.FilterQueryParam], marker)
}

// ruxbase: realtimeStoredRecord is a record together with the stored row it was
// built from, so that the content can be authorized exactly as it is sent.
type realtimeStoredRecord struct {
	record   *core.Record
	snapshot string
}

// realtimeStoredRecords loads the current rows of the ids (missing rows are omitted).
func realtimeStoredRecords(app core.App, collection *core.Collection, ids []string) (map[string]realtimeStoredRecord, error) {
	values := make([]any, len(ids))
	for i, id := range ids {
		values[i] = id
	}
	var rows []struct {
		Id       string `db:"id"`
		Snapshot string `db:"snapshot"`
	}
	err := app.ConcurrentDB().
		Select("t.id", "to_jsonb([[t]].*)::text AS [[snapshot]]").
		From(collection.Name + " t").
		Where(dbx.In("t.id", values...)).
		All(&rows)
	if err != nil {
		return nil, err
	}
	records := make(map[string]realtimeStoredRecord, len(rows))
	for _, row := range rows {
		record, err := realtimeCapturedRecord(collection, row.Snapshot)
		if err != nil {
			return nil, err
		}
		records[row.Id] = realtimeStoredRecord{record: record, snapshot: row.Snapshot}
	}
	return records, nil
}

// prepare returns the delivery of one released row (nil when there is nothing to
// deliver). A row that cannot be delivered because the database failed is
// recorded as a replay gap so a later reconnect from an older cursor requires a
// resync instead of silently skipping it.
func (f *realtimeFrontier) prepare(ev realtimeReplayStoredEvent, op *realtimeLocalOp, cols map[string]*core.Collection, loaded map[string]map[string]realtimeStoredRecord, collectionErr, loadErr error, repeatedDelete bool) realtimeClientDelivery {
	col := cols[ev.CollectionId]
	cursor := ev.cursor()
	order := ev.key()
	orderPtr := &order
	gap := func(reason string, err error) {
		f.app.Cluster().AddRealtimeFailure()
		realtimeRecordReplayGap(f.app, ev.CollectionId)
		attrs := []any{slog.String("operation", ev.Op), slog.String("reason", reason)}
		if err != nil {
			attrs = append(attrs, slog.String("error", err.Error()))
		}
		f.app.Logger().Warn("Realtime frontier could not deliver a journal row", attrs...)
	}

	// An unreadable collection is not a deleted collection, for any operation.
	if collectionErr != nil {
		gap("collection", collectionErr)
		return realtimeClientDelivery{}
	}

	switch ev.Op {
	case "create", "update":
		if col == nil {
			return realtimeClientDelivery{} // the collection was deleted
		}
		var rec *core.Record
		if op != nil {
			rec = op.rec.Load()
		}
		// ruxbase: current-only content is built from the captured row, the local
		// record can differ from it
		haveLocalSnapshot := rec != nil && !realtimeSendsCurrentContent(f.app, col)
		if rec == nil {
			if loadErr != nil {
				gap("load", loadErr)
				return realtimeClientDelivery{}
			}
			stored := loaded[col.Id][ev.RecordId]
			rec = stored.record
			if ev.Snapshot == "" {
				// ruxbase: authorize the loaded row, not the one found at delivery
				ev.Snapshot = stored.snapshot
			}
		}
		if ev.Snapshot != "" && !haveLocalSnapshot {
			// Preserve each mutation's payload across writer loss. Authorization
			// still queries current state at delivery, through the existing path.
			var err error
			rec, err = realtimeCapturedRecord(col, ev.Snapshot)
			if err != nil {
				gap("snapshot", err)
				return realtimeClientDelivery{}
			}
		}
		if rec == nil {
			return realtimeClientDelivery{} // legacy identifier-only event; delete follows
		}
		if ev.Op == "update" && col.IsAuth() {
			if err := realtimeUpdateClientsAuth(f.app, rec); err != nil {
				f.app.Logger().Debug("Failed to update clients auth", slog.String("error", err.Error()))
			}
		}
		// ruxbase: col was loaded for this batch, no further lookup is needed
		rec = realtimeBindRecord(rec, col)
		snapshot := ev.Snapshot
		if haveLocalSnapshot {
			snapshot = "" // not what the record was built from
		}
		d, err := realtimeBoundRecordDeliverer(f.app, ev.Op, getDryCacheKey(ev.Op, rec), rec, true, false, realtimeCommittedContentAccessCheck(f.app, ev.Snapshot, func(r *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
			return realtimeCheckRecordAccess(f.app, r, info, rule)
		}), cursor, orderPtr, realtimeJournalTransaction(orderPtr), nil, snapshot)
		if err != nil {
			f.app.Logger().Debug("Failed to prepare record mutation", slog.String("operation", ev.Op), slog.String("id", rec.Id), slog.String("error", err.Error()))
		}
		return d
	case "delete":
		if col == nil {
			return realtimeClientDelivery{}
		}
		// The delete hook prepares this cache before source SQL executes.
		// Derive its key from the durable event, so journal release cannot
		// outrun a separate post-commit metadata registration.
		if op == nil {
			op = &realtimeLocalOp{deleteKey: "delete/" + col.Name + "/" + ev.RecordId + "/" + ev.Xid} // ruxbase
		}
		var snapshot realtimeClientDelivery
		haveSnapshot := false
		var snapshotErr error
		if ev.Snapshot != "" {
			snapshot, snapshotErr = realtimeDeletedSnapshotDelivery(f.app, col, ev.Snapshot, cursor, orderPtr, realtimeJournalTransaction(orderPtr))
			haveSnapshot = snapshotErr == nil
		}
		// Without the snapshot, clients that have no prepared messages miss the
		// delete: make them resynchronize when they resume.
		if !haveSnapshot {
			gap("snapshot", snapshotErr)
		}
		if op != nil && op.deleteKey != "" {
			// The origin node authorized these messages before the delete for the clients it had then.
			// A client that connected after that moment has none: it is served from the snapshot, so a
			// delete is never lost to a client that subscribed while the row was being released.
			dry := realtimeDryCacheDelivery(f.app, op.deleteKey, cursor, orderPtr)
			if !haveSnapshot {
				return dry
			}
			if repeatedDelete {
				return realtimeClientDelivery{
					prepare: snapshot.prepare,
					commit: func(client subscriptions.Client, frames []realtimeFrame) {
						snapshot.commit(client, frames)
						realtimeTakeDryCache(client, op.deleteKey)
					},
				}
			}
			return realtimeClientDelivery{
				prepare: func(client subscriptions.Client) []realtimeFrame {
					if _, held := client.Get(op.deleteKey).([]realtimePendingDelivery); held {
						return nil
					}
					return snapshot.prepare(client)
				},
				commit: func(client subscriptions.Client, frames []realtimeFrame) {
					if _, held := client.Get(op.deleteKey).([]realtimePendingDelivery); held {
						dry.commit(client, nil)
						return
					}
					snapshot.commit(client, frames)
					dry.commit(client, nil) // ruxbase: drops the marker of a transaction that deleted the id twice
				},
			}
		}
		if !haveSnapshot {
			return realtimeClientDelivery{}
		}
		return snapshot
	}
	return realtimeClientDelivery{}
}

// realtimeGate holds back the live frames of a reconnecting client until its
// replay (which covers everything up to fence) has been queued.
type realtimeGate struct {
	mu         sync.Mutex
	holding    bool
	deadline   time.Time
	held       []realtimePendingDelivery
	frontier   *realtimeFrontier
	fence      realtimeJournalKey
	fencePos   RealtimeJournalPosition // the same row for the qualification observer
	fenceReady bool
}

// realtimeBeginGate installs a gate on the client. The caller must then
// subscribe and call setFence, in that order: a live frame is only held for a
// client that is subscribed, so the fence has to be read after the subscription
// is visible to the release loop. A row released before the subscription was
// registered is resolved before the fence is read, so the replay covers it; a
// row resolved after the fence is held by the gate and delivered after the replay.
func realtimeBeginGate(app core.App, client subscriptions.Client) (*realtimeGate, error) {
	f := realtimeFrontierFor(app)
	if f == nil {
		return nil, errors.New("realtime frontier is not bound")
	}
	if err := f.ensure(); err != nil {
		return nil, err
	}
	g := &realtimeGate{holding: true, deadline: time.Now().Add(realtimeGateMaxHold), frontier: f}
	client.Set(realtimeClientGateKey, g)
	return g, nil
}

// setFence reads the replay fence: the greatest resolved journal row. Replay
// covers everything up to it from the journal itself, so it does not depend on
// how far the release loop is. A row at or before the fence that the loop
// releases meanwhile is held too and suppressed as a duplicate of the replayed
// frame (same cursor and topic).
func (g *realtimeGate) setFence() error {
	fence, fencePos, err := g.frontier.currentEndPosition()
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.fence, g.fencePos, g.fenceReady = fence, fencePos, true
	g.mu.Unlock()
	return nil
}

// release flushes the held frames in order, rechecking authorization at delivery.
func (g *realtimeGate) release(app core.App, client subscriptions.Client) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.flushLocked(app, client)
	g.mu.Unlock()
	// The gate stays installed as a filter: a node whose release loop lags behind
	// the fence still releases rows at or before it, and the client already has
	// them (from the replay or from before the interruption).
}

func (g *realtimeGate) flushLocked(app core.App, client subscriptions.Client) {
	if !g.holding {
		return
	}
	g.holding = false
	held := g.held
	g.held = nil
	if time.Now().After(g.deadline) {
		client.Discard()
		return
	}
	for i := range held {
		h := &held[i]
		if g.coveredLocked(&h.message) {
			continue
		}
		if realtimeDeliveryAuthorized(app, client, h.auth, h.tenant, h.sub) {
			realtimeQueueRecord(app, client, &h.message)
		}
	}
}

// realtimeQueueLive queues a live frame, or holds it while the client replays.
func realtimeQueueLive(app core.App, client subscriptions.Client, msg *subscriptions.Message, auth realtimeAuthStamp, tenant, sub string) bool {
	g, _ := client.Get(realtimeClientGateKey).(*realtimeGate)
	if g == nil {
		return realtimeQueueRecord(app, client, msg)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holding && time.Now().After(g.deadline) {
		// An unfinished replay cannot be bypassed by a newer live position.
		g.flushLocked(app, client)
		return false
	}
	if g.coveredLocked(msg) {
		return false
	}
	if !g.holding {
		return realtimeQueueRecord(app, client, msg)
	}
	if len(g.held) >= subscriptions.DefaultChannelBufferSize {
		// Bounded: the client reconnects from its last parsed cursor.
		client.Discard()
		return false
	}
	g.held = append(g.held, realtimePendingDelivery{message: *msg, auth: auth, tenant: tenant, sub: sub})
	return true
}

// realtimeWakeFrontier is the cross-node wake-up for a journal row. The journal,
// not the notification payload, is the inventory of what to deliver.
func realtimeWakeFrontier(app core.App) error {
	f := realtimeFrontierFor(app)
	if f == nil {
		return errors.New("realtime frontier is not bound")
	}
	if err := f.ensure(); err != nil {
		return err
	}
	f.wake()
	return nil
}

// realtimeJournalHorizonSQL returns the lowest xid8 that may still be assigned
// to a journal row (the horizon) and the xmax of the statement snapshot. The
// horizon is the lowest transaction id that any backend of this database (or a
// prepared transaction) has been assigned and not yet finished, bounded by xmax:
// a transaction that has no id yet will receive one at or above xmax. Rows with
// an id below the horizon have all committed or aborted, so a later statement
// sees every one of them.
//
// The lock table is not used for this: the journal lock of an inserting
// transaction is not reliably reported as held while its id is already assigned
// (a transaction that was assigned its id before it inserts takes that older id
// as the row's commit position, and under load committed rows were skipped).
// Only the ids of this database count, so a long write transaction of another
// database on the same server does not hold the release back. The backend ids
// are 32-bit and are widened relative to xmax (ids below it are always within
// 2^31 of it).
//
// A visible row with commit_xid >= xmax cannot have been written by this cluster
// (its transaction would have an id below xmax); such a row was restored from
// another cluster and is ignored instead of being ordered after live rows.
const realtimeJournalHorizonSQL = `
	WITH snap AS (SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint AS xmax)
	SELECT least(
		snap.xmax,
		coalesce((
			SELECT min(snap.xmax - q.d) FROM (
				SELECT (snap.xmax - t.xid32) & 4294967295 AS d FROM (
					SELECT a.backend_xid::text::bigint AS xid32 FROM pg_stat_activity a
					WHERE a.datname = current_database() AND a.backend_xid IS NOT NULL
					UNION ALL
					SELECT p.transaction::text::bigint FROM pg_prepared_xacts p WHERE p.database = current_database()
				) t
			) q
			WHERE q.d < 2147483648 -- an id above the bound was assigned after the snapshot
		), snap.xmax)
	)::text AS horizon, snap.xmax::text AS xmax
	FROM snap`

var (
	realtimeHorizonFallbacks atomic.Int64
	realtimeHorizonLastError atomic.Value // string
)

// realtimeJournalHorizons falls back to the global snapshot xmin (a lower bound,
// so only more conservative) when the backend activity cannot be read.
func realtimeJournalHorizons(db dbx.Builder) (horizon, xmax string, err error) {
	var row struct {
		Horizon string `db:"horizon"`
		Xmax    string `db:"xmax"`
	}
	if err := db.NewQuery(realtimeJournalHorizonSQL).One(&row); err == nil && row.Horizon != "" && row.Xmax != "" {
		return row.Horizon, row.Xmax, nil
	} else if err != nil {
		realtimeHorizonFallbacks.Add(1)
		realtimeHorizonLastError.Store(err.Error())
	}
	err = db.NewQuery("SELECT pg_snapshot_xmin(pg_current_snapshot())::text AS horizon, pg_snapshot_xmax(pg_current_snapshot())::text AS xmax").One(&row)
	return row.Horizon, row.Xmax, err
}

func realtimeJournalHorizon(db dbx.Builder) (string, error) {
	h, _, err := realtimeJournalHorizons(db)
	return h, err
}

// releasedPosition is the last row the release loop fanned out, read after any
// fan-out in progress has finished. The qualification observer uses it as the
// bind and close boundary: rows after it have not been owed to a connection yet.
func (f *realtimeFrontier) releasedPosition() RealtimeJournalPosition {
	f.batchMu.Lock() // ruxbase: never inside a half-delivered batch
	defer f.batchMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.posText.ID == "" {
		return RealtimeJournalPosition{Empty: true}
	}
	return f.posText
}

// coveredLocked reports whether the live frame is at or before the replay fence,
// i.e. already delivered by the replay or before the interruption.
func (g *realtimeGate) coveredLocked(msg *subscriptions.Message) bool {
	if !g.fenceReady {
		return false
	}
	key, ok := msg.Order.(*realtimeJournalKey)
	return ok && key != nil && !key.after(g.fence)
}

// snapshot renders the counters for local diagnostics.
func (s *realtimeFrontierStats) snapshot() map[string]int64 {
	return map[string]int64{
		"horizonFallbacks": realtimeHorizonFallbacks.Load(), "blockedPolls": s.blockedPolls.Load(), "loopErrors": s.errors.Load(),
		"steps": s.steps.Load(), "emptySteps": s.emptySteps.Load(), "rows": s.rows.Load(), "maxBatch": s.maxBatch.Load(),
		"horizonMs": s.horizonNs.Load() / 1e6, "rowsQueryMs": s.rowsNs.Load() / 1e6, "loadMs": s.loadNs.Load() / 1e6,
		"prepareMs": s.prepareNs.Load() / 1e6, "fanoutMs": s.fanoutNs.Load() / 1e6,
	}
}

// RealtimeFrontierStats returns the cumulative counters of the node's ordered release loop for
// diagnostics (loop turns, rows, batch sizes, horizon fallbacks, blocked polls, errors, time spent).
func RealtimeFrontierStats(app core.App) map[string]any {
	f := realtimeFrontierFor(app)
	if f == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range f.stats.snapshot() {
		out[k] = v
	}
	if v, ok := f.stats.lastError.Load().(string); ok {
		out["lastLoopError"] = v
	}
	if v, ok := realtimeHorizonLastError.Load().(string); ok {
		out["lastHorizonError"] = v
	}
	out["stalled"] = f.stalled.Load()
	return out
}
