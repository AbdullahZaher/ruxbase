package verifier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

type mockSoakDB struct {
	mu   sync.RWMutex
	rows map[string]soakDBRow // entityID -> row
}

func newMockSoakDB() *mockSoakDB {
	return &mockSoakDB{rows: make(map[string]soakDBRow)}
}

func (m *mockSoakDB) put(r soakDBRow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[r.ID] = r
}

func (m *mockSoakDB) delete(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, id)
}

func (m *mockSoakDB) queryByIDs(_ context.Context, ids []string) (map[string]soakDBRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]soakDBRow, len(ids))
	for _, id := range ids {
		if r, ok := m.rows[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

func (m *mockSoakDB) queryByOpIDs(_ context.Context, opIDs []string) (map[string]soakDBRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := make(map[string]bool, len(opIDs))
	for _, op := range opIDs {
		want[op] = true
	}
	out := make(map[string]soakDBRow)
	for _, r := range m.rows {
		if want[r.OpID] {
			out[r.OpID] = r
		}
	}
	return out, nil
}

func runScopedReconcile(t *testing.T, dir string, db *mockSoakDB, opts CheckOptions) IntegrityCheckReport {
	t.Helper()
	return runScopedReconcileWith(t, dir, db, opts, nil)
}

// queryWrapper lets a test substitute the database read used by reconciliation.
// It receives the report under construction so that a substitute can classify
// failures exactly as querySoakItemsBatch does in production.
type queryWrapper func(rep *IntegrityCheckReport, next func(context.Context, []string) (map[string]soakDBRow, error)) func(context.Context, []string) (map[string]soakDBRow, error)

func runScopedReconcileWith(t *testing.T, dir string, db *mockSoakDB, opts CheckOptions, wrap queryWrapper) IntegrityCheckReport {
	t.Helper()
	entries, err := state.ReadLedger(dir)
	if err != nil {
		t.Fatalf("ReadLedger: %v", err)
	}
	rec := ReconstructExpectedLedger(entries)
	rep := IntegrityCheckReport{
		CampaignID:        opts.CampaignID,
		FullReconcile:     opts.FullReconcile,
		Passed:            true,
		LedgerSnapshotSeq: rec.MaxSeq,
		InFlightIntents:   rec.UnackedIntents,
	}
	failCritical := func(msg string) {
		rep.Passed = false
		rep.Failures = append(rep.Failures, msg)
	}
	failIncomplete := func(msg string) {
		rep.Passed = false
		rep.VerificationIncomplete = true
		rep.Failures = append(rep.Failures, msg)
	}
	if len(rec.Malformations) > 0 {
		rep.LedgerInconsistencies += len(rec.Malformations)
		failCritical(fmt.Sprintf("ledger contains %d malformed entry/entries", len(rec.Malformations)))
		rep.StatusLabel = "FAILED"
		return rep
	}
	opts.EvidenceDir = dir
	opts.queryByIDsFn = db.queryByIDs
	if wrap != nil {
		opts.queryByIDsFn = wrap(&rep, db.queryByIDs)
	}
	opts.queryByOpIDsFn = db.queryByOpIDs

	targets := rec.OrderedEntities
	if !opts.FullReconcile && len(targets) > 250 {
		targets = targets[len(targets)-250:]
	}
	reconcileWithConsistency(context.Background(), opts, &rep, targets, rec, failCritical, failIncomplete)
	if rep.UnresolvedInFlightRows > 0 {
		rep.VerificationIncomplete = true
		rep.Passed = false
	}
	switch {
	case rep.Passed && !rep.VerificationIncomplete:
		rep.StatusLabel = "PASSED"
	case rep.VerificationIncomplete && rep.ConfirmedMissingRows == 0 && rep.CorruptedChecksumRows == 0 && rep.ConfirmedResurrected == 0 && rep.LedgerInconsistencies == 0:
		rep.StatusLabel = "INTEGRITY_VERIFICATION_INCOMPLETE"
	default:
		rep.StatusLabel = "FAILED"
	}
	return rep
}

func appendCommittedCreate(t *testing.T, st *state.Store, db *mockSoakDB, opID, entityID, tenantID, title string) {
	t.Helper()
	chk := journeys.CanonicalRecordChecksum(opID, title)
	if _, err := st.AppendLedger(state.LedgerEntry{
		OpID: opID, Phase: "intent", Kind: "record_create", TenantID: tenantID,
		ExpectedText: title, ExpectedHash: chk,
	}); err != nil {
		t.Fatal(err)
	}
	db.put(soakDBRow{ID: entityID, TenantID: tenantID, OpID: opID, Title: title, Checksum: chk})
	ok := true
	if _, err := st.AppendLedger(state.LedgerEntry{
		OpID: opID, Phase: "ack", Kind: "record_create", TenantID: tenantID, EntityID: entityID,
		ExpectedText: title, ExpectedHash: chk, HTTPStatus: 200, Committed: &ok,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestM07A01_ContinuousNewCreatesMustNotStarveScopedVerification verifies that
// continuous post-snapshot creates during every revalidation round do not starve
// periodic verification once all initial scoped operations settle, AND that
// post-snapshot creates are subsequently covered by the next checkpoint / final reconcile.
func TestM07A01_ContinuousNewCreatesMustNotStarveScopedVerification(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir, "W11-05-M07A-01", "dev", 35*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	db := newMockSoakDB()

	// Seed 1 settled entity + 2 in-flight creates at snapshot time.
	appendCommittedCreate(t, st, db, "op-seed-1", "ent-seed-1", "tenant_00", "Seed 1")
	for i := 1; i <= 2; i++ {
		opID := fmt.Sprintf("op-initial-create-%d", i)
		title := fmt.Sprintf("Initial Create %d", i)
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID: opID, Phase: "intent", Kind: "record_create", TenantID: "tenant_00",
			ExpectedText: title, ExpectedHash: journeys.CanonicalRecordChecksum(opID, title),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Deterministic barrier channels synchronizing a background writer goroutine with verifier rounds.
	roundHit := make(chan int)
	roundDone := make(chan struct{})
	stopWriter := make(chan struct{})
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for {
			select {
			case <-stopWriter:
				return
			case round := <-roundHit:
				// Every revalidation round starts brand-new post-snapshot in-flight creates.
				postOp := fmt.Sprintf("op-post-snap-r%d", round)
				postTitle := fmt.Sprintf("Post Snapshot %d", round)
				_, _ = st.AppendLedger(state.LedgerEntry{
					OpID: postOp, Phase: "intent", Kind: "record_create", TenantID: "tenant_01",
					ExpectedText: postTitle, ExpectedHash: journeys.CanonicalRecordChecksum(postOp, postTitle),
				})
				if round == 1 {
					// First initial scoped create commits on round 1.
					chk := journeys.CanonicalRecordChecksum("op-initial-create-1", "Initial Create 1")
					db.put(soakDBRow{ID: "ent-init-1", TenantID: "tenant_00", OpID: "op-initial-create-1", Title: "Initial Create 1", Checksum: chk})
					ok := true
					_, _ = st.AppendLedger(state.LedgerEntry{
						OpID: "op-initial-create-1", Phase: "ack", Kind: "record_create", TenantID: "tenant_00", EntityID: "ent-init-1",
						ExpectedText: "Initial Create 1", ExpectedHash: chk, HTTPStatus: 200, Committed: &ok,
					})
				}
				if round == 2 {
					// Second initial scoped create commits on round 2.
					chk := journeys.CanonicalRecordChecksum("op-initial-create-2", "Initial Create 2")
					db.put(soakDBRow{ID: "ent-init-2", TenantID: "tenant_00", OpID: "op-initial-create-2", Title: "Initial Create 2", Checksum: chk})
					ok := true
					_, _ = st.AppendLedger(state.LedgerEntry{
						OpID: "op-initial-create-2", Phase: "ack", Kind: "record_create", TenantID: "tenant_00", EntityID: "ent-init-2",
						ExpectedText: "Initial Create 2", ExpectedHash: chk, HTTPStatus: 200, Committed: &ok,
					})
				}
				roundDone <- struct{}{}
			}
		}
	}()

	rep := runScopedReconcile(t, dir, db, CheckOptions{
		CampaignID:              "W11-05-M07A-01",
		FullReconcile:           false,
		MaxRevalidationAttempts: 5,
		BeforeSQLVerifyHook: func(round int) {
			if round >= 1 {
				roundHit <- round
				<-roundDone
			}
		},
	})
	close(stopWriter)
	writerWG.Wait()

	if !rep.Passed || rep.StatusLabel != "PASSED" || rep.VerificationIncomplete || rep.UnresolvedInFlightRows != 0 {
		t.Fatalf("expected scoped periodic check to PASS once initial ops settled, got %+v", rep)
	}
	if rep.InitialSnapshotSeq != 4 || rep.ScopedPendingCreates != 2 {
		t.Fatalf("expected InitialSnapshotSeq=4 ScopedPendingCreates=2, got seq=%d scoped=%d", rep.InitialSnapshotSeq, rep.ScopedPendingCreates)
	}
	if rep.PostSnapshotCreatesObserved < 2 {
		t.Fatalf("expected PostSnapshotCreatesObserved>=2, got %d", rep.PostSnapshotCreatesObserved)
	}
	if rep.PhysicallyPresent != 3 {
		t.Fatalf("expected all 3 scoped entities (seed + 2 initial creates) verified present, got %d", rep.PhysicallyPresent)
	}
	if rep.RevalidationAttemptsUsed != 2 {
		t.Fatalf("expected bounded early exit on round 2 once settled, got %d attempts", rep.RevalidationAttemptsUsed)
	}

	// Now drain/commit the post-snapshot creates and run FullReconcile:
	// post-snapshot creates MUST be fully verified in final drained reconciliation.
	for r := 1; r <= 2; r++ {
		postOp := fmt.Sprintf("op-post-snap-r%d", r)
		postEnt := fmt.Sprintf("ent-post-snap-r%d", r)
		postTitle := fmt.Sprintf("Post Snapshot %d", r)
		chk := journeys.CanonicalRecordChecksum(postOp, postTitle)
		db.put(soakDBRow{ID: postEnt, TenantID: "tenant_01", OpID: postOp, Title: postTitle, Checksum: chk})
		ok := true
		if _, err := st.AppendLedger(state.LedgerEntry{
			OpID: postOp, Phase: "ack", Kind: "record_create", TenantID: "tenant_01", EntityID: postEnt,
			ExpectedText: postTitle, ExpectedHash: chk, HTTPStatus: 200, Committed: &ok,
		}); err != nil {
			t.Fatal(err)
		}
	}
	finalRep := runScopedReconcile(t, dir, db, CheckOptions{
		CampaignID:    "W11-05-M07A-01",
		FullReconcile: true,
	})
	if !finalRep.Passed || finalRep.StatusLabel != "PASSED" || finalRep.PhysicallyPresent != 5 || finalRep.UnresolvedInFlightRows != 0 {
		t.Fatalf("expected drained FullReconcile to verify all 5 entities with 0 unresolved, got %+v", finalRep)
	}
}

func TestM07A01_DeterministicVerificationMatrix(t *testing.T) {
	t.Run("concurrent_updates_and_deletes_resolve", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-CONC", "dev", time.Hour)
		db := newMockSoakDB()
		appendCommittedCreate(t, st, db, "op-c1", "ent-1", "t0", "V1")
		appendCommittedCreate(t, st, db, "op-c2", "ent-2", "t0", "ToDelete")

		rep := runScopedReconcile(t, dir, db, CheckOptions{
			CampaignID:              "M07A-CONC",
			MaxRevalidationAttempts: 4,
			BeforeSQLVerifyHook: func(round int) {
				if round == 0 {
					// Concurrent update on ent-1 and delete on ent-2 right before round-0 SQL query.
					chkU := journeys.CanonicalRecordChecksum("op-u1", "V2")
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-u1", Phase: "intent", Kind: "record_update", TenantID: "t0", EntityID: "ent-1", ExpectedText: "V2", ExpectedHash: chkU})
					db.put(soakDBRow{ID: "ent-1", TenantID: "t0", OpID: "op-u1", Title: "V2", Checksum: chkU})
					ok := true
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-u1", Phase: "ack", Kind: "record_update", TenantID: "t0", EntityID: "ent-1", ExpectedText: "V2", ExpectedHash: chkU, HTTPStatus: 200, Committed: &ok})

					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-d2", Phase: "intent", Kind: "record_delete", TenantID: "t0", EntityID: "ent-2", Deleted: true})
					db.delete("ent-2")
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-d2", Phase: "ack", Kind: "record_delete", TenantID: "t0", EntityID: "ent-2", Deleted: true, HTTPStatus: 204, Committed: &ok})
				}
			},
		})
		if !rep.Passed || rep.PhysicallyPresent != 1 || rep.IntentionallyDeleted != 1 || rep.ConcurrentTransitions != 2 {
			t.Fatalf("unexpected concurrent update/delete result: %+v", rep)
		}
	})

	t.Run("ambiguous_timeout_outcomes_distinguished_from_corruption", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-AMB", "dev", time.Hour)
		db := newMockSoakDB()
		appendCommittedCreate(t, st, db, "op-base-u", "ent-u", "t0", "OrigU")
		appendCommittedCreate(t, st, db, "op-base-d", "ent-d", "t0", "OrigD")

		// 1. Ambiguous timed-out update that actually committed cleanly on server.
		chkU := journeys.CanonicalRecordChecksum("op-amb-u", "TimedOutCommittedU")
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-u", Phase: "intent", Kind: "record_update", TenantID: "t0", EntityID: "ent-u", ExpectedText: "TimedOutCommittedU", ExpectedHash: chkU})
		db.put(soakDBRow{ID: "ent-u", TenantID: "t0", OpID: "op-amb-u", Title: "TimedOutCommittedU", Checksum: chkU})
		okFalse := false
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-u", Phase: "ack", Kind: "record_update", TenantID: "t0", EntityID: "ent-u", ExpectedText: "TimedOutCommittedU", ExpectedHash: chkU, HTTPStatus: 0, Committed: &okFalse, Error: "context deadline exceeded"})

		// 2. Ambiguous timed-out delete that actually committed on server.
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-d", Phase: "intent", Kind: "record_delete", TenantID: "t0", EntityID: "ent-d", Deleted: true})
		db.delete("ent-d")
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-d", Phase: "ack", Kind: "record_delete", TenantID: "t0", EntityID: "ent-d", Deleted: true, HTTPStatus: 0, Committed: &okFalse, Error: "context deadline exceeded"})

		// 3. Ambiguous timed-out create that actually committed cleanly on server.
		chkC := journeys.CanonicalRecordChecksum("op-amb-c", "TimedOutCommittedC")
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-c", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "TimedOutCommittedC", ExpectedHash: chkC})
		db.put(soakDBRow{ID: "ent-amb-c", TenantID: "t0", OpID: "op-amb-c", Title: "TimedOutCommittedC", Checksum: chkC})
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-amb-c", Phase: "ack", Kind: "record_create", TenantID: "t0", ExpectedText: "TimedOutCommittedC", ExpectedHash: chkC, HTTPStatus: 0, Committed: &okFalse, Error: "context deadline exceeded"})

		rep := runScopedReconcile(t, dir, db, CheckOptions{CampaignID: "M07A-AMB", FullReconcile: true})
		if !rep.Passed || rep.AmbiguousOutcomesResolved != 3 || rep.CorruptedChecksumRows != 0 || rep.ConfirmedMissingRows != 0 {
			t.Fatalf("expected 3 ambiguous timeout outcomes resolved cleanly, got %+v", rep)
		}

		// 4. Corrupt checksum on an ambiguous timed-out create MUST FAIL CRITICAL.
		db.put(soakDBRow{ID: "ent-amb-c", TenantID: "t0", OpID: "op-amb-c", Title: "TAMPERED", Checksum: chkC})
		repCorrupt := runScopedReconcile(t, dir, db, CheckOptions{CampaignID: "M07A-AMB", FullReconcile: true})
		if repCorrupt.Passed || repCorrupt.CorruptedChecksumRows != 1 || repCorrupt.StatusLabel != "FAILED" {
			t.Fatalf("expected corrupt ambiguous timed-out create to FAIL CRITICAL, got %+v", repCorrupt)
		}
	})

	t.Run("explicit_rejected_create_that_persisted_fails_critical", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-REJ", "dev", time.Hour)
		db := newMockSoakDB()
		chk := journeys.CanonicalRecordChecksum("op-rej-c", "ShouldNotExist")
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-rej-c", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "ShouldNotExist", ExpectedHash: chk})

		rep := runScopedReconcile(t, dir, db, CheckOptions{
			CampaignID:              "M07A-REJ",
			MaxRevalidationAttempts: 3,
			BeforeSQLVerifyHook: func(round int) {
				if round == 1 {
					// Server returned HTTP 400 (explicit rejection) yet row exists in DB!
					db.put(soakDBRow{ID: "ent-ghost", TenantID: "t0", OpID: "op-rej-c", Title: "ShouldNotExist", Checksum: chk})
					okFalse := false
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-rej-c", Phase: "ack", Kind: "record_create", TenantID: "t0", HTTPStatus: 400, Committed: &okFalse, Error: "create status 400"})
				}
			},
		})
		if rep.Passed || rep.CorruptedChecksumRows != 1 || rep.StatusLabel != "FAILED" {
			t.Fatalf("expected explicitly rejected create that persisted to FAIL CRITICAL, got %+v", rep)
		}
	})

	t.Run("permanently_unresolved_op_returns_incomplete_never_pass", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-STUCK", "dev", time.Hour)
		db := newMockSoakDB()
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-stuck", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "Stuck"})

		rep := runScopedReconcile(t, dir, db, CheckOptions{
			CampaignID:              "M07A-STUCK",
			MaxRevalidationAttempts: 3,
		})
		if rep.Passed || !rep.VerificationIncomplete || rep.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || !rep.RevalidationBudgetExhausted || rep.UnresolvedInFlightRows != 1 || rep.RevalidationAttemptsUsed != 3 {
			t.Fatalf("expected permanently unresolved op to fail with INTEGRITY_VERIFICATION_INCOMPLETE after 3 rounds, got %+v", rep)
		}
	})

	t.Run("committed_loss_corruption_resurrection_and_tenant_mismatch_detected", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-LOSS", "dev", time.Hour)
		db := newMockSoakDB()
		appendCommittedCreate(t, st, db, "op-miss", "ent-miss", "t0", "WillBeMissing")
		appendCommittedCreate(t, st, db, "op-corrupt", "ent-corrupt", "t0", "WillBeCorrupt")
		appendCommittedCreate(t, st, db, "op-tenant", "ent-tenant", "t0", "WrongTenant")
		appendCommittedCreate(t, st, db, "op-res", "ent-res", "t0", "WillResurrect")
		ok := true
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-res-del", Phase: "intent", Kind: "record_delete", TenantID: "t0", EntityID: "ent-res", Deleted: true})
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-res-del", Phase: "ack", Kind: "record_delete", TenantID: "t0", EntityID: "ent-res", Deleted: true, HTTPStatus: 204, Committed: &ok})

		// Inject failures into DB:
		db.delete("ent-miss")
		db.put(soakDBRow{ID: "ent-corrupt", TenantID: "t0", OpID: "op-corrupt", Title: "TAMPERED", Checksum: journeys.CanonicalRecordChecksum("op-corrupt", "WillBeCorrupt")})
		db.put(soakDBRow{ID: "ent-tenant", TenantID: "t_OTHER", OpID: "op-tenant", Title: "WrongTenant", Checksum: journeys.CanonicalRecordChecksum("op-tenant", "WrongTenant")})
		// ent-res intentionally left in DB -> resurrected!

		rep := runScopedReconcile(t, dir, db, CheckOptions{CampaignID: "M07A-LOSS", MaxRevalidationAttempts: 2})
		if rep.Passed || rep.StatusLabel != "FAILED" || rep.ConfirmedMissingRows != 1 || rep.CorruptedChecksumRows != 2 || rep.ConfirmedResurrected != 1 {
			t.Fatalf("expected missing=1 corrupt=2 resurrected=1 FAILED, got %+v", rep)
		}
	})

	t.Run("malformed_ledger_during_revalidation_and_unreadable_ledger_fail_closed", func(t *testing.T) {
		// 1. Malformed ledger line appended during revalidation
		dirMal := t.TempDir()
		stMal, _ := state.Open(dirMal, "M07A-MAL", "dev", time.Hour)
		db := newMockSoakDB()
		_, _ = stMal.AppendLedger(state.LedgerEntry{OpID: "op-mal-wait", Phase: "intent", Kind: "record_create", TenantID: "t0"})
		repMal := runScopedReconcile(t, dirMal, db, CheckOptions{
			CampaignID:              "M07A-MAL",
			MaxRevalidationAttempts: 2,
			BeforeSQLVerifyHook: func(round int) {
				if round == 1 {
					f, _ := os.OpenFile(filepath.Join(dirMal, "ledger.jsonl"), os.O_APPEND|os.O_WRONLY, 0o640)
					_, _ = f.WriteString(`{"seq":99,"opId":"","kind":"","tenantId":""}` + "\n")
					_ = f.Close()
				}
			},
		})
		if repMal.Passed || repMal.LedgerInconsistencies == 0 || repMal.StatusLabel != "FAILED" {
			t.Fatalf("expected malformed ledger entry during revalidation to FAIL, got %+v", repMal)
		}

		// 2. Unreadable ledger during revalidation (persistence failure)
		dirUn := t.TempDir()
		stUn, _ := state.Open(dirUn, "M07A-UNREAD", "dev", time.Hour)
		_, _ = stUn.AppendLedger(state.LedgerEntry{OpID: "op-un-wait", Phase: "intent", Kind: "record_create", TenantID: "t0"})
		repUn := runScopedReconcile(t, dirUn, db, CheckOptions{
			CampaignID:              "M07A-UNREAD",
			MaxRevalidationAttempts: 2,
			BeforeSQLVerifyHook: func(round int) {
				if round == 1 {
					_ = os.Remove(filepath.Join(dirUn, "ledger.jsonl"))
					_ = os.Mkdir(filepath.Join(dirUn, "ledger.jsonl"), 0o750)
				}
			},
		})
		if repUn.Passed || !repUn.VerificationIncomplete || repUn.LedgerInconsistencies == 0 || !strings.Contains(strings.Join(repUn.Failures, ";"), "failed re-reading ledger.jsonl") {
			t.Fatalf("expected unreadable ledger during revalidation to fail closed, got %+v", repUn)
		}
	})

	t.Run("drained_full_reconcile_rejects_unacked_post_snapshot_ops", func(t *testing.T) {
		dir := t.TempDir()
		st, _ := state.Open(dir, "M07A-FULL", "dev", time.Hour)
		db := newMockSoakDB()
		_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-init", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "Init"})

		rep := runScopedReconcile(t, dir, db, CheckOptions{
			CampaignID:              "M07A-FULL",
			FullReconcile:           true,
			MaxRevalidationAttempts: 2,
			BeforeSQLVerifyHook: func(round int) {
				if round == 1 {
					// Initial op finishes, but an unexpected unacked op appears during FullReconcile (drain violated!).
					chk := journeys.CanonicalRecordChecksum("op-init", "Init")
					db.put(soakDBRow{ID: "ent-init", TenantID: "t0", OpID: "op-init", Title: "Init", Checksum: chk})
					ok := true
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-init", Phase: "ack", Kind: "record_create", TenantID: "t0", EntityID: "ent-init", ExpectedText: "Init", ExpectedHash: chk, HTTPStatus: 200, Committed: &ok})
					_, _ = st.AppendLedger(state.LedgerEntry{OpID: "op-undrained", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "Undrained"})
				}
			},
		})
		if rep.Passed || !rep.VerificationIncomplete || rep.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || rep.UnresolvedInFlightRows != 1 {
			t.Fatalf("expected drained FullReconcile to fail closed on undrained post-snapshot op, got %+v", rep)
		}
	})
}

