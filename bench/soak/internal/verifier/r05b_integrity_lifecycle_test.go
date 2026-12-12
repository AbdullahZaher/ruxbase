package verifier

// R05-B (A11): integrity verification lifecycle.
//
// Historical artifact 16176788219 ended with "INTEGRITY_VERIFICATION_INCOMPLETE:
// 13 unresolved or concurrent in-flight operation(s) after revalidation budget"
// and an emergency stop. The export holds no per-operation ledger, so the 13
// operations cannot be resolved retrospectively. These tests pin the fail-closed
// behavior with the same revalidation budget the campaign used by default
// shape: they never raise the budget to obtain a pass.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

const (
	r05bInFlightOps = 13
	r05bBudget      = 3
)

var errR05BUnavailable = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")

func r05bOptions(campaign string) CheckOptions {
	return CheckOptions{
		CampaignID:              campaign,
		FullReconcile:           true,
		MaxRevalidationAttempts: r05bBudget,
		RevalidationDelay:       time.Millisecond,
	}
}

// r05bSeedInFlight writes r05bInFlightOps committed creates, then an update
// intent for each one that is never acknowledged (a concurrent in-flight
// mutation whose outcome is unknown).
func r05bSeedInFlight(t *testing.T, st *state.Store, db *mockSoakDB) []string {
	t.Helper()
	var ops []string
	for i := 0; i < r05bInFlightOps; i++ {
		ent := fmt.Sprintf("ent-r05b-%02d", i)
		appendCommittedCreate(t, st, db, "op-c-"+ent, ent, "t0", "Base "+ent)
		op := "op-u-" + ent
		title := "InFlight " + ent
		if _, err := st.AppendLedger(state.LedgerEntry{OpID: op, Phase: "intent", Kind: "record_update", TenantID: "t0",
			EntityID: ent, ExpectedText: title, ExpectedHash: journeys.CanonicalRecordChecksum(op, title)}); err != nil {
			t.Fatal(err)
		}
		ops = append(ops, ent)
	}
	return ops
}

// r05bSettle acknowledges every in-flight update as committed and applies it to the database.
func r05bSettle(t *testing.T, st *state.Store, db *mockSoakDB, ents []string) {
	t.Helper()
	ok := true
	for _, ent := range ents {
		op, title := "op-u-"+ent, "InFlight "+ent
		chk := journeys.CanonicalRecordChecksum(op, title)
		db.put(soakDBRow{ID: ent, TenantID: "t0", OpID: op, Title: title, Checksum: chk})
		if _, err := st.AppendLedger(state.LedgerEntry{OpID: op, Phase: "ack", Kind: "record_update", TenantID: "t0",
			EntityID: ent, ExpectedText: title, ExpectedHash: chk, HTTPStatus: 200, Committed: &ok}); err != nil {
			t.Fatal(err)
		}
	}
}

// unavailableOnCalls mirrors querySoakItemsBatch: a failed read is classified on
// the report before the error is returned.
func unavailableOnCalls(failing map[int32]bool, calls *atomic.Int32) queryWrapper {
	return func(rep *IntegrityCheckReport, next func(context.Context, []string) (map[string]soakDBRow, error)) func(context.Context, []string) (map[string]soakDBRow, error) {
		return func(ctx context.Context, ids []string) (map[string]soakDBRow, error) {
			if failing[calls.Add(1)] {
				classifySQLError(rep, fmt.Sprintf("batch query soak_items (%d ids)", len(ids)), errR05BUnavailable)
				return nil, errR05BUnavailable
			}
			return next(ctx, ids)
		}
	}
}

func assertIncompleteNotLoss(t *testing.T, rep IntegrityCheckReport) {
	t.Helper()
	if rep.Passed || !rep.VerificationIncomplete || rep.StatusLabel != "INTEGRITY_VERIFICATION_INCOMPLETE" {
		t.Fatalf("expected fail-closed INTEGRITY_VERIFICATION_INCOMPLETE, got passed=%v incomplete=%v status=%s failures=%v",
			rep.Passed, rep.VerificationIncomplete, rep.StatusLabel, rep.Failures)
	}
	if rep.ConfirmedMissingRows != 0 || rep.CorruptedChecksumRows != 0 {
		t.Fatalf("incomplete verification must not be reported as confirmed loss: %+v", rep)
	}
}

