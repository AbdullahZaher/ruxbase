package syncjournal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
)

const (
	maxManifestPayload = 8 * 1024 * 1024
	MaxManifestCleanup = 1000
)

var (
	ErrManifestReset    = errors.New("sync manifest stream unavailable; new baseline required")
	ErrManifestConflict = errors.New("sync manifest acknowledgment conflict")
)

// installManifestStore is part of explicit disposable provisioning only.
func installManifestStore(ctx context.Context, tx *dbx.Tx) error {
	_, err := tx.NewQuery(`
		CREATE TABLE public._sync_manifest_streams (
			stream_id text PRIMARY KEY DEFAULT pg_catalog.gen_random_uuid()::text,
			scope_hash text NOT NULL CHECK (length(scope_hash) = 64),
			expires_at timestamptz NOT NULL DEFAULT (clock_timestamp() + interval '15 minutes'),
			ack_id text NOT NULL DEFAULT '',
			ack_payload text NOT NULL DEFAULT '',
			pending_id text NOT NULL DEFAULT '',
			pending_payload text NOT NULL DEFAULT '',
			CHECK ((ack_id = '') = (ack_payload = '')),
			CHECK ((pending_id = '') = (pending_payload = '')),
			CHECK (octet_length(ack_payload) <= 8388608),
			CHECK (octet_length(pending_payload) <= 8388608)
		);
		CREATE INDEX idx__sync_manifest_expiry ON public._sync_manifest_streams (expires_at, stream_id);
		REVOKE ALL ON TABLE public._sync_manifest_streams
			FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
	`).WithContext(ctx).Execute()
	return err
}

func manifestScopeHash(scope CursorScope) (string, error) {
	aad, err := cursorAAD(scope)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(aad)
	return hex.EncodeToString(sum[:]), nil
}

type storedManifest struct {
	Snapshot string   `json:"snapshot"`
	IDs      []string `json:"ids"`
}

func encodeManifest(v Visibility) (string, error) {
	valid, err := NewVisibility(v.scope, v.snapshot, v.ids)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(storedManifest{Snapshot: valid.snapshot, IDs: valid.ids})
	if err != nil {
		return "", err
	}
	if len(raw) > maxManifestPayload {
		return "", ErrBaselineLimit
	}
	return string(raw), nil
}

func decodeManifest(scope CursorScope, payload string) (Visibility, error) {
	if payload == "" || len(payload) > maxManifestPayload {
		return Visibility{}, ErrManifestReset
	}
	var stored storedManifest
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return Visibility{}, ErrManifestReset
	}
	v, err := NewVisibility(scope, stored.Snapshot, stored.IDs)
	if err != nil {
		return Visibility{}, ErrManifestReset
	}
	return v, nil
}

type manifestRow struct {
	AckID          string `db:"ack_id"`
	AckPayload     string `db:"ack_payload"`
	PendingID      string `db:"pending_id"`
	PendingPayload string `db:"pending_payload"`
}

