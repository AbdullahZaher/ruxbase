package verifier

// R05-A (A11 finding B1): final reconciliation of an uncertain DELETE.
//
// bench/soak/cmd/faultlab/r05a_transport_status_test.go shows which ledger ack
// the corrected and the historical proxy produce for a DELETE that commits and
// then loses its response. This file feeds both ack shapes, plus negative
// controls, through the real reconcileWithConsistency path against the final
// committed database state.

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func appendR05ADelete(t *testing.T, st *state.Store, opID, entityID string, status int, errText string) {
	t.Helper()
	notCommitted := false
	for _, e := range []state.LedgerEntry{
		{OpID: opID, Phase: "intent", Kind: "record_delete", TenantID: "t0", EntityID: entityID, Deleted: true},
		{OpID: opID, Phase: "ack", Kind: "record_delete", TenantID: "t0", EntityID: entityID, Deleted: true,
			HTTPStatus: status, Committed: &notCommitted, Error: errText},
	} {
		if _, err := st.AppendLedger(e); err != nil {
			t.Fatal(err)
		}
	}
}

func TestR05AFinalReconciliationOfUncertainDelete(t *testing.T) {
	const transportErr = "Delete \"http://lb/api/collections/soak_items/records/ent-d\": EOF"
	cases := []struct {
		name          string
		status        int
		errText       string
		rowCommitted  bool // final DB state: was the delete committed?
		extraMissing  bool // a genuinely missing, committed row on another entity
		wantPassed    bool
		wantMissing   int
		wantAmbiguous int
	}{
		// Corrected harness: transport loss stays ambiguous; DB shows the delete committed.
		{name: "transport_loss_delete_committed", status: 0, errText: transportErr, rowCommitted: true, wantPassed: true, wantAmbiguous: 1},
		// Corrected harness: transport loss stays ambiguous; DB shows the delete did not commit.
		{name: "transport_loss_delete_not_committed", status: 0, errText: transportErr, rowCommitted: false, wantPassed: true},
		// Historical harness signature: synthetic 502 for a delete that actually committed.
		{name: "historical_synthetic_502_delete_committed", status: 502, errText: "delete status 502", rowCommitted: true, wantPassed: false, wantMissing: 1},
		// Authoritative rejection, delete not committed: row present and expected.
		{name: "explicit_502_delete_not_committed", status: 502, errText: "delete status 502", rowCommitted: false, wantPassed: true},
		// Negative control: ambiguity on one entity must not mask a genuine loss on another.
		{name: "ambiguous_delete_does_not_mask_genuine_missing_row", status: 0, errText: transportErr, rowCommitted: true, extraMissing: true, wantPassed: false, wantMissing: 1, wantAmbiguous: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := state.Open(dir, "R05A-RECONCILE", "dev", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			db := newMockSoakDB()
			appendCommittedCreate(t, st, db, "op-base-d", "ent-d", "t0", "ToDelete")
			appendCommittedCreate(t, st, db, "op-keep", "ent-keep", "t0", "Keep")
			appendR05ADelete(t, st, "del-d", "ent-d", tc.status, tc.errText)
			if tc.rowCommitted {
				db.delete("ent-d")
			}
			if tc.extraMissing {
				db.delete("ent-keep") // committed create, no delete intent: real loss
			}

			rep := runScopedReconcile(t, dir, db, CheckOptions{CampaignID: "R05A-RECONCILE", FullReconcile: true})

			if rep.Passed != tc.wantPassed || rep.ConfirmedMissingRows != tc.wantMissing || rep.AmbiguousOutcomesResolved != tc.wantAmbiguous {
				t.Fatalf("passed=%v missing=%d ambiguous=%d, want passed=%v missing=%d ambiguous=%d; report=%+v",
					rep.Passed, rep.ConfirmedMissingRows, rep.AmbiguousOutcomesResolved,
					tc.wantPassed, tc.wantMissing, tc.wantAmbiguous, rep)
			}
			if tc.wantMissing > 0 {
				if rep.StatusLabel != "FAILED" || rep.VerificationIncomplete {
					t.Fatalf("confirmed missing row must be a definite integrity failure, got status=%s incomplete=%v",
						rep.StatusLabel, rep.VerificationIncomplete)
				}
				wantID := "ent-d"
				if tc.extraMissing {
					wantID = "ent-keep"
				}
				if strings.Join(rep.ConfirmedMissingEntityIDs, ",") != wantID {
					t.Fatalf("confirmed missing entity = %v, want [%s]", rep.ConfirmedMissingEntityIDs, wantID)
				}
			} else if rep.StatusLabel != "PASSED" {
				t.Fatalf("expected PASSED, got %s: %v", rep.StatusLabel, rep.Failures)
			}
		})
	}
}
