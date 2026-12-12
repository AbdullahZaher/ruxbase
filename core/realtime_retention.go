package core

// InstallRealtimeRetentionFence keeps a bounded, durable record of pruned
// capture positions in the existing collection recovery registry. It runs in
// the system migration transaction, with no additional runtime grants.
func InstallRealtimeRetentionFence(app App) error {
	_, err := app.DB().NewQuery(`ALTER TABLE public._realtime_replay_gaps
 ADD COLUMN pruned_xid xid8 NOT NULL DEFAULT '0'::xid8,
 ADD COLUMN pruned_created timestamptz NOT NULL DEFAULT 'epoch',
 ADD COLUMN pruned_id text NOT NULL DEFAULT '',
 ADD COLUMN pruned_observed_at timestamptz NOT NULL DEFAULT 'epoch'`).Execute()
	return err
}