func TestM07A02_SSECoverageGatesFailClosed(t *testing.T) {
	// 1. Zero authenticated subscriptions + 403 failures + reconnect storm MUST FAIL.
	failedCP := state.Checkpoint{
		ExpectedSSEClients:      12,
		ExpectedTenants:         12,
		MutationsCommitted:      8469,
		SSESubSuccess:           0,
		SSESubFailures:          7680,
		SSESubFailuresByClass:   map[string]int64{"403_forbidden": 7680},
		SSEUnexpectedReconnects: 7680,
		SSEEventsRecv:           0,
	}
	th := DefaultSSECoverageThresholds(12, 12, 35*time.Minute, 8469)
	reasons := EvaluateSSECoverage(failedCP, 35*time.Minute, th)
	if len(reasons) < 5 {
		t.Fatalf("expected fail-closed SSE coverage gate to flag auth failure, missing subs, distinct subs/tenants, 0 events, and missing replay, got: %v", reasons)
	}

	// 2. 12 cumulative subscriptions/events from ONLY 1 subscriber/tenant MUST FAIL (per-subscriber/per-tenant coverage).
	singleClientCP := state.Checkpoint{
		ExpectedSSEClients:          12,
		ExpectedTenants:             12,
		MutationsCommitted:          8469,
		SSESubSuccess:               12,
		SSEDistinctSubscribersBound: 1,
		SSEDistinctSubscribersDeliv: 1,
		SSEDistinctTenantsDeliv:     1,
		SSEPlannedReconnects:        12,
		SSEEventsRecv:               100,
		SSEReplayEventsRecv:         10,
	}
	if got := EvaluateSSECoverage(singleClientCP, 35*time.Minute, th); len(got) < 3 {
		t.Fatalf("expected single-subscriber/single-tenant coverage to fail closed, got: %v", got)
	}

	// 3. Resync request WITHOUT completed recovery MUST FAIL.
	healthyCP := state.Checkpoint{
		ExpectedSSEClients:          12,
		ExpectedTenants:             12,
		MutationsCommitted:          8469,
		SSESubSuccess:               36,
		SSEDistinctSubscribersBound: 12,
		SSEDistinctSubscribersDeliv: 12,
		SSEDistinctTenantsDeliv:     12,
		SSESubFailures:              0,
		SSEPlannedReconnects:        24,
		SSEUnexpectedReconnects:     0,
		SSEEventsRecv:               1200,
		SSEReplayEventsRecv:         48,
	}
	if got := EvaluateSSECoverage(healthyCP, 35*time.Minute, th); len(got) == 0 {
		t.Fatal("historical aggregate replay counter cannot establish formal replay coverage")
	}
	healthyCP.SSEReplayEventsRecv = 0
	healthyCP.SSEUnknownOriginEvents = healthyCP.SSEEventsRecv
	healthyCP.SSERecoveryEvidenceMode = state.SSERecoveryEvidenceContainmentV1
	diagnostic := DefaultSSECoverageThresholds(12, 12, 10*time.Minute, 8469)
	if got := EvaluateSSECoverage(healthyCP, 10*time.Minute, diagnostic); len(got) != 0 {
		t.Fatalf("expected ordinary short delivery diagnostic to pass without recovery, got failures: %v", got)
	}
	// An otherwise healthy short diagnostic must reject unsupported recovery claims.
	for _, tc := range []struct {
		name                                     string
		requests, completed, outstanding, replay int64
	}{
		{"outstanding", 1, 0, 1, 0},
		{"fabricatedCompletion", 1, 1, 0, 0},
		{"completionWithoutRequest", 0, 1, 0, 0},
		{"negative", -1, -1, 0, 0},
		{"legacyReplay", 0, 0, 0, 1},
		{"inconsistentOutstanding", 0, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := healthyCP
			cp.SSEResyncRequests, cp.SSEResyncCompleted = tc.requests, tc.completed
			cp.SSEOutstandingResync, cp.SSEReplayEventsRecv = tc.outstanding, tc.replay
			if got := EvaluateSSECoverage(cp, 10*time.Minute, diagnostic); len(got) == 0 {
				t.Fatal("unverified recovery evidence accepted")
			}
		})
	}

	incompleteResyncCP := healthyCP
	incompleteResyncCP.SSEResyncRequests = 2
	incompleteResyncCP.SSEResyncCompleted = 1
	if got := EvaluateSSECoverage(incompleteResyncCP, 10*time.Minute, diagnostic); len(got) == 0 {
		t.Fatal("expected incomplete resync recovery to fail closed")
	}

	// 4. Malformed non-control events MUST FAIL.
	malformedCP := healthyCP
	// A containment report with omitted origin observations is not valid.
	missingOrigin := healthyCP
	missingOrigin.SSEUnknownOriginEvents = 0
	if got := EvaluateSSECoverage(missingOrigin, 10*time.Minute, diagnostic); len(got) == 0 {
		t.Fatal("expected missing containment origin inventory to fail closed")
	}
	malformedCP.SSEMalformedEvents = 1
	if got := EvaluateSSECoverage(malformedCP, 10*time.Minute, diagnostic); len(got) == 0 {
		t.Fatal("expected malformed SSE event payload to fail closed")
	}

	// 5. Subscriptions + live events WITHOUT replay coverage over 15m+ MUST FAIL even if resync requested.
	noReplayCP := healthyCP
	noReplayCP.SSEReplayEventsRecv = 0
	noReplayCP.SSEResyncRequests = 1
	noReplayCP.SSEResyncCompleted = 1
	if got := EvaluateSSECoverage(noReplayCP, 35*time.Minute, th); len(got) == 0 {
		t.Fatal("expected missing replay coverage over 35m run to fail closed")
	}

	// 6. P2-03: AuditCampaignWithOptions MUST mark security_and_integrity=FAILED when SSE coverage fails.
	dirFailSSE := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Elapsed: 3600 * time.Second,
	})
	rawState, err := os.ReadFile(filepath.Join(dirFailSSE, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cp state.Checkpoint
	if err := json.Unmarshal(rawState, &cp); err != nil {
		t.Fatal(err)
	}
	cp.ExpectedSSEClients = 12
	cp.SSESubSuccess = 0
	cp.SSESubFailures = 50
	cp.SSEEventsRecv = 0
	if err := state.WriteJSON(filepath.Join(dirFailSSE, "state.json"), cp); err != nil {
		t.Fatal(err)
	}
	_, _, _ = state.WriteSHA256Manifest(dirFailSSE)
	av, err := auditOptsT(dirFailSSE, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if err != nil {
		t.Fatal(err)
	}
	if av.Verdict != "PILOT_FAILED" || av.Dimensions["security_and_integrity"] != "FAILED" {
		t.Fatalf("expected PILOT_FAILED and security_and_integrity=FAILED on failed SSE coverage, got verdict=%s dim=%s", av.Verdict, av.Dimensions["security_and_integrity"])
	}
}

// TestM07A01_P101_AmbiguousUpdatePropagatesToHTTPVerifySamples verifies that a
// client-timed-out update that actually committed on PostgreSQL propagates its
// resolved OpID/ExpectedHash to activeSamples and passes verifyRLSAccessSamples
// without false-positive HTTPFailures (A11 P1-01), and that drained FullReconcile
// catches undrained post-snapshot update intents (A11 P2-01).
func TestM07A01_P101_AmbiguousUpdatePropagatesToHTTPVerifySamples(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir, "M07A-P101", "dev", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	db := newMockSoakDB()
	appendCommittedCreate(t, st, db, "op-base", "ent-p101", "t0", "OrigTitle")

	// Client-timed-out update actually committed on server:
	chkU := journeys.CanonicalRecordChecksum("op-timeout-u", "CommittedAfterTimeout")
	_, _ = st.AppendLedger(state.LedgerEntry{
		OpID: "op-timeout-u", Phase: "intent", Kind: "record_update",
		TenantID: "t0", EntityID: "ent-p101", ExpectedText: "CommittedAfterTimeout", ExpectedHash: chkU,
	})
	db.put(soakDBRow{ID: "ent-p101", TenantID: "t0", OpID: "op-timeout-u", Title: "CommittedAfterTimeout", Checksum: chkU})
	okFalse := false
	_, _ = st.AppendLedger(state.LedgerEntry{
		OpID: "op-timeout-u", Phase: "ack", Kind: "record_update",
		TenantID: "t0", EntityID: "ent-p101", ExpectedText: "CommittedAfterTimeout", ExpectedHash: chkU,
		HTTPStatus: 0, Committed: &okFalse, Error: "context deadline exceeded",
	})

	entries, _ := state.ReadLedger(dir)
	rec := ReconstructExpectedLedger(entries)
	rep := IntegrityCheckReport{Passed: true}
	failCritical := func(msg string) { rep.Passed = false; rep.Failures = append(rep.Failures, msg) }
	failIncomplete := func(msg string) {
		rep.Passed = false
		rep.VerificationIncomplete = true
		rep.Failures = append(rep.Failures, msg)
	}

	samples := reconcileWithConsistency(context.Background(), CheckOptions{
		EvidenceDir:    dir,
		CampaignID:     "M07A-P101",
		FullReconcile:  true,
		queryByIDsFn:   db.queryByIDs,
		queryByOpIDsFn: db.queryByOpIDs,
	}, &rep, rec.OrderedEntities, rec, failCritical, failIncomplete)
	if !rep.Passed || len(samples) != 1 || samples[0].OpID != "op-timeout-u" || samples[0].ExpectedHash != chkU {
		t.Fatalf("expected resolved ambiguous sample with post-timeout op/hash, got rep=%+v samples=%+v", rep, samples)
	}

	// Verify verifyRLSAccessSamples passes against HTTP server serving the committed post-timeout state.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("Authorization")
		if tok == "tok-t0" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        "ent-p101",
				"tenant_id": "t0",
				"op_id":     "op-timeout-u",
				"checksum":  chkU,
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	fx := &journeys.Fixtures{
		Users: []journeys.SyntheticUser{
			{TenantID: "t0", UserID: "u0", Token: "tok-t0"},
			{TenantID: "t1", UserID: "u1", Token: "tok-t1"},
		},
	}
	verifyRLSAccessSamples(context.Background(), CheckOptions{
		Client:      srv.Client(),
		BaseURL:     srv.URL,
		Fixtures:    fx,
		EvidenceDir: dir,
	}, samples, false, &rep, failCritical, failIncomplete)
	if !rep.Passed || rep.HTTPFailures != 0 || rep.HTTPVerifiedRows != 1 || rep.HTTPCrossTenantDenied != 1 {
		t.Fatalf("expected verifyRLSAccessSamples to pass cleanly on resolved ambiguous update, got %+v", rep)
	}

	// Also verify fallback inside verifyRLSAccessSamples when given pre-timeout ent directly.
	preTimeoutSample := []*ReconstructedEntity{{
		EntityID:        "ent-p101",
		TenantID:        "t0",
		OpID:            "op-base",
		ExpectedPresent: true,
		ExpectedHash:    journeys.CanonicalRecordChecksum("op-base", "OrigTitle"),
	}}
	repFallback := IntegrityCheckReport{Passed: true}
	verifyRLSAccessSamples(context.Background(), CheckOptions{
		Client:      srv.Client(),
		BaseURL:     srv.URL,
		Fixtures:    fx,
		EvidenceDir: dir,
	}, preTimeoutSample, false, &repFallback, func(msg string) {
		repFallback.Passed = false
		repFallback.Failures = append(repFallback.Failures, msg)
	}, func(msg string) {
		repFallback.Passed = false
		repFallback.VerificationIncomplete = true
		repFallback.Failures = append(repFallback.Failures, msg)
	})
	if !repFallback.Passed || repFallback.HTTPFailures != 0 || repFallback.AmbiguousOutcomesResolved != 1 {
		t.Fatalf("expected verifyRLSAccessSamples ledger fallback to resolve ambiguous update, got %+v", repFallback)
	}

	// P2-01: Undrained post-snapshot record_update intent MUST fail closed during drained FullReconcile.
	dirP2 := t.TempDir()
	stP2, _ := state.Open(dirP2, "M07A-P201", "dev", time.Hour)
	dbP2 := newMockSoakDB()
	appendCommittedCreate(t, stP2, dbP2, "op-settled", "ent-settled", "t0", "Settled")
	_, _ = stP2.AppendLedger(state.LedgerEntry{OpID: "op-init-c", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "InitC"})

	repP2 := runScopedReconcile(t, dirP2, dbP2, CheckOptions{
		CampaignID:              "M07A-P201",
		FullReconcile:           true,
		MaxRevalidationAttempts: 2,
		BeforeSQLVerifyHook: func(round int) {
			if round == 1 {
				chkC := journeys.CanonicalRecordChecksum("op-init-c", "InitC")
				dbP2.put(soakDBRow{ID: "ent-init-c", TenantID: "t0", OpID: "op-init-c", Title: "InitC", Checksum: chkC})
				ok := true
				_, _ = stP2.AppendLedger(state.LedgerEntry{OpID: "op-init-c", Phase: "ack", Kind: "record_create", TenantID: "t0", EntityID: "ent-init-c", ExpectedText: "InitC", ExpectedHash: chkC, HTTPStatus: 200, Committed: &ok})
				// Inject an undrained post-snapshot record_update on already-resolved ent-settled!
				_, _ = stP2.AppendLedger(state.LedgerEntry{OpID: "op-undrained-upd", Phase: "intent", Kind: "record_update", TenantID: "t0", EntityID: "ent-settled", ExpectedText: "UndrainedUpd"})
			}
		},
	})
	if repP2.Passed || !repP2.VerificationIncomplete || repP2.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" || repP2.UnresolvedInFlightRows != 1 {
		t.Fatalf("expected drained FullReconcile to fail closed on undrained post-snapshot record_update intent, got %+v", repP2)
	}
}
