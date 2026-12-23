package apis

import (
	"encoding/json"

	"ganigeorgiev.com/pocketbase/dbx"
)

// ruxbase: the prepared messages of a delete are keyed by record id and transaction, so a transaction
// that deletes one id more than once (delete, create, delete) cannot say which delete they belong to,
// and a subscriber may hold them for only one. Such rows are served from their journal snapshots. The
// journal is asked because it records every delete, whatever each subscriber holds.

type realtimeDeleteTarget struct {
	CollectionId string `db:"collection_id" json:"c"`
	RecordId     string `db:"record_id" json:"r"`
	Xid          string `db:"xid" json:"x"`
}

func realtimeDeleteTargetOf(ev realtimeReplayStoredEvent) realtimeDeleteTarget {
	return realtimeDeleteTarget{CollectionId: ev.CollectionId, RecordId: ev.RecordId, Xid: ev.Xid}
}

// realtimeRepeatedDeletes returns the delete rows of the batch whose transaction deleted the record
// more than once, including when the other deletes are outside of the batch.
func realtimeRepeatedDeletes(db dbx.Builder, events []realtimeReplayStoredEvent) (map[realtimeDeleteTarget]bool, error) {
	var targets []realtimeDeleteTarget
	for _, ev := range events {
		if ev.Op == "delete" {
			targets = append(targets, realtimeDeleteTargetOf(ev))
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	encoded, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}

	var repeated []realtimeDeleteTarget
	err = db.NewQuery(`
		SELECT DISTINCT k.c AS [[collection_id]], k.r AS [[record_id]], k.x AS [[xid]]
		FROM jsonb_to_recordset({:targets}::text::jsonb) AS k(c text, r text, x text)
		WHERE (
			SELECT count(*) FROM (
				SELECT 1 FROM {{_realtime_events}} AS e
				WHERE e.[[collection_id]] = k.c AND e.[[record_id]] = k.r AND e.[[op]] = 'delete'
					AND e.[[commit_xid]] = k.x::xid8 AND e.[[source]] = {:source}
				LIMIT 2
			) AS found
		) > 1
	`).Bind(dbx.Params{"targets": string(encoded), "source": realtimeSourceHooks}).All(&repeated)
	if err != nil {
		return nil, err
	}

	result := make(map[realtimeDeleteTarget]bool, len(repeated))
	for _, target := range repeated {
		result[target] = true
	}

	return result, nil
}
