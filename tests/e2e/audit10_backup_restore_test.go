package e2e_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// This fixture is intentionally offline and bounded. Never run against a
// live database. Logical restore requires an explicit maintenance boundary.
func TestAudit10ScopeABackupRestore(t *testing.T) {
	profile := os.Getenv("RUXBASE_AUDIT10_RESTORE")
	perTenant := 256
	switch profile {
	case "":
		t.Skip("opt-in isolated restore diagnostic")
	case "1": // hosted CI smoke
	case "lifecycle":
		perTenant = 4096
	default:
		t.Fatal("unknown restore profile")
	}
	totalRows := 2 * perTenant
	u, err := url.Parse(os.Getenv(tests.TestDatabaseURLEnv))
	if err != nil || u == nil || u.Scheme != "postgres" || u.User == nil ||
		u.User.Username() != "ruxbase_app" || u.Hostname() != "127.0.0.1" ||
		u.Path != "/ruxbase_test" || os.Getenv("AUDIT10_DISPOSABLE_HOST") != "YES" {
		t.Fatal("explicit disposable loopback fixture database required")
	}
	for _, name := range []string{core.PgDumpEnv, core.PgRestoreEnv} {
		if os.Getenv(name) == "" {
			t.Fatalf("explicit PostgreSQL tool required: %s", name)
		}
	}
	t.Setenv("RUXBASE_RLS_STRICT", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	source, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Cleanup()
	db := source.ConcurrentDB().(*dbx.DB)
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	rule := ""
	col := core.NewBaseCollection("audit10_restore_records")
	col.ListRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := source.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.AttachCapture(ctx, tx, col.Name, col.Id)
	}); err != nil {
		t.Fatal(err)
	}
	own, err := source.CreateTenant("Restore Own", "audit10-restore-own")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := source.CreateTenant("Restore Foreign", "audit10-restore-foreign")
	if err != nil {
		t.Fatal(err)
	}
	user := ephemeralUser(t, source, "audit10-restore@example.test", own.Id)
	var want []string
	for i, tenant := range []string{own.Id, foreign.Id} {
		prefix := fmt.Sprintf("r%d", i)
		if _, err := db.NewQuery(`INSERT INTO public.audit10_restore_records (id, tenant_id, title)
			SELECT CAST({:prefix} AS text) || lpad(n::text, 13, '0'), {:tenant}, repeat('x',128)
			FROM generate_series(0, CAST({:last} AS integer)) AS n`).Bind(dbx.Params{"prefix": prefix, "tenant": tenant, "last": perTenant - 1}).WithContext(ctx).Execute(); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			for n := range perTenant {
				want = append(want, fmt.Sprintf("%s%013d", prefix, n))
			}
		}
	}
	old, err := core.ReadExperimentalSyncVisibility(ctx, source, user, own.Id, col.Id, "before-restore", "policy-1")
	if err != nil || !slices.Equal(old.IDs(), want) {
		t.Fatalf("initial visibility mismatch: %v", err)
	}
	pendingStream, err := syncjournal.OpenManifestStream(ctx, db, old.Scope())
	if err != nil {
		t.Fatal(err)
	}
	pending, err := syncjournal.StageManifest(ctx, db, pendingStream, "", old)
	if err != nil {
		t.Fatal(err)
	}
	type restorePrincipal struct {
		userID, tenant, stream, ack string
		old                         syncjournal.Visibility
	}
	otherOwn := ephemeralUser(t, source, "audit10-restore-own2@example.test", own.Id)
	otherOld, err := core.ReadExperimentalSyncVisibility(ctx, source, otherOwn, own.Id, col.Id, "before-restore", "policy-1")
	if err != nil || !slices.Equal(otherOld.IDs(), want) {
		t.Fatalf("second principal visibility mismatch: %v", err)
	}
	ackedStream, err := syncjournal.OpenManifestStream(ctx, db, otherOld.Scope())
	if err != nil {
		t.Fatal(err)
	}
	acked, err := syncjournal.StageManifest(ctx, db, ackedStream, "", otherOld)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, otherOld.Scope(), ackedStream, acked.AckID); err != nil {
		t.Fatal(err)
	}
	var extra []restorePrincipal
	extra = append(extra, restorePrincipal{otherOwn.Id, own.Id, ackedStream, acked.AckID, otherOld})
	for i := range 2 {
		u := ephemeralUser(t, source, fmt.Sprintf("audit10-restore-foreign%d@example.test", i), foreign.Id)
		v, err := core.ReadExperimentalSyncVisibility(ctx, source, u, foreign.Id, col.Id, "before-restore", "policy-1")
		expected := make([]string, perTenant)
		for n := range expected {
			expected[n] = fmt.Sprintf("r1%013d", n)
		}
		if err != nil || !slices.Equal(v.IDs(), expected) {
			t.Fatalf("foreign visibility mismatch: %v", err)
		}
		stream, err := syncjournal.OpenManifestStream(ctx, db, v.Scope())
		if err != nil {
			t.Fatal(err)
		}
		delivery, err := syncjournal.StageManifest(ctx, db, stream, "", v)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := syncjournal.AcknowledgeManifest(ctx, db, v.Scope(), stream, delivery.AckID); err != nil {
				t.Fatal(err)
			}
		}
		extra = append(extra, restorePrincipal{u.Id, foreign.Id, stream, delivery.AckID, v})
	}
	// Sentinel rows use real durability schema; synthetic, not endpoint traffic.
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		for _, query := range []string{
			"INSERT INTO public._realtime_events (id,source,op,collection_id,record_id,snapshot) VALUES ('audit10-cut','hooks','delete',{:collection},'audit10-deleted',jsonb_build_object('id','audit10-deleted'))",
			"INSERT INTO public._realtime_replay_gaps (collection_id,gap_at) VALUES ({:collection},clock_timestamp())",
			"INSERT INTO public._sync_delete_receipts (receipt_key,request_hash) VALUES (repeat('b',64),repeat('c',64))",
		} {
			if _, err := tx.NewQuery(query).Bind(dbx.Params{"collection": col.Id}).WithContext(ctx).Execute(); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		query string
		want  int
	}{
		{"SELECT count(*) FROM public.audit10_restore_records", totalRows},
		{"SELECT count(*) FROM public._sync_journal", totalRows},
		{"SELECT count(*) FROM public._sync_manifest_streams", 4},
		{"SELECT count(*) FROM public._sync_manifest_streams WHERE ack_id <> '' AND pending_id = ''", 2},
		{"SELECT count(*) FROM public._sync_manifest_streams WHERE pending_id <> '' AND ack_id = ''", 2},
		{"SELECT count(*) FROM public._realtime_events WHERE id = 'audit10-cut'", 1},
		{"SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id = {:collection}", 1},
		{"SELECT count(*) FROM public._sync_delete_receipts WHERE receipt_key = repeat('b',64)", 1},
	} {
		var n int
		if err := db.NewQuery(check.query).Bind(dbx.Params{"collection": col.Id}).WithContext(ctx).Row(&n); err != nil || n != check.want {
			t.Fatalf("invalid backup cut inventory: %d want %d: %v", n, check.want, err)
		}
	}
	var databaseBytes int64
	if err := db.NewQuery("SELECT pg_database_size(current_database())").WithContext(ctx).Row(&databaseBytes); err != nil || databaseBytes <= 0 || databaseBytes > 1<<30 {
		t.Fatalf("restore source database envelope exceeded: %d %v", databaseBytes, err)
	}
	// Compare exact persisted contents at the quiescent cut, including
	// historical xid8 values and pending/ack payloads, before any repair.
	fingerprint := func(builder dbx.Builder) [6][32]byte {
		t.Helper()
		queries := []string{
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id)::text, '[]') FROM public.audit10_restore_records t",
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY sequence)::text, '[]') FROM public._sync_journal t",
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY stream_id)::text, '[]') FROM public._sync_manifest_streams t",
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id)::text, '[]') FROM public._realtime_events t",
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY collection_id)::text, '[]') FROM public._realtime_replay_gaps t",
			"SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY receipt_key)::text, '[]') FROM public._sync_delete_receipts t",
		}
		var hashes [6][32]byte
		for i, query := range queries {
			var raw string
			if err := builder.NewQuery(query).WithContext(ctx).Row(&raw); err != nil {
				t.Fatal(err)
			}
			hashes[i] = sha256.Sum256([]byte(raw))
		}
		return hashes
	}
	cut := fingerprint(db)
	var sourceOID string
	if err := db.NewQuery("SELECT relation_id::text FROM public._sync_capture_registry WHERE collection_id = {:id}").
		Bind(dbx.Params{"id": col.Id}).WithContext(ctx).Row(&sourceOID); err != nil {
		t.Fatal(err)
	}
	backupStart := time.Now()
	if err := source.CreateBackup(ctx, "audit10-scope-a.zip"); err != nil {
		t.Fatal(err)
	}
	backupFinished := time.Now()
	archive := filepath.Join(source.DataDir(), core.LocalBackupsDirName, "audit10-scope-a.zip")
	info, err := os.Stat(archive)
	if err != nil || info.Size() <= 0 || info.Size() > 256<<20 {
		t.Fatalf("missing backup archive: %v", err)
	}
	// Exactly one acknowledged source write and ACK advancement after
	// the backup cut. These are deliberately outside the restored cut.
	const postCutID = "r09999999999999"
	if _, err := db.NewQuery("INSERT INTO public.audit10_restore_records (id, tenant_id) VALUES ({:id}, {:tenant})").
		Bind(dbx.Params{"id": postCutID, "tenant": own.Id}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, old.Scope(), pendingStream, pending.AckID); err != nil {
		t.Fatal(err)
	}
	if fingerprint(db) == cut {
		t.Fatal("post-cut state did not change")
	}
	target, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(target.Name)
	if target.URL == source.DatabaseURL() {
		t.Fatal("restore target must differ from source")
	}
	dataDir := t.TempDir()
	restoreStart := time.Now()
	if err := core.RestoreBackupArchive(ctx, archive, target.URL, "", dataDir); err != nil {
		t.Fatal(err)
	}
	raw, err := dbx.Open("pgx", target.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if fingerprint(raw) != cut {
		t.Fatal("restored backup-cut source, journal or manifest differs")
	}
	var count int
	if err := raw.NewQuery("SELECT count(*) FROM public.audit10_restore_records WHERE id = {:id}").
		Bind(dbx.Params{"id": postCutID}).WithContext(ctx).Row(&count); err != nil || count != 0 {
		t.Fatalf("post-cut write appeared in restored backup: %d %v", count, err)
	}
	// pg_dump --no-privileges and relation OID remapping require explicit
	// offline repair. Do not expose routes or start an app before this.
	var mapped struct {
		Recorded string `db:"recorded"`
		Actual   string `db:"actual"`
	}
	if err := raw.NewQuery(`SELECT relation_id::text AS recorded,
		'public.audit10_restore_records'::regclass::oid::text AS actual
		FROM public._sync_capture_registry WHERE collection_id = {:id}`).
		Bind(dbx.Params{"id": col.Id}).WithContext(ctx).One(&mapped); err != nil || mapped.Recorded != sourceOID || mapped.Actual == mapped.Recorded {
		t.Fatalf("expected logical restore OID remapping: %+v %v", mapped, err)
	}
	if err := raw.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery(`SET LOCAL lock_timeout = '2s'; SET LOCAL statement_timeout = '30s'; LOCK TABLE public._sync_capture_registry IN ACCESS EXCLUSIVE MODE;
			LOCK TABLE public.audit10_restore_records IN ACCESS EXCLUSIVE MODE;
			REVOKE ALL ON public._sync_capture_registry, public._sync_journal, public._sync_manifest_streams,
				public._realtime_replay_gaps, public._sync_delete_receipts FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
			REVOKE ALL ON SEQUENCE public._sync_journal_sequence_seq FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
			REVOKE ALL ON FUNCTION public._sync_capture_row() FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api`).WithContext(ctx).Execute(); err != nil {
			return err
		}
		var valid int
		if err := tx.NewQuery(`SELECT count(*) FROM pg_trigger WHERE tgrelid = 'public.audit10_restore_records'::regclass
			AND tgfoid = 'public._sync_capture_row()'::regprocedure AND tgenabled IN ('O', 'A')
			AND ((tgname = 'ruxbase_sync_capture' AND tgtype = 29) OR (tgname = 'ruxbase_sync_no_truncate' AND tgtype = 34))`).
			WithContext(ctx).Row(&valid); err != nil || valid != 2 {
			return fmt.Errorf("restored trigger identity invalid: %d %v", valid, err)
		}
		res, err := tx.NewQuery(`UPDATE public._sync_capture_registry
			SET relation_id = 'public.audit10_restore_records'::regclass
			WHERE collection_id = {:id} AND relation_id::text = {:old}`).
			Bind(dbx.Params{"id": col.Id, "old": sourceOID}).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return fmt.Errorf("repair did not update exact registry row")
		}
		_, deleted, err := syncjournal.ResetCaptureHistory(ctx, tx, col.Id, syncjournal.MaxHistoryResetRows)
		if err != nil || deleted != int64(totalRows) {
			return fmt.Errorf("old journal history not removed: %d %v", deleted, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	restored := core.NewBaseApp(core.BaseAppConfig{
		DataDir: dataDir, DatabaseURL: target.URL, EncryptionEnv: "pb_test_env",
		DataMaxOpenConns: 4, AuxMaxOpenConns: 2,
	})
	if err := restored.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer restored.ClearBootstrap()
	if !restored.IsRLSStrict() {
		t.Fatal("restored strict mode missing")
	}
	for _, role := range []string{"ruxbase_anon", "ruxbase_authenticated", "ruxbase_api"} {
		var allowed bool
		if err := restored.DB().NewQuery(`SELECT EXISTS (
			SELECT 1 FROM unnest(ARRAY['public._sync_capture_registry','public._sync_journal',
				'public._sync_manifest_streams','public._realtime_replay_gaps','public._sync_delete_receipts']) AS t(name)
			WHERE has_table_privilege({:role}, t.name, 'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER'))
			OR has_sequence_privilege({:role}, 'public._sync_journal_sequence_seq', 'USAGE,SELECT,UPDATE')
			OR has_function_privilege({:role}, 'public._sync_capture_row()', 'EXECUTE')`).
			Bind(dbx.Params{"role": role}).WithContext(ctx).Row(&allowed); err != nil || allowed {
			t.Fatalf("restored restricted role has capture privilege: %s %v", role, err)
		}
	}
	freshUser, err := restored.FindRecordById("users", user.Id)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := core.ReadExperimentalSyncVisibility(ctx, restored, freshUser, own.Id, col.Id, "after-restore", "policy-1")
	if err != nil || fresh.Scope() == old.Scope() || !slices.Equal(fresh.IDs(), want) {
		t.Fatalf("restored baseline mismatch: %v", err)
	}
	rdb := restored.ConcurrentDB().(*dbx.DB)
	if _, err := syncjournal.StageManifest(ctx, rdb, pendingStream, "", fresh); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("old pending stream accepted: %v", err)
	}
	for _, principal := range extra {
		restoredUser, err := restored.FindRecordById("users", principal.userID)
		if err != nil {
			t.Fatal(err)
		}
		v, err := core.ReadExperimentalSyncVisibility(ctx, restored, restoredUser, principal.tenant, col.Id, "after-restore", "policy-1")
		if err != nil || v.Scope() == principal.old.Scope() || !slices.Equal(v.IDs(), principal.old.IDs()) {
			t.Fatalf("restored principal visibility mismatch: %v", err)
		}
		if _, err := syncjournal.StageManifest(ctx, rdb, principal.stream, "", v); !errors.Is(err, syncjournal.ErrManifestReset) {
			t.Fatalf("old stream accepted: %v", err)
		}
		if err := syncjournal.AcknowledgeManifest(ctx, rdb, v.Scope(), principal.stream, principal.ack); !errors.Is(err, syncjournal.ErrManifestReset) {
			t.Fatalf("old ACK accepted: %v", err)
		}
		newStream, err := syncjournal.OpenManifestStream(ctx, rdb, v.Scope())
		if err != nil {
			t.Fatal(err)
		}
		d, err := syncjournal.StageManifest(ctx, rdb, newStream, "", v)
		if err != nil || !slices.Equal(d.Delta.Visible, principal.old.IDs()) {
			t.Fatalf("new principal baseline mismatch: %v", err)
		}
		if err := syncjournal.AcknowledgeManifest(ctx, rdb, v.Scope(), newStream, d.AckID); err != nil {
			t.Fatal(err)
		}
	}
	if err := syncjournal.AcknowledgeManifest(ctx, rdb, fresh.Scope(), pendingStream, pending.AckID); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("old pending ACK accepted: %v", err)
	}
	afterRepair := fingerprint(rdb)
	for _, index := range []int{0, 3, 4, 5} {
		if afterRepair[index] != cut[index] {
			t.Fatal("offline repair altered source or legacy durability inventory")
		}
	}
	stream, err := syncjournal.OpenManifestStream(ctx, rdb, fresh.Scope())
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := syncjournal.StageManifest(ctx, rdb, stream, "", fresh)
	if err != nil || !slices.Equal(delivery.Delta.Visible, want) {
		t.Fatalf("new stream mismatch: %v", err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, rdb, fresh.Scope(), stream, delivery.AckID); err != nil {
		t.Fatal(err)
	}
	lower, err := syncjournal.Snapshot(ctx, rdb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rdb.NewQuery("INSERT INTO public.audit10_restore_records (id, tenant_id) VALUES ({:id}, {:tenant})").
		Bind(dbx.Params{"id": postCutID, "tenant": own.Id}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	upper, err := syncjournal.Snapshot(ctx, rdb)
	if err != nil {
		t.Fatal(err)
	}
	page, err := syncjournal.ReadPage(ctx, rdb, col.Id, lower, upper, syncjournal.Position{}, 10)
	if err != nil || page.More || len(page.Changes) != 1 || page.Changes[0].RecordID != postCutID || page.Changes[0].Operation != "create" {
		t.Fatalf("post-restore capture mismatch: %+v %v", page, err)
	}
	if elapsed := time.Since(restoreStart); elapsed > 15*time.Minute {
		t.Fatalf("restore exceeded approved fixture budget: %s", elapsed)
	}
	t.Logf("audit10_restore_observation source_rows=%d journal_cut_rows=%d acknowledged_streams=2 pending_streams=2 backup_cut_verified=true post_cut_source_writes=1 post_cut_ack_advancements=1 oid_rebound=true old_history_removed=%d restricted_acl_verified=true epoch_rotated=true old_stream_rejected=true old_ack_rejected=true fresh_baseline_verified=true new_capture_verified=true archive_bytes=%d backup_ms=%d backup_age_at_restore_ms=%d restore_to_reconciled_ms=%d scope=offline_logical_fixture_diagnostic",
		totalRows, totalRows, totalRows, info.Size(), backupFinished.Sub(backupStart).Milliseconds(), restoreStart.Sub(backupFinished).Milliseconds(), time.Since(restoreStart).Milliseconds())
	t.Logf("audit10_restore_lifecycle profile=%s principals=4 tenants=2 legacy_cut_verified=true receipts_preserved=true database_bytes=%d", profile, databaseBytes)
}
