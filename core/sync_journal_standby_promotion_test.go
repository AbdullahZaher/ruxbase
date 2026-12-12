package core_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestPostgreSQL_SyncJournalStandbyPromotion is an isolated, opt-in physical
// streaming replication regression. No external database or container IDs
// are accepted. The old primary is destroyed before the standby is promoted.
func TestPostgreSQL_SyncJournalStandbyPromotion(t *testing.T) {
	major := os.Getenv("RUXBASE_TEST_STANDBY_PROMOTION_MAJOR")
	if major == "" {
		t.Skip("dedicated standby promotion campaign not enabled")
	}
	if major != "17" && major != "18" {
		t.Fatal("standby promotion requires PostgreSQL 17 or 18")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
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
	cleanup := func(args ...string) {
		t.Helper()
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if out, err := exec.CommandContext(cleanupCtx, "docker", args...).CombinedOutput(); err != nil {
			t.Errorf("docker cleanup %s: %v: %s", args[0], err, out)
		}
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
	network := mustDocker("network", "create", "--label", label, fmt.Sprintf("ruxbase-promotion-%d-%d", os.Getpid(), time.Now().UnixNano()))
	t.Cleanup(func() { cleanup("network", "rm", network) })
	primary := mustDocker("run", "--pull=never", "--label", label, "-d", "--network", network, "--network-alias", "primary", "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=promotion-ci-admin", "-e", "POSTGRES_DB=promotion_fixture", image, "postgres", "-c", "wal_level=replica", "-c", "max_wal_senders=5", "-c", "fsync=on", "-c", "synchronous_commit=on", "-c", "full_page_writes=on")
	primaryRemoved := false
	t.Cleanup(func() {
		if !primaryRemoved {
			cleanup("rm", "-f", "-v", primary)
		}
	})
	t.Logf("promotion_image=%s image_id=%s", image, mustDocker("inspect", "--format", "{{.Image}}", primary))

	wait := func(label string, predicate func() bool) {
		t.Helper()
		for {
			if predicate() {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", label)
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	ready := func(id string) bool {
		_, err := docker("exec", id, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "promotion_fixture", "-q")
		return err == nil
	}
	admin := func(id, sql string) string {
		t.Helper()
		return mustDocker("exec", id, "psql", "-X", "-U", "postgres", "-d", "promotion_fixture", "-v", "ON_ERROR_STOP=1", "-Atc", sql)
	}
	dsn := func(id string) string {
		t.Helper()
		address := mustDocker("port", id, "5432/tcp")
		if !strings.HasPrefix(address, "127.0.0.1:") || strings.Contains(address, "\n") {
			t.Fatalf("unexpected loopback mapping: %q", address)
		}
		return "postgres://promotion_owner:promotion-ci-owner@" + address + "/promotion_fixture?sslmode=disable"
	}
	wait("primary TCP readiness", func() bool { return ready(primary) })
	admin(primary, "CREATE ROLE promotion_owner LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD 'promotion-ci-owner'; CREATE ROLE promotion_replica LOGIN REPLICATION PASSWORD 'promotion-ci-replica'; CREATE ROLE ruxbase_anon NOLOGIN; CREATE ROLE ruxbase_authenticated NOLOGIN; CREATE ROLE ruxbase_api NOLOGIN; ALTER DATABASE promotion_fixture OWNER TO promotion_owner")
	// The fixture uses a private Docker network and a throwaway replication
	// credential. Only the replication login is granted this HBA rule.
	mustDocker("exec", primary, "sh", "-ec", "printf '\\nhost replication promotion_replica all scram-sha-256\\n' >> \"$PGDATA/pg_hba.conf\"")
	if admin(primary, "SELECT pg_reload_conf()") != "t" {
		t.Fatal("failed to reload primary HBA")
	}

	db, err := dbx.Open("pgx", dsn(primary))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	captureFixtureExec(t, ctx, db, "CREATE TABLE public.capture_promotion (id text PRIMARY KEY)")
	attachCaptureFixture(t, ctx, db, "capture_promotion", "promotion")
	prepareRealtimeDurabilityFixture(t, ctx, db)
	// Take a physical base backup with streaming WAL. The backup is taken
	// before the source rows and manifest streams below are committed.
	standby := mustDocker("run", "--pull=never", "--label", label, "-d", "--network", network, "-p", "127.0.0.1::5432", "--entrypoint", "bash", image, "-ec", `mkdir -p "$PGDATA"
chown postgres:postgres "$PGDATA"
chmod 700 "$PGDATA"
gosu postgres pg_basebackup -w -R -X stream -c fast -D "$PGDATA" -d 'host=primary port=5432 user=promotion_replica password=promotion-ci-replica application_name=promotion_standby'
exec gosu postgres postgres -c fsync=on -c synchronous_commit=on -c full_page_writes=on -c hot_standby=on`)
	t.Cleanup(func() {
		if t.Failed() {
			cleanupCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			out, _ := exec.CommandContext(cleanupCtx, "docker", "logs", "--tail", "100", standby).CombinedOutput()
			t.Logf("standby log: %s", out)
		}
		cleanup("rm", "-f", "-v", standby)
	})
	wait("standby TCP readiness", func() bool { return ready(standby) })
	wait("streaming standby", func() bool {
		out, err := docker("exec", standby, "psql", "-X", "-U", "postgres", "-d", "promotion_fixture", "-Atc", "SELECT pg_is_in_recovery() AND EXISTS (SELECT 1 FROM pg_stat_wal_receiver WHERE status = 'streaming')")
		return err == nil && out == "t"
	})

	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_promotion VALUES ('committed')")
	scope := syncjournal.CursorScope{Generation: "before-promotion", Principal: "user", Tenant: "tenant", Collection: "promotion", PolicyRevision: "policy"}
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
		t.Fatalf("stage acknowledged: %+v %v", acked, err)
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
		t.Fatalf("expected two manifest rows, got %d", len(expected))
	}
	// This is an explicit catch-up barrier, not a claim of zero RPO under
	// arbitrary asynchronous failover. All acknowledged writes precede it.
	barrier := admin(primary, "SELECT pg_current_wal_flush_lsn()::text")
	replica, err := dbx.Open("pgx", dsn(standby))
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	wait("standby replay of committed WAL barrier", func() bool {
		var caughtUp bool
		err := replica.NewQuery("SELECT pg_is_in_recovery() AND COALESCE(pg_last_wal_replay_lsn() >= CAST({:barrier} AS pg_lsn), false)").Bind(dbx.Params{"barrier": barrier}).WithContext(ctx).Row(&caughtUp)
		return err == nil && caughtUp
	})
	verifyRealtimeDurabilityFixture(t, ctx, replica)
	if !slices.Equal(expected, readState(replica)) {
		t.Fatal("replica manifest rows differ before promotion")
	}
	_, err = replica.NewQuery("INSERT INTO public.capture_promotion VALUES ('forbidden-on-standby')").WithContext(ctx).Execute()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
		t.Fatalf("standby was not demonstrably read-only: %v", err)
	}

	// Abort an in-flight source mutation. Destroy the primary container AND
	// its anonymous storage before promotion, so it cannot be restarted.
	var fenceAt time.Time
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("INSERT INTO public.capture_promotion VALUES ('uncommitted')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		if err := writeRealtimeDurabilityFixture(ctx, tx, "uncommitted"); err != nil {
			return err
		}
		fenceAt = time.Now()
		mustDocker("kill", "--signal=KILL", primary)
		if state := mustDocker("inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", primary); state != "false 137" {
			t.Fatalf("primary was not abruptly stopped: %q", state)
		}
		mustDocker("rm", "-v", primary)
		primaryRemoved = true
		return nil
	})
	if fenceAt.IsZero() || err == nil || !primaryRemoved {
		t.Fatalf("primary fencing did not abort the transaction: %v", err)
	}
	if ids := mustDocker("ps", "-aq", "--no-trunc", "--filter", "id="+primary); ids != "" {
		t.Fatalf("old primary remains present: %s", ids)
	}
	probeCtx, stopProbe := context.WithTimeout(ctx, 5*time.Second)
	var one int
	err = db.NewQuery("SELECT 1").WithContext(probeCtx).Row(&one)
	stopProbe()
	if err == nil {
		t.Fatal("old primary endpoint remains reachable")
	}
	if admin(standby, "SELECT pg_promote(true, 30)") != "t" {
		t.Fatal("standby promotion failed")
	}
	if admin(standby, "SELECT NOT pg_is_in_recovery()") != "t" {
		t.Fatal("promoted node remains in recovery")
	}
	verifyRealtimeDurabilityFixture(t, ctx, replica)
	if !slices.Equal(expected, readState(replica)) {
		t.Fatal("durable pending or acknowledged manifest state changed during promotion")
	}
	var ids []string
	if err := replica.NewQuery("SELECT id FROM public.capture_promotion ORDER BY id").WithContext(ctx).Column(&ids); err != nil || !slices.Equal(ids, []string{"committed"}) {
		t.Fatalf("source rows after promotion: %v %v", ids, err)
	}
	var journal []string
	if err := replica.NewQuery("SELECT operation || ':' || record_id FROM public._sync_journal WHERE collection_id = 'promotion' ORDER BY sequence").WithContext(ctx).Column(&journal); err != nil || !slices.Equal(journal, []string{"create:committed"}) {
		t.Fatalf("journal after promotion: %v %v", journal, err)
	}

	// Simulate the mandatory externally controlled epoch rotation. Old
	// scopes must be rejected when the current server scope is supplied.
	// Never reuse a pre-promotion journal window across the timeline change.
	scope.Generation = "after-promotion"
	fresh, err := syncjournal.NewVisibility(scope, captureFixtureSnapshot(t, ctx, replica), ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncjournal.StageManifest(ctx, replica, pendingStream, "", fresh); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("old pending stream accepted under new epoch: %v", err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, replica, scope, ackedStream, acked.AckID); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("old ACK accepted under new epoch: %v", err)
	}
	stream, err := syncjournal.OpenManifestStream(ctx, replica, scope)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := syncjournal.StageManifest(ctx, replica, stream, "", fresh)
	if err != nil || delivery.AckID == "" || !slices.Equal(delivery.Delta.Visible, ids) {
		t.Fatalf("new epoch baseline: %+v %v", delivery, err)
	}
	for range 2 {
		if err := syncjournal.AcknowledgeManifest(ctx, replica, scope, stream, delivery.AckID); err != nil {
			t.Fatal(err)
		}
	}
	lower := captureFixtureSnapshot(t, ctx, replica)
	captureFixtureExec(t, ctx, replica, "INSERT INTO public.capture_promotion VALUES ('after-promotion')")
	captureFixtureChanges(t, ctx, replica, "promotion", lower, "create:after-promotion")
	t.Logf("standby_promotion_observation barrier_lsn=%s acknowledged_source_losses=0 uncommitted_source_survivors=0 old_primary_removed=true epoch_rotated=true legacy_durability_verified=true fence_to_reconciled_ms=%d", barrier, time.Since(fenceAt).Milliseconds())
}
