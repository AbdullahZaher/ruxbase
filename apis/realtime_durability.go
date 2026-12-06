package apis

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A durable, monotonic collection-level watermark for observed failures.
// It does not turn the post-commit hook pipeline into atomic capture.
func realtimeRecordReplayGap(app core.App, collection string) {
	at := time.Now().UTC()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = realtimeInsertReplayGap(app, collection, at); err == nil {
			return
		}
		time.Sleep(time.Duration(attempt+1) * 30 * time.Millisecond)
	}
	app.Cluster().AddRealtimeFailure()
	app.Logger().Error("Failed to persist realtime replay gap; it is kept and retried", "error", err)
	// The failure that caused this gap (for example a database interruption) usually also breaks this
	// write. Keep it in memory with its original time and retry it from the release loop; until it is
	// persisted this node already treats the collection as having a gap.
	if f := realtimeFrontierFor(app); f != nil {
		f.pendGap(collection, at)
	}
}

func realtimeInsertReplayGap(app core.App, collection string, at time.Time) error {
	db := app.DB()
	if db == nil {
		return errors.New("app database is closed")
	}
	_, err := db.NewQuery(`
		INSERT INTO public._realtime_replay_gaps (collection_id, gap_at)
		VALUES ({:collection}, {:at})
		ON CONFLICT (collection_id) DO UPDATE
		SET gap_at = greatest(_realtime_replay_gaps.gap_at, EXCLUDED.gap_at)
	`).Bind(dbx.Params{"collection": collection, "at": at}).Execute()
	return err
}

func realtimeHistoryAvailable(app core.App, cursor time.Time, collections []any) (bool, error) {
	if len(collections) == 0 {
		return false, errors.New("missing replay collection scope")
	}
	if f := realtimeFrontierFor(app); f != nil && f.hasPendingGap(collections, cursor) {
		return false, nil // a gap this node could not persist yet
	}
	var affectedCollection string
	err := app.ConcurrentDB().Select("collection_id").
		From("_realtime_replay_gaps").
		Where(dbx.And(dbx.In("collection_id", collections...), dbx.NewExp("gap_at >= {:cursor}", dbx.Params{"cursor": cursor.UTC()}))).
		Limit(1).Row(&affectedCollection)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

func syncReceiptDigest(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

// A receipt is a historical acknowledgment, never authorization to delete a
// new incarnation of the record. The key remains reserved across token rotation.
func syncDeleteReceiptIdentity(app core.App, auth *core.Record, tenant string, col *core.Collection, m syncMutation, id string) (key, fingerprint string, err error) {
	if auth == nil || id == "" || len(m.MutationId) < 16 || len(m.MutationId) > 128 {
		return "", "", errors.New("invalid delete receipt identity")
	}
	for _, c := range m.MutationId {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return "", "", errors.New("invalid mutation id")
		}
	}
	client := subscriptions.NewDefaultClient()
	client.Set(RealtimeClientAuthKey, auth)
	client.Set(RealtimeClientTenantKey, tenant)
	if _, ok := realtimeRefreshClientAuthForTenant(app, client, tenant); !ok || (!auth.IsSuperuser() && col.DeleteRule == nil) {
		return "", "", errors.New("receipt authorization denied")
	}
	key, err = syncReceiptDigest([]string{auth.Collection().Id, auth.Id, m.MutationId})
	if err != nil {
		return "", "", err
	}
	// Store no raw token keys, mutation data, or record snapshots.
	fingerprint, err = syncReceiptDigest([]any{auth.TokenKey(), tenant, col.Id, col.DeleteRule, id, m.ClientUpdatedAt, m.Data})
	return key, fingerprint, err
}

func syncFindDeleteReceipt(ctx context.Context, app core.App, key, fingerprint string) (bool, error) {
	// Serialize identical keys across nodes; hash collisions only serialize
	// unrelated requests. The unique receipt key is still checked exactly.
	if _, err := app.DB().NewQuery("SELECT pg_advisory_xact_lock(hashtextextended({:key}, 0))").Bind(dbx.Params{"key": key}).WithContext(ctx).Execute(); err != nil {
		return false, err
	}
	var stored string
	err := app.DB().NewQuery("SELECT request_hash FROM public._sync_delete_receipts WHERE receipt_key = {:key}").Bind(dbx.Params{"key": key}).WithContext(ctx).Row(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if stored != fingerprint {
		return false, errors.New("mutation id already reserved")
	}
	return true, nil
}

func syncStoreDeleteReceipt(ctx context.Context, app core.App, key, fingerprint string) error {
	_, err := app.DB().NewQuery("INSERT INTO public._sync_delete_receipts (receipt_key, request_hash) VALUES ({:key}, {:hash})").Bind(dbx.Params{"key": key, "hash": fingerprint}).WithContext(ctx).Execute()
	return err
}
