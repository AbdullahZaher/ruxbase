package verifier

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestPostgreSQL_SoakRLSVerifierLifecycleAndFailures validates the full W11-05
// workload + intent/ack ledger + RLS-aware verifier + failure-mode classifications
// against a real disposable PostgreSQL 17/18 database.
func TestPostgreSQL_SoakRLSVerifierLifecycleAndFailures(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatalf("failed creating disposable test app: %v", err)
	}
	defer app.Cleanup()

	// Ensure a staging superuser exists in the disposable test app
	suCol, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatalf("find _superusers: %v", err)
	}
	su := core.NewRecord(suCol)
	su.SetEmail("soak-pg-test@staging.invalid")
	su.SetPassword("SoakSuperTestPass!2026")
	if err := app.Save(su); err != nil {
		t.Fatalf("save superuser: %v", err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	client := journeys.NewHTTPClient(15 * time.Second)
	fx, err := journeys.EnsureFixtures(ctx, client, srv.URL, "soak-pg-test@staging.invalid", "SoakSuperTestPass!2026", 3, app)
	if err != nil {
		t.Fatalf("EnsureFixtures: %v", err)
	}

	campDir := t.TempDir()
	const cid = "W11-05-PG-INTEGRATION"
	store, err := state.Open(campDir, cid, "pilot", time.Hour)
	if err != nil {
		t.Fatalf("state.Open: %v", err)
	}
	if err := state.WriteJSON(filepath.Join(campDir, "worker-heartbeat.json"), state.WorkerHeartbeat{
		CampaignID:       cid,
		PID:              1,
		StartedAtUTC:     time.Now().UTC().Format(time.RFC3339),
		LastHeartbeatUTC: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	// Run concurrent mixed journeys (create, update, delete, read, negative cross-tenant)
	runner := journeys.NewRunner(client, srv.URL, fx, store)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(id+10), 42))
			for range 12 {
				out := runner.ExecuteMixed(ctx, rng, 0.45)
				if out.CrossTenantLk || out.LedgerPersistErr {
					t.Errorf("unexpected critical violation during journey: %+v", out)
				}
			}
		}(w)
	}
	wg.Wait()

	// Open real pgxpool using the non-superuser disposable test role (same as ruxbase_app)
	pool, err := pgxpool.New(ctx, app.DatabaseURL())
	if err != nil {
		t.Fatalf("open pgxpool: %v", err)
	}
	defer pool.Close()

	// 1. Happy path: owner-visible + HTTP tenant + Strict-RLS SQL verification must PASS cleanly
	rep := RunIntegrityCheck(ctx, CheckOptions{
		Client:        client,
		BaseURL:       srv.URL,
		SuperToken:    fx.SuperToken(),
		Fixtures:      fx,
		Pool:          pool,
		EvidenceDir:   campDir,
		CampaignID:    cid,
		FullReconcile: true,
	})
	if !rep.Passed || rep.VerificationIncomplete {
		t.Fatalf("expected clean integrity verification PASS on real PG, got %+v", rep)
	}
	if rep.ConfirmedMissingRows != 0 || rep.CorruptedChecksumRows != 0 || !rep.RLSEnabled || !rep.WorkerCampaignMatch {
		t.Fatalf("unexpected verification counters: %+v", rep)
	}
	if rep.HTTPVerifiedRows == 0 || rep.HTTPCrossTenantDenied == 0 {
		t.Fatalf("expected live HTTP & cross-tenant RLS checks to execute, got %+v", rep)
	}

	// 2. Simulate restricted non-owner monitoring role under RLS -> MUST report HIDDEN_BY_RLS, NEVER ConfirmedMissingRows
	monRole := fmt.Sprintf("ruxbase_t_mon_%d", time.Now().UnixNano()%1000000)
	if _, err := pool.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD 'monpass'", monRole)); err != nil {
		t.Fatalf("create temp non-owner monitor role: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, fmt.Sprintf("REVOKE ALL ON ALL TABLES IN SCHEMA public FROM %s", monRole))
		_, _ = pool.Exec(ctx, fmt.Sprintf("REVOKE USAGE ON SCHEMA public FROM %s", monRole))
		_, _ = pool.Exec(ctx, fmt.Sprintf("DROP ROLE IF EXISTS %s", monRole))
	}()
	_, _ = pool.Exec(ctx, fmt.Sprintf("GRANT USAGE ON SCHEMA public TO %s; GRANT SELECT ON soak_items, _jobs, _outbox_events TO %s;", monRole, monRole))

	monCfg := pool.Config().Copy()
	monCfg.ConnConfig.User = monRole
	monCfg.ConnConfig.Password = "monpass"
	monPool, err := pgxpool.NewWithConfig(ctx, monCfg)
	if err != nil {
		t.Fatalf("open non-owner monitor pool: %v", err)
	}
	defer monPool.Close()

	repMon := RunIntegrityCheck(ctx, CheckOptions{
		Client:        client,
		BaseURL:       srv.URL,
		SuperToken:    fx.SuperToken(),
		Pool:          monPool,
		EvidenceDir:   campDir,
		CampaignID:    cid,
		FullReconcile: true,
	})
	if repMon.Passed || !repMon.VerificationIncomplete || repMon.DirectSQLVisibility != "HIDDEN_BY_RLS" {
		t.Fatalf("expected HIDDEN_BY_RLS + VerificationIncomplete on restricted monitor role, got %+v", repMon)
	}
	if repMon.ConfirmedMissingRows != 0 || repMon.HiddenByRLS == 0 {
		t.Fatalf("monitor role must classify RLS-masked rows as HiddenByRLS (not ConfirmedMissingRows), got %+v", repMon)
	}

	// 3. Permission denied (SQLSTATE 42501) -> PermissionErrors > 0, VerificationIncomplete = true
	_, _ = pool.Exec(ctx, fmt.Sprintf("REVOKE SELECT ON soak_items FROM %s;", monRole))
	repPerm := RunIntegrityCheck(ctx, CheckOptions{
		Client:        client,
		BaseURL:       srv.URL,
		SuperToken:    fx.SuperToken(),
		Pool:          monPool,
		EvidenceDir:   campDir,
		CampaignID:    cid,
		FullReconcile: true,
	})
	if repPerm.Passed || !repPerm.VerificationIncomplete || repPerm.PermissionErrors == 0 {
		t.Fatalf("expected NO_SELECT_PRIVILEGE / PermissionErrors > 0, got %+v", repPerm)
	}

	// 4. Actual checksum mismatch in PostgreSQL -> CorruptedChecksumRows == 1, Passed == false
	var sampleID, origChecksum string
	if err := pool.QueryRow(ctx, "SELECT id, checksum FROM soak_items WHERE op_id LIKE 'op-%' OR op_id LIKE 'upd-%' LIMIT 1").Scan(&sampleID, &origChecksum); err == nil && sampleID != "" {
		_, _ = pool.Exec(ctx, "UPDATE soak_items SET checksum = 'deadbeefcorrupted' WHERE id = $1", sampleID)
		repCorrupt := RunIntegrityCheck(ctx, CheckOptions{
			Client:        client,
			BaseURL:       srv.URL,
			SuperToken:    fx.SuperToken(),
			Pool:          pool,
			EvidenceDir:   campDir,
			CampaignID:    cid,
			FullReconcile: true,
		})
		if repCorrupt.Passed || repCorrupt.CorruptedChecksumRows == 0 {
			t.Fatalf("expected checksum mismatch failure, got %+v", repCorrupt)
		}
		// Restore checksum and test actual confirmed missing row
		_, _ = pool.Exec(ctx, "DELETE FROM soak_items WHERE id = $1", sampleID)
		repMissing := RunIntegrityCheck(ctx, CheckOptions{
			Client:        client,
			BaseURL:       srv.URL,
			SuperToken:    fx.SuperToken(),
			Pool:          pool,
			EvidenceDir:   campDir,
			CampaignID:    cid,
			FullReconcile: true,
		})
		if repMissing.Passed || repMissing.ConfirmedMissingRows == 0 {
			t.Fatalf("expected ConfirmedMissingRows > 0 when committed row deleted directly in PG, got %+v", repMissing)
		}
	}

	// 5. Connection pool failure -> ConnectionErrors > 0, VerificationIncomplete = true
	closedPool, _ := pgxpool.New(ctx, app.DatabaseURL())
	closedPool.Close()
	repConn := RunIntegrityCheck(ctx, CheckOptions{
		Client:        client,
		BaseURL:       srv.URL,
		SuperToken:    fx.SuperToken(),
		Pool:          closedPool,
		EvidenceDir:   campDir,
		CampaignID:    cid,
		FullReconcile: true,
	})
	if repConn.Passed || !repConn.VerificationIncomplete || (repConn.ConnectionErrors == 0 && repConn.QueryErrors == 0) {
		t.Fatalf("expected closed-pool connection/query error classification, got %+v", repConn)
	}
}