// OpenManifestStream allocates a server-generated independent client stream.
// Scope must come from fresh server authentication and authorization. The
// fixed lifetime is 15 minutes; no request extends it. Admission quotas and
// external recovery epoch management belong to the future API integration.
func OpenManifestStream(ctx context.Context, db *dbx.DB, scope CursorScope) (string, error) {
	hash, err := manifestScopeHash(scope)
	if err != nil || db == nil {
		return "", ErrManifestReset
	}
	var id string
	err = db.NewQuery(`
		INSERT INTO public._sync_manifest_streams (scope_hash)
		VALUES ({:scope}) RETURNING stream_id
	`).Bind(dbx.Params{"scope": hash}).WithContext(ctx).Row(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

func lockManifestStream(ctx context.Context, tx *dbx.Tx, stream, hash string) (manifestRow, error) {
	var row manifestRow
	err := tx.NewQuery(`
		SELECT ack_id, ack_payload, pending_id, pending_payload
		FROM public._sync_manifest_streams
		WHERE stream_id = {:stream} AND scope_hash = {:scope}
			AND expires_at > clock_timestamp()
		FOR UPDATE
	`).Bind(dbx.Params{"stream": stream, "scope": hash}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return manifestRow{}, ErrManifestReset
	}
	return row, err
}

// ManifestDelivery carries only identifier reconciliation and an opaque
// acknowledgment ID. It does not represent a public response or record body.
type ManifestDelivery struct {
	AckID string
	Delta VisibilityDelta
}

// StageManifest persists one pending delivery without advancing acknowledged
// state. The caller supplies a freshly authorized visibility from the server,
// not a client-supplied ID set. expectedAck is empty for the first delivery.
// A retry with the same acknowledged position can reuse a pending delivery
// only if fresh authorization still yields exactly the pending ID set.
// Results are returned only after the database transaction commits.
func StageManifest(ctx context.Context, db *dbx.DB, stream, expectedAck string, current Visibility) (ManifestDelivery, error) {
	hash, err := manifestScopeHash(current.scope)
	if err != nil || db == nil || len(stream) != 36 || (expectedAck != "" && len(expectedAck) != 36) {
		return ManifestDelivery{}, ErrManifestReset
	}
	payload, err := encodeManifest(current)
	if err != nil {
		return ManifestDelivery{}, err
	}
	var delivery ManifestDelivery
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		row, err := lockManifestStream(ctx, tx, stream, hash)
		if err != nil {
			return err
		}
		if row.AckID != expectedAck {
			return ErrManifestConflict
		}
		target := current
		if row.PendingID != "" {
			target, err = decodeManifest(current.scope, row.PendingPayload)
			if err != nil {
				return err
			}
			if _, err := ReconcileVisibility(target, current); err != nil || !slices.Equal(target.ids, current.ids) {
				return ErrManifestReset
			}
		}
		delta := VisibilityDelta{Visible: target.IDs(), Removed: []string{}}
		if row.AckID != "" {
			previous, err := decodeManifest(current.scope, row.AckPayload)
			if err != nil {
				return err
			}
			delta, err = ReconcileVisibility(previous, target)
			if err != nil {
				return err
			}
		}
		pendingID := row.PendingID
		if pendingID == "" {
			err = tx.NewQuery(`
				UPDATE public._sync_manifest_streams
				SET pending_id = pg_catalog.gen_random_uuid()::text, pending_payload = {:payload}
				WHERE stream_id = {:stream} AND scope_hash = {:scope}
					AND expires_at > clock_timestamp()
				RETURNING pending_id
			`).Bind(dbx.Params{"payload": payload, "stream": stream, "scope": hash}).WithContext(ctx).Row(&pendingID)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrManifestReset
			}
			if err != nil {
				return err
			}
		}
		delivery = ManifestDelivery{AckID: pendingID, Delta: delta}
		return nil
	})
	if err != nil {
		return ManifestDelivery{}, err
	}
	return delivery, nil
}

// AcknowledgeManifest promotes exactly the pending delivery. Repeating the
// latest successful acknowledgment is idempotent; older or foreign IDs fail.
// The caller must reauthenticate and derive the current scope on every call.
// An acknowledgment is a client assertion, not proof of actual receipt.
func AcknowledgeManifest(ctx context.Context, db *dbx.DB, scope CursorScope, stream, ack string) error {
	hash, err := manifestScopeHash(scope)
	if err != nil || db == nil || len(stream) != 36 || len(ack) != 36 {
		return ErrManifestReset
	}
	return db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		row, err := lockManifestStream(ctx, tx, stream, hash)
		if err != nil {
			return err
		}
		if ack == row.AckID {
			return nil
		}
		if ack != row.PendingID {
			return ErrManifestConflict
		}
		result, err := tx.NewQuery(`
			UPDATE public._sync_manifest_streams
			SET ack_id = pending_id, ack_payload = pending_payload,
				pending_id = '', pending_payload = ''
			WHERE stream_id = {:stream} AND scope_hash = {:scope}
				AND pending_id = {:ack} AND expires_at > clock_timestamp()
		`).Bind(dbx.Params{"stream": stream, "scope": hash, "ack": ack}).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrManifestReset
		}
		return nil
	})
}

// CleanupExpiredManifestStreams removes a bounded number of expired streams.
// It is explicit maintenance, not a scheduled task. Locked streams are skipped.
func CleanupExpiredManifestStreams(ctx context.Context, db *dbx.DB, limit int) (int64, error) {
	if db == nil || limit < 1 || limit > MaxManifestCleanup {
		return 0, errors.New("invalid manifest cleanup limit")
	}
	result, err := db.NewQuery(`
		DELETE FROM public._sync_manifest_streams WHERE stream_id IN (
			SELECT stream_id FROM public._sync_manifest_streams
			WHERE expires_at <= clock_timestamp()
			ORDER BY expires_at, stream_id LIMIT {:limit} FOR UPDATE SKIP LOCKED
		)
	`).Bind(dbx.Params{"limit": limit}).WithContext(ctx).Execute()
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
