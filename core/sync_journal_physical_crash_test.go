package core_test

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

// TestPostgreSQL_SyncJournalPhysicalCrash owns a fresh container and its
// storage. It never uses DATABASE_URL, RUXBASE_TEST_URL or an existing
// container as a crash target. Enable explicitly on a disposable CI runner.
func TestPostgreSQL_SyncJournalPhysicalCrash(t *testing.T) {
	major := os.Getenv("RUXBASE_TEST_PHYSICAL_CRASH_MAJOR")
	if major == "" {
		t.Skip("dedicated physical crash campaign not enabled")
	}
	if major != "17" && major != "18" {
		t.Fatal("physical crash campaign requires PostgreSQL 17 or 18")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	mustDocker := func(args ...string) string {
		t.Helper()
		out, err := docker(args...)
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return out
	}

	image := "pgvector/pgvector:0.8.7-pg" + major + "-trixie"
	if pinned := os.Getenv("RUXBASE_AUDIT10_IMAGE_ID"); pinned != "" {
		if len(pinned) != 71 || !strings.HasPrefix(pinned, "sha256:") || mustDocker("image", "inspect", "--format", "{{.Id}}", pinned) != pinned {
			t.Fatal("invalid audit10 image identity")
		}
		image = pinned
	} else if _, err := docker("image", "inspect", image); err != nil {
		mustDocker("pull", image)
	}
	label := "io.ruxbase.audit10=" + os.Getenv("RUXBASE_AUDIT10_RUN_ID")
	id := mustDocker("run", "--pull=never", "--label", label, "-d", "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=crash-ci-admin", "-e", "POSTGRES_DB=crash_recovery", image, "postgres", "-c", "fsync=on", "-c", "synchronous_commit=on", "-c", "full_page_writes=on")
	// Use the ID returned by this invocation only, never a caller-supplied ID.
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if t.Failed() {
			out, _ := exec.CommandContext(cleanupCtx, "docker", "logs", "--tail", "100", id).CombinedOutput()
			t.Logf("disposable PostgreSQL log: %s", out)
		}
		out, err := exec.CommandContext(cleanupCtx, "docker", "rm", "-f", "-v", id).CombinedOutput()
		if err != nil {
			t.Errorf("disposable container cleanup: %v: %s", err, out)
		}
	})
	t.Logf("physical_crash_image=%s image_id=%s", image, mustDocker("inspect", "--format", "{{.Image}}", id))
	waitReady := func() {
		t.Helper()
		for {
			if _, err := docker("exec", id, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "crash_recovery", "-q"); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("PostgreSQL did not become ready")
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	waitReady()
	adminSQL := func(sql string) {
		t.Helper()
		mustDocker("exec", id, "psql", "-U", "postgres", "-d", "crash_recovery", "-v", "ON_ERROR_STOP=1", "-c", sql)
	}
	adminSQL("CREATE ROLE crash_owner LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD 'crash-ci-owner'; CREATE ROLE ruxbase_anon NOLOGIN; CREATE ROLE ruxbase_authenticated NOLOGIN; CREATE ROLE ruxbase_api NOLOGIN; ALTER DATABASE crash_recovery OWNER TO crash_owner")
	connectionURL := func() string {
		t.Helper()
		address := mustDocker("port", id, "5432/tcp")
		if !strings.HasPrefix(address, "127.0.0.1:") || strings.Contains(address, "\n") {
			t.Fatalf("unexpected isolated port mapping: %q", address)
		}
		return "postgres://crash_owner:crash-ci-owner@" + address + "/crash_recovery?sslmode=disable"
	}
	db, err := dbx.Open("pgx", connectionURL())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var before string
	if err := db.NewQuery("SELECT pg_postmaster_start_time()::text").WithContext(ctx).Row(&before); err != nil {
		t.Fatal(err)
	}
	var durable bool
	if err := db.NewQuery("SELECT current_setting('fsync') = 'on' AND current_setting('synchronous_commit') = 'on' AND current_setting('full_page_writes') = 'on' AND NOT pg_is_in_recovery() AND NOT (SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user)").WithContext(ctx).Row(&durable); err != nil || !durable {
		t.Fatalf("invalid durability or role settings: %v %v", durable, err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	captureFixtureExec(t, ctx, db, "CREATE TABLE public.capture_crash (id text PRIMARY KEY)")
	attachCaptureFixture(t, ctx, db, "capture_crash", "crash")
	prepareRealtimeDurabilityFixture(t, ctx, db)
	lower := captureFixtureSnapshot(t, ctx, db)
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_crash VALUES ('committed')")
	scope := syncjournal.CursorScope{Generation: "crash-epoch", Principal: "user", Tenant: "tenant", Collection: "crash", PolicyRevision: "policy"}
	current, err := syncjournal.NewVisibility(scope, captureFixtureSnapshot(t, ctx, db), []string{"committed"})
	if err != nil {
		t.Fatal(err)
	}
	pendingStream, err := syncjournal.OpenManifestStream(ctx, db, scope)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := syncjournal.StageManifest(ctx, db, pendingStream, "", current)
	if err != nil || pending.AckID == "" {
		t.Fatalf("stage pending: %+v %v", pending, err)
	}
	ackedStream, err := syncjournal.OpenManifestStream(ctx, db, scope)
	if err != nil {
		t.Fatal(err)
	}
	acked, err := syncjournal.StageManifest(ctx, db, ackedStream, "", current)
	if err != nil || acked.AckID == "" {
		t.Fatalf("stage acknowledged stream: %+v %v", acked, err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, ackedStream, acked.AckID); err != nil {
		t.Fatal(err)
	}

	type manifestState struct {
		Stream  string `db:"stream_id"`
		Ack     string `db:"ack_id"`
		Pending string `db:"pending_id"`
		AP      string `db:"ack_payload"`
		PP      string `db:"pending_payload"`
	}
	readState := func(pool *dbx.DB) []manifestState {
		t.Helper()
		var rows []manifestState
		if err := pool.NewQuery("SELECT stream_id, ack_id, pending_id, ack_payload, pending_payload FROM public._sync_manifest_streams ORDER BY stream_id").WithContext(ctx).All(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	expected := readState(db)
	if len(expected) != 2 {
		t.Fatalf("expected two durable manifest rows, got %d", len(expected))
	}
	for _, state := range expected {
		switch state.Stream {
		case pendingStream:
			if state.Pending != pending.AckID || state.PP == "" || state.Ack != "" || state.AP != "" {
				t.Fatal("invalid initial pending state")
			}
		case ackedStream:
			if state.Ack != acked.AckID || state.AP == "" || state.Pending != "" || state.PP != "" {
				t.Fatal("invalid initial acknowledged state")
			}
		default:
			t.Fatal("unexpected stream")
		}
	}

	// Kill the postmaster/container while a source mutation and ACK promotion
	// are both uncommitted. Require a failed commit, not a voluntary rollback.
	var crashAt time.Time
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("INSERT INTO public.capture_crash VALUES ('uncommitted')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		result, err := tx.NewQuery("UPDATE public._sync_manifest_streams SET ack_id = pending_id, ack_payload = pending_payload, pending_id = '', pending_payload = '' WHERE stream_id = {:stream} AND pending_id = {:ack}").Bind(dbx.Params{"stream": pendingStream, "ack": pending.AckID}).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("pending promotion fixture: %d %v", n, err)
		}
		if err := writeRealtimeDurabilityFixture(ctx, tx, "uncommitted"); err != nil {
			return err
		}
		crashAt = time.Now()
		mustDocker("kill", "--signal=KILL", id)
		return nil
	})
	if crashAt.IsZero() || err == nil {
		t.Fatalf("expected failed commit after SIGKILL: %v", err)
	}
	if state := mustDocker("inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", id); state != "false 137" {
		t.Fatalf("expected abrupt exit 137, got %q", state)
	}
	mustDocker("start", id)
	waitReady()

	peer, err := dbx.Open("pgx", connectionURL())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	var after string
	if err := peer.NewQuery("SELECT pg_postmaster_start_time()::text").WithContext(ctx).Row(&after); err != nil || before == after {
		t.Fatalf("postmaster restart not demonstrated: %q %q %v", before, after, err)
	}
	logs := mustDocker("logs", id)
	if !strings.Contains(logs, "automatic recovery in progress") {
		t.Fatal("PostgreSQL crash recovery log marker missing")
	}
	var ids []string
	if err := peer.NewQuery("SELECT id FROM public.capture_crash ORDER BY id").WithContext(ctx).Column(&ids); err != nil || !slices.Equal(ids, []string{"committed"}) {
		t.Fatalf("source state after crash: %v %v", ids, err)
	}
	verifyRealtimeDurabilityFixture(t, ctx, peer)
	captureFixtureChanges(t, ctx, peer, "crash", lower, "create:committed")
	if !slices.Equal(expected, readState(peer)) {
		t.Fatal("durable manifest state differs before ACK retry")
	}
	retry, err := syncjournal.StageManifest(ctx, peer, pendingStream, "", current)
	if err != nil || retry.AckID != pending.AckID || !slices.Equal(retry.Delta.Visible, []string{"committed"}) {
		t.Fatalf("pending delivery after recovery: %+v %v", retry, err)
	}
	for range 2 {
		if err := syncjournal.AcknowledgeManifest(ctx, peer, scope, pendingStream, pending.AckID); err != nil {
			t.Fatal(err)
		}
		if err := syncjournal.AcknowledgeManifest(ctx, peer, scope, ackedStream, acked.AckID); err != nil {
			t.Fatal(err)
		}
	}
	captureFixtureExec(t, ctx, peer, "INSERT INTO public.capture_crash VALUES ('after-reconnect')")
	captureFixtureChanges(t, ctx, peer, "crash", lower, "create:committed", "create:after-reconnect")
	t.Logf("physical_crash_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 journal_expected=2 journal_observed=2 ack_state_verified=true legacy_durability_verified=true crash_to_reconciled_ms=%d", time.Since(crashAt).Milliseconds())
}
