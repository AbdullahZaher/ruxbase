package cluster

import (
	"errors"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

// CronRunsTable is the UNLOGGED table of the claimed cron job executions
// (created by the system migrations).
const CronRunsTable = "_cron_runs"

const (
	// cronRunsMaxAge is the max age of the claimed cron job executions.
	cronRunsMaxAge = 24 * time.Hour

	// RealtimeEventsMaxAge is the max age of the published realtime events.
	RealtimeEventsMaxAge = 5 * time.Minute
)

// ClaimCronRun claims the execution of a cron job for the specified
// scheduled slot and reports whether the current node should run it.
//
// Only one node can claim the same job and slot.
func (c *Cluster) ClaimCronRun(jobId string, slot time.Time) (bool, error) {
	db, err := c.kv.builder()
	if err != nil {
		return false, err
	}

	result, err := db.NewQuery(`
		INSERT INTO {{_cron_runs}} ([[job_id]], [[slot]], [[node_id]])
		VALUES ({:jobId}, {:slot}, {:nodeId})
		ON CONFLICT DO NOTHING
	`).Bind(dbx.Params{
		"jobId":  jobId,
		"slot":   slot.UTC(),
		"nodeId": c.nodeId,
	}).Execute()
	if err != nil {
		return false, err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}

	return affected == 1, nil
}

// DeleteExpired deletes the expired rows of the cluster tables
// (the old cron runs, the expired keys and rate limits, and the old realtime events).
func (c *Cluster) DeleteExpired() error {
	db, err := c.kv.builder()
	if err != nil {
		return err
	}

	queries := []*dbx.Query{
		db.NewQuery("DELETE FROM {{_cron_runs}} WHERE [[created]] < now() - make_interval(secs => {:maxAge})").
			Bind(dbx.Params{"maxAge": cronRunsMaxAge.Seconds()}),
		db.NewQuery("DELETE FROM {{_kv_ttl}} WHERE [[expires_at]] <= now()"),
		db.NewQuery("DELETE FROM {{_rate_limits}} WHERE [[expires_at]] <= now()"),
		// ruxbase: start capture retention only after this worker observes a
		// committed row; transaction_timestamp may precede commit by hours.
		db.NewQuery("UPDATE {{_realtime_events}} SET capture_expires_at = clock_timestamp() + make_interval(secs => {:maxAge}) WHERE id LIKE 'rt.capture.%' AND capture_expires_at IS NULL").
			Bind(dbx.Params{"maxAge": RealtimeEventsMaxAge.Seconds()}),
		// Pruning and its recovery fence are one statement/transaction. A
		// lagging node must never infer continuous history from an absent row.
		db.NewQuery(`WITH removed AS (
 DELETE FROM {{_realtime_events}}
 WHERE (id LIKE 'rt.capture.%' AND capture_expires_at <= now())
    OR (id NOT LIKE 'rt.capture.%' AND [[created]] < now() - make_interval(secs => {:maxAge}))
 RETURNING id, collection_id, commit_xid, created, capture_expires_at
), captures AS (
 SELECT *, max(capture_expires_at - make_interval(secs => {:maxAge})) OVER (PARTITION BY collection_id) AS observed
 FROM removed WHERE id LIKE 'rt.capture.%'
), last_removed AS (
 SELECT DISTINCT ON (collection_id) * FROM captures
 ORDER BY collection_id,commit_xid DESC,created DESC,id COLLATE "C" DESC
)
 INSERT INTO public._realtime_replay_gaps
 (collection_id,gap_at,pruned_xid,pruned_created,pruned_id,pruned_observed_at)
 SELECT collection_id,'epoch',commit_xid,created,id,observed FROM last_removed
 ON CONFLICT (collection_id) DO UPDATE SET
 pruned_xid=CASE WHEN (EXCLUDED.pruned_xid,EXCLUDED.pruned_created,EXCLUDED.pruned_id COLLATE "C") >
  (_realtime_replay_gaps.pruned_xid,_realtime_replay_gaps.pruned_created,_realtime_replay_gaps.pruned_id COLLATE "C") THEN EXCLUDED.pruned_xid ELSE _realtime_replay_gaps.pruned_xid END,
 pruned_created=CASE WHEN (EXCLUDED.pruned_xid,EXCLUDED.pruned_created,EXCLUDED.pruned_id COLLATE "C") >
  (_realtime_replay_gaps.pruned_xid,_realtime_replay_gaps.pruned_created,_realtime_replay_gaps.pruned_id COLLATE "C") THEN EXCLUDED.pruned_created ELSE _realtime_replay_gaps.pruned_created END,
 pruned_id=CASE WHEN (EXCLUDED.pruned_xid,EXCLUDED.pruned_created,EXCLUDED.pruned_id COLLATE "C") >
  (_realtime_replay_gaps.pruned_xid,_realtime_replay_gaps.pruned_created,_realtime_replay_gaps.pruned_id COLLATE "C") THEN EXCLUDED.pruned_id ELSE _realtime_replay_gaps.pruned_id END,
 pruned_observed_at=greatest(_realtime_replay_gaps.pruned_observed_at,EXCLUDED.pruned_observed_at)`).
			Bind(dbx.Params{"maxAge": RealtimeEventsMaxAge.Seconds()}),
	}

	var errs []error
	for _, q := range queries {
		if _, err := q.Execute(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}
