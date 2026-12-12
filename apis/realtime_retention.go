package apis

import (
	"database/sql"
	"errors"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

const realtimeClientPruneBaselineKey = "pbRealtimePruneBaseline"
const realtimePruneKeySQL = `(pruned_xid,pruned_created,pruned_id COLLATE "C")`

type realtimePruneMarker struct {
	realtimeJournalAnchor
	CollectionID string `db:"collection_id"`
}

// A fresh subscription is a new live baseline, not a request for history that
// was already pruned before binding. Retain only its subscribed collections.
func realtimePruneBaseline(app core.App, topics []string) (map[string]realtimeJournalKey, error) {
	ids := make([]any, 0, len(topics))
	seen := make(map[string]bool)
	for _, topic := range topics {
		name, _, _ := strings.Cut(topic, "?")
		name, _, _ = strings.Cut(name, "/")
		col, err := app.FindCachedCollectionByNameOrId(name)
		if errors.Is(err, sql.ErrNoRows) {
			continue // ephemeral or otherwise non-record subscription
		}
		if err != nil {
			return nil, err
		}
		if !seen[col.Id] {
			seen[col.Id] = true
			ids = append(ids, col.Id)
		}
	}
	baseline := make(map[string]realtimeJournalKey, len(ids))
	if len(ids) == 0 {
		return baseline, nil
	}
	var markers []realtimePruneMarker
	err := app.ConcurrentDB().Select("collection_id", "pruned_id AS id", "pruned_created AS created", "pruned_xid::text AS [[xid_text]]").
		From("_realtime_replay_gaps").Where(dbx.In("collection_id", ids...)).All(&markers)
	for _, marker := range markers {
		baseline[marker.CollectionID] = marker.key()
	}
	return baseline, err
}

// Called after reading the journal batch. If pruning preceded that read, the
// subsequent statement sees its atomically committed fence. If pruning follows
// the read, the batch already retains the removed rows in memory. Never advance
// a connection over a pruned position it has neither replayed nor baselined.
func (f *realtimeFrontier) checkPrunedHistory(pos realtimeJournalKey) error {
	var markers []realtimePruneMarker
	err := f.app.ConcurrentDB().Select("collection_id", "pruned_id AS id", "pruned_created AS created", "pruned_xid::text AS [[xid_text]]").
		From("_realtime_replay_gaps").Where(dbx.And(dbx.NewExp("pruned_id <> ''"),
		dbx.NewExp(realtimePruneKeySQL+` > ({:kx}::text::xid8, {:kc}, {:ki})`, pos.params()))).All(&markers)
	if err != nil {
		return err
	}
	for _, marker := range markers {
		col, err := f.app.FindCachedCollectionByNameOrId(marker.CollectionID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		for _, client := range f.app.SubscriptionsBroker().Clients() {
			baseline, _ := client.Get(realtimeClientPruneBaselineKey).(map[string]realtimeJournalKey)
			if !marker.key().after(baseline[marker.CollectionID]) {
				continue
			}
			if gate, _ := client.Get(realtimeClientGateKey).(*realtimeGate); gate != nil {
				gate.mu.Lock()
				covered := gate.fenceReady && !gate.holding && !marker.key().after(gate.fence)
				gate.mu.Unlock()
				if covered {
					continue
				}
			}
			for topic := range client.Subscriptions() {
				name, _, _ := strings.Cut(topic, "?")
				name, _, _ = strings.Cut(name, "/")
				if name == col.Id || name == col.Name {
					client.Send(realtimeResyncRequiredMessage("replay_unavailable", "Retained history no longer covers this stream; full collection resync required."))
					client.Discard()
					break
				}
			}
		}
	}
	return nil
}

// Check the precise journal position for exact cursors, and the post-commit
// observation watermark for legacy timestamp recovery. Real fault gaps retain
// their existing timestamp semantics independently of ordinary retention.
func realtimePrunedHistoryCondition(cursorParams dbx.Params, after []realtimeJournalKey) dbx.Expression {
	if len(after) > 0 {
		return dbx.NewExp(realtimePruneKeySQL+` > ({:pruneXid}::text::xid8, {:pruneCreated}, {:pruneId})`, dbx.Params{
			"pruneXid": after[0].params()["kx"], "pruneCreated": after[0].Created, "pruneId": after[0].Id,
		})
	}
	return dbx.NewExp("pruned_observed_at >= {:cursor}", cursorParams)
}