// TestPostgreSQL_ConcurrentLedgerConsistencyAndDrainMatrix exercises all 14 deterministic
// real-PostgreSQL scenarios for W11-05-FINAL-P1-02 across standard and Strict-RLS runs.
func TestPostgreSQL_ConcurrentLedgerConsistencyAndDrainMatrix(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatalf("failed creating disposable test app: %v", err)
	}
	defer app.Cleanup()

	suCol, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatalf("find _superusers: %v", err)
	}
	su := core.NewRecord(suCol)
	su.SetEmail("soak-pg-matrix@staging.invalid")
	su.SetPassword("SoakSuperMatrixPass!2026")
	if err := app.Save(su); err != nil {
		t.Fatalf("save superuser: %v", err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	client := journeys.NewHTTPClient(15 * time.Second)
	fx, err := journeys.EnsureFixtures(ctx, client, srv.URL, "soak-pg-matrix@staging.invalid", "SoakSuperMatrixPass!2026", 3, app)
	if err != nil {
		t.Fatalf("EnsureFixtures: %v", err)
	}

	pool, err := pgxpool.New(ctx, app.DatabaseURL())
	if err != nil {
		t.Fatalf("open pgxpool: %v", err)
	}
	defer pool.Close()

	newCamp := func(t *testing.T, name string) (string, *state.Store) {
		t.Helper()
		dir := t.TempDir()
		st, err := state.Open(dir, name, "pilot", time.Hour)
		if err != nil {
			t.Fatalf("state.Open(%s): %v", name, err)
		}
		if err := state.WriteJSON(filepath.Join(dir, "worker-heartbeat.json"), state.WorkerHeartbeat{
			CampaignID:       name,
			PID:              1,
			StartedAtUTC:     time.Now().UTC().Format(time.RFC3339),
			LastHeartbeatUTC: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			t.Fatal(err)
		}
		return dir, st
	}

	owner := fx.Users[0]
	httpCreate := func(t *testing.T, opID, title string) string {
		t.Helper()
		st, raw, err := journeys.DoJSON(ctx, client, http.MethodPost,
			srv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records",
			owner.Token, map[string]any{
				"tenant_id": owner.TenantID,
				"owner":     owner.UserID,
				"op_id":     opID,
				"category":  "matrix",
				"seq":       1,
				"amount":    42.5,
				"title":     title,
				"body":      "matrix body",
				"checksum":  journeys.CanonicalRecordChecksum(opID, title),
			})
		if err != nil || st != http.StatusOK {
			t.Fatalf("httpCreate(%s): status=%d err=%v body=%s", opID, st, err, string(raw))
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" {
			t.Fatalf("decode create id: %v (%s)", err, string(raw))
		}
		return out.ID
	}

	httpUpdate := func(t *testing.T, id, opID, title string) {
		t.Helper()
		st, raw, err := journeys.DoJSON(ctx, client, http.MethodPatch,
			srv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id,
			owner.Token, map[string]any{
				"op_id":    opID,
				"title":    title,
				"checksum": journeys.CanonicalRecordChecksum(opID, title),
			})
		if err != nil || st != http.StatusOK {
			t.Fatalf("httpUpdate(%s): status=%d err=%v body=%s", id, st, err, string(raw))
		}
	}

	httpDelete := func(t *testing.T, id string) {
		t.Helper()
		st, raw, err := journeys.DoJSON(ctx, client, http.MethodDelete,
			srv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id,
			owner.Token, nil)
		if err != nil || (st != http.StatusNoContent && st != http.StatusOK) {
			t.Fatalf("httpDelete(%s): status=%d err=%v body=%s", id, st, err, string(raw))
		}
	}

	recordCreateAck := func(t *testing.T, st *state.Store, opID, title string, commitHTTP bool) string {
		t.Helper()
		chk := journeys.CanonicalRecordChecksum(opID, title)
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         opID,
			Phase:        "intent",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			ExpectedText: title,
			ExpectedHash: chk,
		}); err != nil {
			t.Fatal(err)
		}
		ok := commitHTTP
		var id string
		if commitHTTP {
			id = httpCreate(t, opID, title)
		}
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         opID,
			Phase:        "ack",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			EntityID:     id,
			ExpectedText: title,
			ExpectedHash: chk,
			Committed:    &ok,
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}

	baseOpts := func(dir, cid string) CheckOptions {
		return CheckOptions{
			Client:                  client,
			BaseURL:                 srv.URL,
			SuperToken:              fx.SuperToken(),
			Fixtures:                fx,
			Pool:                    pool,
			EvidenceDir:             dir,
			CampaignID:              cid,
			FullReconcile:           true,
			MaxRevalidationAttempts: 3,
			RevalidationDelay:       5 * time.Millisecond,
		}
	}

	t.Run("01_committed_create", func(t *testing.T) {
		dir, st := newCamp(t, "M01")
		recordCreateAck(t, st, "op-m01-c", "Title M01", true)
		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M01"))
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.PhysicallyPresent != 1 || rep.ConfirmedMissingRows != 0 {
			t.Fatalf("01 failed: %+v", rep)
		}
	})

	t.Run("02_inflight_create_commits_after_round0", func(t *testing.T) {
		dir, st := newCamp(t, "M02")
		chk := journeys.CanonicalRecordChecksum("op-m02-c", "Title M02")
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m02-c",
			Phase:        "intent",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			ExpectedText: "Title M02",
			ExpectedHash: chk,
		}); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts(dir, "M02")
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 1 {
				id := httpCreate(t, "op-m02-c", "Title M02")
				ok := true
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m02-c",
					Phase:        "ack",
					Kind:         "record_create",
					TenantID:     owner.TenantID,
					EntityID:     id,
					ExpectedText: "Title M02",
					ExpectedHash: chk,
					Committed:    &ok,
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.PhysicallyPresent != 1 || rep.ConcurrentTransitions == 0 {
			t.Fatalf("02 failed: %+v", rep)
		}
	})

	t.Run("03_inflight_create_rejected_after_round0", func(t *testing.T) {
		dir, st := newCamp(t, "M03")
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m03-c",
			Phase:        "intent",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			ExpectedText: "Title M03",
			ExpectedHash: journeys.CanonicalRecordChecksum("op-m03-c", "Title M03"),
		}); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts(dir, "M03")
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 1 {
				ok := false
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:      "op-m03-c",
					Phase:     "ack",
					Kind:      "record_create",
					TenantID:  owner.TenantID,
					Committed: &ok,
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.UnresolvedInFlightRows != 0 {
			t.Fatalf("03 failed: %+v", rep)
		}
	})

	t.Run("04_inflight_create_unacked_exhausts_budget", func(t *testing.T) {
		dir, st := newCamp(t, "M04")
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m04-stuck",
			Phase:        "intent",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			ExpectedText: "Stuck M04",
			ExpectedHash: journeys.CanonicalRecordChecksum("op-m04-stuck", "Stuck M04"),
		}); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts(dir, "M04")
		opts.MaxRevalidationAttempts = 2
		rep := RunIntegrityCheck(ctx, opts)
		if rep.Passed || !rep.VerificationIncomplete || rep.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || !rep.RevalidationBudgetExhausted || rep.UnresolvedInFlightRows != 1 || rep.ConfirmedMissingRows != 0 {
			t.Fatalf("04 failed: %+v", rep)
		}
	})

	t.Run("04b_continuous_post_snapshot_creates_do_not_starve_periodic_check", func(t *testing.T) {
		dir, st := newCamp(t, "M04B")
		chkInit := journeys.CanonicalRecordChecksum("op-m04b-init", "Title M04B Init")
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m04b-init",
			Phase:        "intent",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			ExpectedText: "Title M04B Init",
			ExpectedHash: chkInit,
		}); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts(dir, "M04B")
		opts.FullReconcile = false
		opts.MaxRevalidationAttempts = 3
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 1 {
				id := httpCreate(t, "op-m04b-init", "Title M04B Init")
				ok := true
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m04b-init",
					Phase:        "ack",
					Kind:         "record_create",
					TenantID:     owner.TenantID,
					EntityID:     id,
					ExpectedText: "Title M04B Init",
					ExpectedHash: chkInit,
					HTTPStatus:   http.StatusOK,
					Committed:    &ok,
				})
				// Start a brand-new post-snapshot create while round 1 runs
				chkNew := journeys.CanonicalRecordChecksum("op-m04b-post", "Title M04B Post")
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m04b-post",
					Phase:        "intent",
					Kind:         "record_create",
					TenantID:     owner.TenantID,
					ExpectedText: "Title M04B Post",
					ExpectedHash: chkNew,
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.UnresolvedInFlightRows != 0 || rep.PhysicallyPresent != 1 || rep.PostSnapshotCreatesObserved < 1 {
			t.Fatalf("04b periodic scoped check failed: %+v", rep)
		}
		// Final drained check MUST fail closed until the post-snapshot op is resolved
		optsFull := baseOpts(dir, "M04B")
		optsFull.FullReconcile = true
		optsFull.MaxRevalidationAttempts = 1
		repUndrained := RunIntegrityCheck(ctx, optsFull)
		if repUndrained.Passed || repUndrained.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" {
			t.Fatalf("04b undrained FullReconcile must fail closed: %+v", repUndrained)
		}
		// Commit post-snapshot op -> FullReconcile verifies both rows
		postID := httpCreate(t, "op-m04b-post", "Title M04B Post")
		ok := true
		_, _ = st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m04b-post",
			Phase:        "ack",
			Kind:         "record_create",
			TenantID:     owner.TenantID,
			EntityID:     postID,
			ExpectedText: "Title M04B Post",
			ExpectedHash: journeys.CanonicalRecordChecksum("op-m04b-post", "Title M04B Post"),
			HTTPStatus:   http.StatusOK,
			Committed:    &ok,
		})
		repDrained := RunIntegrityCheck(ctx, optsFull)
		if !repDrained.Passed || repDrained.StatusLabel != "PASSED" || repDrained.PhysicallyPresent != 2 || repDrained.UnresolvedInFlightRows != 0 {
			t.Fatalf("04b drained FullReconcile failed: %+v", repDrained)
		}
	})

	t.Run("05_concurrent_committed_update_during_sql", func(t *testing.T) {
		dir, st := newCamp(t, "M05")
		id := recordCreateAck(t, st, "op-m05-c", "Title M05 V1", true)
		opts := baseOpts(dir, "M05")
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 0 {
				chk2 := journeys.CanonicalRecordChecksum("op-m05-u", "Title M05 V2")
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m05-u",
					Phase:        "intent",
					Kind:         "record_update",
					TenantID:     owner.TenantID,
					EntityID:     id,
					ExpectedText: "Title M05 V2",
					ExpectedHash: chk2,
				})
				httpUpdate(t, id, "op-m05-u", "Title M05 V2")
				ok := true
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m05-u",
					Phase:        "ack",
					Kind:         "record_update",
					TenantID:     owner.TenantID,
					EntityID:     id,
					ExpectedText: "Title M05 V2",
					ExpectedHash: chk2,
					Committed:    &ok,
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.ConcurrentTransitions == 0 || rep.CorruptedChecksumRows != 0 {
			t.Fatalf("05 failed: %+v", rep)
		}
	})

	t.Run("06_concurrent_unacked_update_stays_incomplete", func(t *testing.T) {
		dir, st := newCamp(t, "M06")
		id := recordCreateAck(t, st, "op-m06-c", "Title M06 V1", true)
		chk2 := journeys.CanonicalRecordChecksum("op-m06-u", "Title M06 V2")
		opts := baseOpts(dir, "M06")
		opts.MaxRevalidationAttempts = 2
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 0 {
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:         "op-m06-u",
					Phase:        "intent",
					Kind:         "record_update",
					TenantID:     owner.TenantID,
					EntityID:     id,
					ExpectedText: "Title M06 V2",
					ExpectedHash: chk2,
				})
				httpUpdate(t, id, "op-m06-u", "Title M06 V2")
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if rep.Passed || !rep.VerificationIncomplete || rep.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || !rep.RevalidationBudgetExhausted || rep.UnresolvedInFlightRows != 1 || rep.CorruptedChecksumRows != 0 {
			t.Fatalf("06 failed: %+v", rep)
		}
	})

	t.Run("07_concurrent_committed_delete_during_sql", func(t *testing.T) {
		dir, st := newCamp(t, "M07")
		id := recordCreateAck(t, st, "op-m07-c", "Title M07", true)
		opts := baseOpts(dir, "M07")
		opts.BeforeSQLVerifyHook = func(round int) {
			if round == 0 {
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:     "op-m07-d",
					Phase:    "intent",
					Kind:     "record_delete",
					TenantID: owner.TenantID,
					EntityID: id,
					Deleted:  true,
				})
				httpDelete(t, id)
				ok := true
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID:      "op-m07-d",
					Phase:     "ack",
					Kind:      "record_delete",
					TenantID:  owner.TenantID,
					EntityID:  id,
					Deleted:   true,
					Committed: &ok,
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.IntentionallyDeleted != 1 || rep.ConfirmedMissingRows != 0 || rep.ConcurrentTransitions == 0 {
			t.Fatalf("07 failed: %+v", rep)
		}
	})

	t.Run("08_concurrent_update_during_http_verify", func(t *testing.T) {
		dir, st := newCamp(t, "M08")
		id := recordCreateAck(t, st, "op-m08-c", "Title M08 V1", true)
		var once sync.Once
		opts := baseOpts(dir, "M08")
		opts.BeforeHTTPVerifyHook = func(entityID string) {
			if entityID == id {
				once.Do(func() {
					chk2 := journeys.CanonicalRecordChecksum("op-m08-u", "Title M08 V2")
					_, _ = st.AppendLedger(state.LedgerEntry{
						OpID:         "op-m08-u",
						Phase:        "intent",
						Kind:         "record_update",
						TenantID:     owner.TenantID,
						EntityID:     id,
						ExpectedText: "Title M08 V2",
						ExpectedHash: chk2,
					})
					httpUpdate(t, id, "op-m08-u", "Title M08 V2")
					ok := true
					_, _ = st.AppendLedger(state.LedgerEntry{
						OpID:         "op-m08-u",
						Phase:        "ack",
						Kind:         "record_update",
						TenantID:     owner.TenantID,
						EntityID:     id,
						ExpectedText: "Title M08 V2",
						ExpectedHash: chk2,
						Committed:    &ok,
					})
				})
			}
		}
		rep := RunIntegrityCheck(ctx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.ConcurrentTransitions == 0 || rep.HTTPFailures != 0 {
			t.Fatalf("08 failed: %+v", rep)
		}

		// Sub-case 08b: unacked HTTP mutation marks INTEGRITY_VERIFICATION_INCOMPLETE
		dirB, stB := newCamp(t, "M08B")
		idB := recordCreateAck(t, stB, "op-m08b-c", "Title M08B V1", true)
		var onceB sync.Once
		optsB := baseOpts(dirB, "M08B")
		optsB.BeforeHTTPVerifyHook = func(entityID string) {
			if entityID == idB {
				onceB.Do(func() {
					chk2 := journeys.CanonicalRecordChecksum("op-m08b-u", "Title M08B V2")
					_, _ = stB.AppendLedger(state.LedgerEntry{
						OpID:         "op-m08b-u",
						Phase:        "intent",
						Kind:         "record_update",
						TenantID:     owner.TenantID,
						EntityID:     idB,
						ExpectedText: "Title M08B V2",
						ExpectedHash: chk2,
					})
					httpUpdate(t, idB, "op-m08b-u", "Title M08B V2")
				})
			}
		}
		repB := RunIntegrityCheck(ctx, optsB)
		if repB.Passed || !repB.VerificationIncomplete || repB.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || repB.UnresolvedInFlightRows == 0 {
			t.Fatalf("08b failed: %+v", repB)
		}
	})

	t.Run("09_rejected_update_preserves_prior_state", func(t *testing.T) {
		dir, st := newCamp(t, "M09")
		id := recordCreateAck(t, st, "op-m09-c", "Title M09 Kept", true)
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m09-bad-u",
			Phase:        "intent",
			Kind:         "record_update",
			TenantID:     owner.TenantID,
			EntityID:     id,
			ExpectedText: "Title M09 Never",
		}); err != nil {
			t.Fatal(err)
		}
		okFalse := false
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID:         "op-m09-bad-u",
			Phase:        "ack",
			Kind:         "record_update",
			TenantID:     owner.TenantID,
			EntityID:     id,
			ExpectedText: "Title M09 Never",
			Committed:    &okFalse,
		}); err != nil {
			t.Fatal(err)
		}
		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M09"))
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.CorruptedChecksumRows != 0 {
			t.Fatalf("09 failed: %+v", rep)
		}
	})

	t.Run("10_deleted_row_resurrected_in_pg", func(t *testing.T) {
		dir, st := newCamp(t, "M10")
		id := recordCreateAck(t, st, "op-m10-c", "Title M10", true)
		okTrue := true
		_, _ = st.AppendLedger(state.LedgerEntry{
			OpID:     "op-m10-d",
			Phase:    "intent",
			Kind:     "record_delete",
			TenantID: owner.TenantID,
			EntityID: id,
			Deleted:  true,
		})
		// Acknowledge deletion WITHOUT actually removing the row in PostgreSQL -> resurrection!
		_, _ = st.AppendLedger(state.LedgerEntry{
			OpID:      "op-m10-d",
			Phase:     "ack",
			Kind:      "record_delete",
			TenantID:  owner.TenantID,
			EntityID:  id,
			Deleted:   true,
			Committed: &okTrue,
		})
		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M10"))
		if rep.Passed || rep.StatusLabel != "FAILED" || rep.ConfirmedResurrected != 1 {
			t.Fatalf("10 failed: %+v", rep)
		}
	})

	t.Run("11_committed_row_missing_in_pg", func(t *testing.T) {
		dir, st := newCamp(t, "M11")
		id := recordCreateAck(t, st, "op-m11-c", "Title M11", true)
		if _, err := pool.Exec(ctx, "DELETE FROM soak_items WHERE id = $1", id); err != nil {
			t.Fatalf("direct SQL delete: %v", err)
		}
		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M11"))
		if rep.Passed || rep.StatusLabel != "FAILED" || rep.ConfirmedMissingRows != 1 ||
			len(rep.ConfirmedMissingEntityIDs) != 1 || rep.ConfirmedMissingEntityIDs[0] != id {
			t.Fatalf("11 failed: %+v", rep)
		}
	})

	t.Run("12_corrupted_checksum_and_rogue_op_in_pg", func(t *testing.T) {
		dir, st := newCamp(t, "M12")
		idA := recordCreateAck(t, st, "op-m12-a", "Title M12A", true)
		idB := recordCreateAck(t, st, "op-m12-b", "Title M12B", true)
		if _, err := pool.Exec(ctx, "UPDATE soak_items SET checksum = 'badbadbad' WHERE id = $1", idA); err != nil {
			t.Fatalf("corrupt idA: %v", err)
		}
		if _, err := pool.Exec(ctx, "UPDATE soak_items SET op_id = 'op-rogue', title = 'Tampered', checksum = 'badrogue' WHERE id = $1", idB); err != nil {
			t.Fatalf("corrupt idB: %v", err)
		}
		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M12"))
		if rep.Passed || rep.StatusLabel != "FAILED" || rep.CorruptedChecksumRows != 2 {
			t.Fatalf("12 failed: %+v", rep)
		}
	})

	t.Run("13_large_ledger_3000_rows_batched", func(t *testing.T) {
		dir, _ := newCamp(t, "M13")
		const totalEntities = 3000
		const activeCount = 2850
		const deletedCount = 150

		ids := make([]string, 0, activeCount)
		tenants := make([]string, 0, activeCount)
		ops := make([]string, 0, activeCount)
		titles := make([]string, 0, activeCount)
		chks := make([]string, 0, activeCount)

		ledgerFile, err := os.Create(filepath.Join(dir, "ledger.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		seq := int64(0)
		okTrue := true
		writeL := func(e state.LedgerEntry) {
			seq++
			e.Seq = seq
			e.TimestampUTC = "2026-11-29T00:00:00Z"
			if err := appendTestLine(ledgerFile, e); err != nil {
				t.Fatal(err)
			}
		}

		for i := range totalEntities {
			id := fmt.Sprintf("m13item%08d", i)
			createOp := fmt.Sprintf("op-m13-c-%05d", i)
			title := fmt.Sprintf("Batch Item %05d", i)
			chk := journeys.CanonicalRecordChecksum(createOp, title)
			writeL(state.LedgerEntry{OpID: createOp, Phase: "intent", Kind: "record_create", TenantID: owner.TenantID, ExpectedText: title, ExpectedHash: chk})
			writeL(state.LedgerEntry{OpID: createOp, Phase: "ack", Kind: "record_create", TenantID: owner.TenantID, EntityID: id, ExpectedText: title, ExpectedHash: chk, Committed: &okTrue})

			finalOp := createOp
			finalTitle := title
			finalChk := chk
			if i < 150 {
				updOp := fmt.Sprintf("op-m13-u-%05d", i)
				updTitle := fmt.Sprintf("Batch Updated %05d", i)
				updChk := journeys.CanonicalRecordChecksum(updOp, updTitle)
				writeL(state.LedgerEntry{OpID: updOp, Phase: "intent", Kind: "record_update", TenantID: owner.TenantID, EntityID: id, ExpectedText: updTitle, ExpectedHash: updChk})
				writeL(state.LedgerEntry{OpID: updOp, Phase: "ack", Kind: "record_update", TenantID: owner.TenantID, EntityID: id, ExpectedText: updTitle, ExpectedHash: updChk, Committed: &okTrue})
				finalOp = updOp
				finalTitle = updTitle
				finalChk = updChk
			}
			if i >= totalEntities-deletedCount {
				delOp := fmt.Sprintf("op-m13-d-%05d", i)
				writeL(state.LedgerEntry{OpID: delOp, Phase: "intent", Kind: "record_delete", TenantID: owner.TenantID, EntityID: id, Deleted: true})
				writeL(state.LedgerEntry{OpID: delOp, Phase: "ack", Kind: "record_delete", TenantID: owner.TenantID, EntityID: id, Deleted: true, Committed: &okTrue})
				continue
			}
			ids = append(ids, id)
			tenants = append(tenants, owner.TenantID)
			ops = append(ops, finalOp)
			titles = append(titles, finalTitle)
			chks = append(chks, finalChk)
		}
		_ = ledgerFile.Close()
		if seq < 6000 {
			t.Fatalf("expected >= 6000 ledger entries, got %d", seq)
		}

		if _, err := pool.Exec(ctx, `
			INSERT INTO soak_items (id, tenant_id, owner, op_id, category, seq, amount, title, body, checksum, attachment)
			SELECT u.id, u.tenant_id, $6, u.op_id, 'batch', 1, 1.0, u.title, 'batch', u.checksum, ''
			FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[]) AS u(id, tenant_id, op_id, title, checksum)
		`, ids, tenants, ops, titles, chks, owner.UserID); err != nil {
			t.Fatalf("batch seed 2850 active rows: %v", err)
		}
		defer func() {
			_, _ = pool.Exec(ctx, "DELETE FROM soak_items WHERE category = 'batch'")
		}()

		scaledTimeout := ReconciliationTimeoutForCount(seq)
		if scaledTimeout < 30*time.Second {
			t.Fatalf("unexpected small scaled timeout: %s", scaledTimeout)
		}
		rCtx, rCancel := context.WithTimeout(ctx, scaledTimeout)
		defer rCancel()

		opts := baseOpts(dir, "M13")
		opts.QueryBatchSize = 1000
		rep := RunIntegrityCheck(rCtx, opts)
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.BatchCount < 3 || rep.LedgerChecked != totalEntities || rep.PhysicallyPresent != activeCount || rep.IntentionallyDeleted != deletedCount {
			t.Fatalf("13 batched large-ledger verification failed: %+v", rep)
		}
	})

	t.Run("14_graceful_drain_and_persisted_final_check", func(t *testing.T) {
		dir := t.TempDir()
		clk := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		var clkMu sync.Mutex
		nowFn := func() time.Time {
			clkMu.Lock()
			defer clkMu.Unlock()
			return clk
		}
		advance := func(d time.Duration) {
			clkMu.Lock()
			clk = clk.Add(d)
			clkMu.Unlock()
		}

		st, err := state.OpenWithOptions(dir, state.OpenOptions{
			CampaignID:         "M14",
			Mode:               "pilot",
			TargetDuration:     time.Hour,
			DeferWorkloadStart: true,
			Now:                nowFn,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := state.WriteJSON(filepath.Join(dir, "worker-heartbeat.json"), state.WorkerHeartbeat{
			CampaignID:       "M14",
			PID:              1,
			StartedAtUTC:     nowFn().Format(time.RFC3339),
			LastHeartbeatUTC: nowFn().Format(time.RFC3339),
		}); err != nil {
			t.Fatal(err)
		}

		advance(5 * time.Second)
		if err := st.StartActiveWorkload(time.Hour); err != nil {
			t.Fatal(err)
		}

		runner := journeys.NewRunner(client, srv.URL, fx, st)
		var inFlightWG sync.WaitGroup
		var stop atomic.Bool
		for w := range 3 {
			inFlightWG.Add(1)
			go func(id int) {
				defer inFlightWG.Done()
				rng := rand.New(rand.NewPCG(uint64(id+100), 99))
				for range 6 {
					if stop.Load() {
						return
					}
					out := runner.ExecuteMixed(ctx, rng, 0.5)
					_ = st.RecordWorkloadTick(func(cp *state.Checkpoint) {
						cp.AttemptedOps++
						if out.MutationsCommitted > 0 {
							cp.MutationsAttempted += int64(out.MutationsAttempted)
							cp.MutationsCommitted += int64(out.MutationsCommitted)
						}
					})
				}
			}(w)
		}
		time.Sleep(15 * time.Millisecond)
		advance(3600 * time.Second)
		_ = st.RecordWorkloadTick(func(cp *state.Checkpoint) {
			cp.SuccessfulOps++
		})
		stop.Store(true)
		if err := st.TransitionToDraining(); err != nil {
			t.Fatal(err)
		}
		advance(10 * time.Second)
		inFlightWG.Wait()

		cpDrained := st.Snapshot()
		if cpDrained.FinalWorkloadHeartbeatUTC.After(cpDrained.DrainingStartedAtUTC) {
			t.Fatalf("drain polluted FinalWorkloadHeartbeatUTC: hb=%s drain=%s", cpDrained.FinalWorkloadHeartbeatUTC, cpDrained.DrainingStartedAtUTC)
		}

		rep := RunIntegrityCheck(ctx, baseOpts(dir, "M14"))
		if !rep.Passed || rep.StatusLabel != "PASSED" || rep.InFlightIntents != 0 || rep.UnresolvedInFlightRows != 0 {
			t.Fatalf("14 drained full check failed: %+v", rep)
		}

		// Persist terminal failure when integrity.jsonl contains failure even after clean drain
		if err := st.AppendJSONL("integrity.jsonl", IntegrityCheckReport{
			TimestampUTC:  nowFn().Format(time.RFC3339),
			CampaignID:    "M14",
			FullReconcile: true,
			Passed:        false,
			StatusLabel:   "FAILED",
			Failures:      []string{"injected final persistence test failure"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.FinalizeTerminal(state.StatusPilotFailed); err != nil {
			t.Fatal(err)
		}
		recRep, err := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
		if err != nil || recRep.Verdict != "FAIL" {
			t.Fatalf("expected Reconcile FAIL on failed terminal + failed integrity check, got err=%v rep=%+v", err, recRep)
		}
	})
}

// TestPostgreSQL_FreshClusterBackupRestoreAndRLSRegression verifies real PostgreSQL 17/18
// backup restoration into fresh databases (RLS roles/policies/grants/isolation/checksums) and
// explicitly distinguishes PostgreSQL DB + _storage_objects metadata restoration from storage payload restoration.
func TestPostgreSQL_FreshClusterBackupRestoreAndRLSRegression(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	ctx := context.Background()

	dbPrimary, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatalf("NewTestDatabase: %v", err)
	}
	defer func() { _ = tests.DropTestDatabase(dbPrimary.Name) }()

	app1 := core.NewBaseApp(core.BaseAppConfig{
		DataDir:                  t.TempDir(),
		DatabaseURL:              dbPrimary.URL,
		EncryptionEnv:            "pb_test_env",
		RealtimeSource:           "hooks",
		OfflineSystemPreparation: true,
		DataMaxOpenConns:         4,
		DataMaxIdleConns:         2,
		AuxMaxOpenConns:          2,
		AuxMaxIdleConns:          1,
	})
	// Seed the primary DB and backup archive with OfflineSystemPreparation enabled
	// so cluster LISTEN/resync does not race initial bootstrap under -race;
	// restored apps (appDBOnly, appFull) below boot with full runtime cluster/realtime listeners.
	if err := app1.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap primary: %v", err)
	}
	defer app1.ClearBootstrap()
	if err := app1.RunAllMigrations(); err != nil {
		t.Fatalf("RunAllMigrations: %v", err)
	}
	// Persist Logs.MaxDays=0 into _params before backup so restored apps inherit request-log suppression
	// without mutating Settings concurrently after Bootstrap (and without background log flush races on ClearBootstrap).
	app1.Settings().Logs.MaxDays = 0
	if err := app1.Save(app1.Settings()); err != nil {
		t.Fatalf("Save primary settings: %v", err)
	}

	suCol, err := app1.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	su := core.NewRecord(suCol)
	su.SetEmail("soak-restore-reg@staging.invalid")
	su.SetPassword("SoakRestoreRegPass!2026")
	if err := app1.Save(su); err != nil {
		t.Fatal(err)
	}

	r1, err := apis.NewRouter(app1)
	if err != nil {
		t.Fatal(err)
	}
	mux1, err := r1.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv1 := httptest.NewServer(mux1)
	defer srv1.Close()

	client := journeys.NewHTTPClient(15 * time.Second)
	fx, err := journeys.EnsureFixtures(ctx, client, srv1.URL, "soak-restore-reg@staging.invalid", "SoakRestoreRegPass!2026", 2, app1)
	if err != nil {
		t.Fatalf("EnsureFixtures: %v", err)
	}

	// Seed records for 2 distinct tenants + durable storage payload object in primary DB & dataDir.
	createForUser := func(u journeys.SyntheticUser, opID, title string) string {
		st, raw, cErr := journeys.DoJSON(ctx, client, http.MethodPost,
			srv1.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records",
			u.Token, map[string]any{
				"tenant_id": u.TenantID,
				"owner":     u.UserID,
				"op_id":     opID,
				"category":  "restore_reg",
				"seq":       1,
				"amount":    10.0,
				"title":     title,
				"checksum":  journeys.CanonicalRecordChecksum(opID, title),
			})
		if cErr != nil || st != http.StatusOK {
			t.Fatalf("createForUser(%s): status=%d err=%v body=%s", opID, st, cErr, string(raw))
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.ID
	}
	u0, u1 := fx.Users[0], fx.Users[2] // soak_tenant_00, soak_tenant_01
	if u0.TenantID == u1.TenantID {
		t.Fatalf("expected distinct tenants for isolation test, got %q and %q", u0.TenantID, u1.TenantID)
	}
	id0 := createForUser(u0, "op-reg-t0", "Tenant0 Restored Title")
	id1 := createForUser(u1, "op-reg-t1", "Tenant1 Restored Title")

	sm1 := app1.Storage()
	if _, bErr := sm1.CreateBucket(&core.StorageBucket{
		Name:          journeys.SoakStorageBucket,
		Public:        false,
		FileSizeLimit: 25 * 1024 * 1024,
	}); bErr != nil {
		if _, gErr := sm1.GetBucket(journeys.SoakStorageBucket); gErr != nil {
			t.Fatalf("CreateBucket: %v (get=%v)", bErr, gErr)
		}
	}
	payload := bytes.Repeat([]byte("RUXBASE_STORAGE_PAYLOAD_"), 4096)
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])
	sess, err := sm1.StartMultipartUpload(journeys.SoakStorageBucket, "restore-reg.bin", u0.TenantID)
	if err != nil {
		t.Fatalf("StartMultipartUpload: %v", err)
	}
	if _, err := sm1.UploadPart(sess.Id, 1, payload); err != nil {
		t.Fatalf("UploadPart: %v", err)
	}
	obj, err := sm1.CompleteMultipartUpload(ctx, sess.Id)
	if err != nil || obj.Etag != wantHex {
		t.Fatalf("CompleteMultipartUpload: err=%v obj=%+v", err, obj)
	}

	const backupName = "soak_reg_backup.zip"
	if err := app1.CreateBackup(ctx, backupName); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	fullZipPath := filepath.Join(app1.DataDir(), core.LocalBackupsDirName, backupName)

	// Build a DB-only backup zip containing data.dump WITHOUT storage/ payloads
	dbOnlyZipPath := filepath.Join(t.TempDir(), "db_only.zip")
	if err := extractDumpOnlyZip(fullZipPath, dbOnlyZipPath); err != nil {
		t.Fatalf("extractDumpOnlyZip: %v", err)
	}

	// Helper verifying restored DB state (strict RLS policies, ownership, tenant isolation, checksums)
	verifyRestoredDB := func(t *testing.T, restoredApp *core.BaseApp) {
		t.Helper()
		rPool, pErr := pgxpool.New(ctx, restoredApp.DatabaseURL())
		if pErr != nil {
			t.Fatal(pErr)
		}
		defer rPool.Close()

		var rlsCount, polCount, corruptCount int
		if err := rPool.QueryRow(ctx, `
			SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relname IN ('soak_items','soak_vectors','users') AND c.relrowsecurity = true
		`).Scan(&rlsCount); err != nil || rlsCount != 3 {
			t.Fatalf("restored relrowsecurity check failed: count=%d err=%v", rlsCount, err)
		}
		if err := rPool.QueryRow(ctx, `
			SELECT count(*) FROM pg_policies
			WHERE schemaname = 'public' AND tablename IN ('soak_items','soak_vectors','users')
			  AND policyname IN ('ruxbase_create','ruxbase_delete','ruxbase_list','ruxbase_update','ruxbase_view')
		`).Scan(&polCount); err != nil || polCount != 15 {
			t.Fatalf("restored RLS policies check failed: count=%d err=%v", polCount, err)
		}
		if err := rPool.QueryRow(ctx, `
			SELECT count(*) FROM soak_items
			WHERE op_id <> '' AND checksum <> encode(digest(op_id || '|' || title, 'sha256'), 'hex')
		`).Scan(&corruptCount); err != nil || corruptCount != 0 {
			t.Fatalf("restored checksum integrity check failed: corrupt=%d err=%v", corruptCount, err)
		}

		// Start restored router & test BOTH HTTP tenant isolation and strict-RLS SQL isolation
		rr, err := apis.NewRouter(restoredApp)
		if err != nil {
			t.Fatal(err)
		}
		rmux, err := rr.BuildMux()
		if err != nil {
			t.Fatal(err)
		}
		rsrv := httptest.NewServer(rmux)
		defer rsrv.Close()

		// Re-auth synthetic users against restored DB and verify cross-tenant denial + owner access
		stA, _, _ := journeys.DoJSON(ctx, client, http.MethodGet, rsrv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id0, u0.Token, nil)
		stAx, _, _ := journeys.DoJSON(ctx, client, http.MethodGet, rsrv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id1, u0.Token, nil)
		stB, _, _ := journeys.DoJSON(ctx, client, http.MethodGet, rsrv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id1, u1.Token, nil)
		stBx, _, _ := journeys.DoJSON(ctx, client, http.MethodGet, rsrv.URL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+id0, u1.Token, nil)
		if stA != http.StatusOK || (stAx != http.StatusNotFound && stAx != http.StatusForbidden) || stB != http.StatusOK || (stBx != http.StatusNotFound && stBx != http.StatusForbidden) {
			t.Fatalf("restored HTTP RLS tenant isolation mismatch: A=%d Ax=%d B=%d Bx=%d", stA, stAx, stB, stBx)
		}

		rlsTok0, err := journeys.FetchTenantRLSToken(ctx, client, rsrv.URL, u0.Token, 60)
		if err != nil {
			t.Fatalf("FetchTenantRLSToken: %v", err)
		}
		var gotTenant string
		if qErr := queryAsRLSRole(ctx, rPool, rlsTok0, id0, &gotTenant); qErr != nil || gotTenant != u0.TenantID {
			t.Fatalf("restored Strict-RLS SQL owner check failed: tenant=%q err=%v", gotTenant, qErr)
		}
		var leaked string
		if qErr := queryAsRLSRole(ctx, rPool, rlsTok0, id1, &leaked); qErr == nil || leaked != "" {
			t.Fatalf("restored Strict-RLS SQL cross-tenant leak detected: leaked=%q err=%v", leaked, qErr)
		}
	}

	// 1. DB-only restore MUST restore SQL rows & _storage_objects metadata + RLS isolation,
	//    while NOT restoring binary storage object payload files (proves recovery scope distinction!).
	dbOnly, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tests.DropTestDatabase(dbOnly.Name) }()
	dbOnlyData := t.TempDir()
	if err := core.RestoreBackupArchive(ctx, dbOnlyZipPath, dbOnly.URL, "", dbOnlyData); err != nil {
		t.Fatalf("RestoreBackupArchive (db-only): %v", err)
	}
	appDBOnly := core.NewBaseApp(core.BaseAppConfig{
		DataDir:        dbOnlyData,
		DatabaseURL:    dbOnly.URL,
		EncryptionEnv:  "pb_test_env",
		RealtimeSource: "hooks",
	})
	if err := appDBOnly.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap db-only restored app: %v", err)
	}
	defer appDBOnly.ClearBootstrap()
	verifyRestoredDB(t, appDBOnly)

	var metaRows int
	if err := appDBOnly.DB().NewQuery("SELECT count(*) FROM _storage_objects WHERE name = 'restore-reg.bin'").Row(&metaRows); err != nil || metaRows != 1 {
		t.Fatalf("expected _storage_objects metadata row=1 in DB-only restore, got %d (err=%v)", metaRows, err)
	}
	smDBOnly := core.NewStorageManager(appDBOnly)
	if _, _, bErr := smDBOnly.GetObject(ctx, journeys.SoakStorageBucket, "restore-reg.bin", u0.TenantID, false); bErr == nil {
		t.Fatalf("expected DB-only restore to lack storage object binary payload (recovery scope distinction)")
	}

	// 2. Full backup archive restore MUST restore DB rows, RLS isolation, AND actual binary storage payload!
	dbFull, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tests.DropTestDatabase(dbFull.Name) }()
	fullData := t.TempDir()
	if err := core.RestoreBackupArchive(ctx, fullZipPath, dbFull.URL, "", fullData); err != nil {
		t.Fatalf("RestoreBackupArchive (full): %v", err)
	}
	appFull := core.NewBaseApp(core.BaseAppConfig{
		DataDir:        fullData,
		DatabaseURL:    dbFull.URL,
		EncryptionEnv:  "pb_test_env",
		RealtimeSource: "hooks",
	})
	if err := appFull.Bootstrap(); err != nil {
		t.Fatalf("Bootstrap full restored app: %v", err)
	}
	defer appFull.ClearBootstrap()
	verifyRestoredDB(t, appFull)

	smFull := core.NewStorageManager(appFull)
	_, gotBytes, gErr := smFull.GetObject(ctx, journeys.SoakStorageBucket, "restore-reg.bin", u0.TenantID, false)
	if gErr != nil {
		t.Fatalf("expected full archive restore to recover actual storage object payload: %v", gErr)
	}
	gotSum := sha256.Sum256(gotBytes)
	if hex.EncodeToString(gotSum[:]) != wantHex {
		t.Fatalf("restored storage payload SHA-256 mismatch: want=%s got=%s", wantHex, hex.EncodeToString(gotSum[:]))
	}
}

func extractDumpOnlyZip(srcZip, dstZip string) error {
	zr, err := zip.OpenReader(srcZip)
	if err != nil {
		return err
	}
	defer zr.Close()
	outF, err := os.Create(dstZip)
	if err != nil {
		return err
	}
	defer outF.Close()
	zw := zip.NewWriter(outF)
	for _, f := range zr.File {
		if f.Name != "data.dump" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			return err
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			_ = rc.Close()
			_ = zw.Close()
			return err
		}
		if _, err := io.Copy(w, rc); err != nil {
			_ = rc.Close()
			_ = zw.Close()
			return err
		}
		_ = rc.Close()
	}
	return zw.Close()
}