func TestR05BUnresolvedInFlightOperationsFailClosed(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir, "R05B-INFLIGHT", "dev", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	db := newMockSoakDB()
	r05bSeedInFlight(t, st, db)

	rep := runScopedReconcile(t, dir, db, r05bOptions("R05B-INFLIGHT"))

	assertIncompleteNotLoss(t, rep)
	if rep.UnresolvedInFlightRows != r05bInFlightOps || !rep.RevalidationBudgetExhausted || rep.RevalidationAttemptsUsed != r05bBudget {
		t.Fatalf("expected %d unresolved after the %d-round budget, got unresolved=%d exhausted=%v rounds=%d",
			r05bInFlightOps, r05bBudget, rep.UnresolvedInFlightRows, rep.RevalidationBudgetExhausted, rep.RevalidationAttemptsUsed)
	}
	if rep.PhysicallyPresent != 0 {
		t.Fatalf("unresolved in-flight mutations must not be counted as verified, got PhysicallyPresent=%d", rep.PhysicallyPresent)
	}
}

func TestR05BConfirmedLossIsNotDowngradedToIncomplete(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir, "R05B-LOSS", "dev", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	db := newMockSoakDB()
	r05bSeedInFlight(t, st, db)
	appendCommittedCreate(t, st, db, "op-c-lost", "ent-lost", "t0", "Lost")
	db.delete("ent-lost")

	rep := runScopedReconcile(t, dir, db, r05bOptions("R05B-LOSS"))

	if rep.Passed || rep.StatusLabel != "FAILED" || rep.ConfirmedMissingRows != 1 || rep.UnresolvedInFlightRows != r05bInFlightOps {
		t.Fatalf("confirmed loss alongside unresolved operations must be FAILED with both counted, got status=%s missing=%d unresolved=%d",
			rep.StatusLabel, rep.ConfirmedMissingRows, rep.UnresolvedInFlightRows)
	}
}

func TestR05BFinalReconciliationAfterOperationsSettle(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir, "R05B-SETTLE", "dev", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	db := newMockSoakDB()
	ents := r05bSeedInFlight(t, st, db)
	assertIncompleteNotLoss(t, runScopedReconcile(t, dir, db, r05bOptions("R05B-SETTLE")))

	r05bSettle(t, st, db, ents)
	rep := runScopedReconcile(t, dir, db, r05bOptions("R05B-SETTLE"))

	if !rep.Passed || rep.StatusLabel != "PASSED" || rep.UnresolvedInFlightRows != 0 || rep.PhysicallyPresent != r05bInFlightOps {
		t.Fatalf("settled operations must reconcile against the final committed state, got %+v", rep)
	}
}

func TestR05BTemporaryDatabaseUnavailability(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failing map[int32]bool
	}{
		{name: "initial_read", failing: map[int32]bool{1: true}},
		{name: "revalidation_round", failing: map[int32]bool{2: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := state.Open(dir, "R05B-UNAVAILABLE", "dev", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			db := newMockSoakDB()
			ents := r05bSeedInFlight(t, st, db)
			r05bSettle(t, st, db, ents[:1]) // one settled row so the first read has targets
			var calls atomic.Int32

			down := runScopedReconcileWith(t, dir, db, r05bOptions("R05B-UNAVAILABLE"), unavailableOnCalls(tc.failing, &calls))

			assertIncompleteNotLoss(t, down)
			if down.ConnectionErrors == 0 {
				t.Fatalf("database unavailability must be recorded as a connection error, got %+v", down)
			}

			r05bSettle(t, st, db, ents[1:])
			up := runScopedReconcile(t, dir, db, r05bOptions("R05B-UNAVAILABLE"))
			if !up.Passed || up.StatusLabel != "PASSED" || up.PhysicallyPresent != r05bInFlightOps {
				t.Fatalf("verification after recovery must reconcile normally, got %+v", up)
			}
		})
	}
}

// A failed mandatory check stays in the campaign record: a later passing
// check after recovery cannot silently remove it.
func TestR05BFailedMandatoryCheckSurvivesLaterPass(t *testing.T) {
	dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: 3600 * time.Second})
	f, err := os.Create(filepath.Join(dir, "integrity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []IntegrityCheckReport{
		{TimestampUTC: "2026-11-16T00:30:00Z", CampaignID: "W11-05-PILOT-UNIT", Passed: false, VerificationIncomplete: true,
			StatusLabel: "INTEGRITY_VERIFICATION_INCOMPLETE", ConnectionErrors: 1, UnresolvedInFlightRows: r05bInFlightOps,
			RevalidationBudgetExhausted: true},
		{TimestampUTC: "2026-11-16T01:00:00Z", CampaignID: "W11-05-PILOT-UNIT", FullReconcile: true, Passed: true, StatusLabel: "PASSED"},
	} {
		if err := appendTestLine(f, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rep, err := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Verdict != "FAIL" || rep.IntegrityChecksFailed != 1 || rep.IntegrityChecksPassed != 1 {
		t.Fatalf("incomplete mandatory check must remain a failure after a later pass, got verdict=%s failed=%d passed=%d",
			rep.Verdict, rep.IntegrityChecksFailed, rep.IntegrityChecksPassed)
	}
}
