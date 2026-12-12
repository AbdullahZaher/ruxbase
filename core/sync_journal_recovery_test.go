package core_test

import (
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

// Terminate only a transaction backend belonging to this disposable fixture.
// This is a real connection-loss/rollback test, not a PostgreSQL host crash.
func TestPostgreSQL_SyncJournalBackendTermination(t *testing.T) {
	app, db, ctx := newCaptureFixture(t)
	peer, err := dbx.Open("pgx", app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	captureFixtureExec(t, ctx, db, "CREATE TABLE public.capture_recovery (id text PRIMARY KEY)")
	attachCaptureFixture(t, ctx, db, "capture_recovery", "recovery")
	lower := captureFixtureSnapshot(t, ctx, db)
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_recovery VALUES ('committed')")
	scope := syncjournal.CursorScope{Generation: "recovery-epoch", Principal: "user", Tenant: "tenant", Collection: "recovery", PolicyRevision: "policy"}
	stream, err := syncjournal.OpenManifestStream(ctx, db, scope)
	if err != nil {
		t.Fatal(err)
	}
	current, err := syncjournal.NewVisibility(scope, captureFixtureSnapshot(t, ctx, db), []string{"committed"})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := syncjournal.StageManifest(ctx, db, stream, "", current)
	if err != nil || staged.AckID == "" {
		t.Fatalf("stage: %+v %v", staged, err)
	}

	// Simulate a lost transaction containing both a source write and an
	// uncommitted acknowledgment promotion. PostgreSQL must undo both.
	terminated := false
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		var pid int
		if err := tx.NewQuery("SELECT pg_backend_pid()").WithContext(ctx).Row(&pid); err != nil {
			return err
		}
		if _, err := tx.NewQuery("INSERT INTO public.capture_recovery VALUES ('uncommitted')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		result, err := tx.NewQuery(`
			UPDATE public._sync_manifest_streams
			SET ack_id = pending_id, ack_payload = pending_payload, pending_id = '', pending_payload = ''
			WHERE stream_id = {:stream} AND pending_id = {:ack}
		`).Bind(dbx.Params{"stream": stream, "ack": staged.AckID}).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			t.Fatalf("fixture did not promote the pending state: %d %v", count, err)
		}
		// The separate connection terminates the exact PID obtained above,
		// constrained to the same disposable database and role.
		if err := peer.NewQuery(`
			SELECT pg_terminate_backend(pid, 5000)
			FROM pg_stat_activity
			WHERE pid = {:pid} AND pid <> pg_backend_pid()
				AND datname = current_database() AND usename = current_user
		`).Bind(dbx.Params{"pid": pid}).WithContext(ctx).Row(&terminated); err != nil {
			return err
		}
		return nil // commit must fail on the terminated backend
	})
	if !terminated || err == nil {
		t.Fatalf("backend-loss fixture did not fail commit: terminated=%v err=%v", terminated, err)
	}
	var count int
	if err := peer.NewQuery("SELECT count(*) FROM public.capture_recovery WHERE id = 'uncommitted'").WithContext(ctx).Row(&count); err != nil || count != 0 {
		t.Fatalf("uncommitted source survived: %d %v", count, err)
	}
	captureFixtureChanges(t, ctx, peer, "recovery", lower, "create:committed")
	retry, err := syncjournal.StageManifest(ctx, peer, stream, "", current)
	if err != nil || retry.AckID != staged.AckID || !slices.Equal(retry.Delta.Visible, []string{"committed"}) {
		t.Fatalf("pending state not recovered: %+v %v", retry, err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, peer, scope, stream, staged.AckID); err != nil {
		t.Fatal(err)
	}
	// A new transaction on the original pool must recover, and a lost
	// successful ACK response must remain idempotent on another pool.
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, staged.AckID); err != nil {
		t.Fatal(err)
	}
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_recovery VALUES ('after-reconnect')")
	captureFixtureChanges(t, ctx, peer, "recovery", lower, "create:committed", "create:after-reconnect")
}
