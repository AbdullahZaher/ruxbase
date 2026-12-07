package journeys

import (
	"context"
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
)

type diagnosticJournalSource struct {
	SSEEvidenceSource
	head     recovery.ObsJournalPosition
	headErr  error
	called   bool
	tenant   string
	from, to recovery.ObsJournalPosition
}

func (s *diagnosticJournalSource) Head(context.Context) (recovery.ObsJournalPosition, error) {
	return s.head, s.headErr
}

func (s *diagnosticJournalSource) Journal(_ context.Context, tenant string, from, to recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	s.called, s.tenant, s.from, s.to = true, tenant, from, to
	return []recovery.JournalRow{{ID: "row"}}, func(recovery.JournalRow) recovery.Authz {
		return recovery.Authz{Known: true, Allowed: true}
	}, nil
}

func TestDiagnosticJournalUsesIndependentHeadNotMissingClose(t *testing.T) {
	head := recovery.ObsJournalPosition{ID: "row", Created: "2026-12-07 12:00:00+00", Xid: "123"}
	src := &diagnosticJournalSource{head: head}
	rows, auth, got, err := diagnosticJournal(context.Background(), src, "tenant")
	if err != nil || got != head || !src.called || src.from != head || src.to != head || src.tenant != "tenant" ||
		len(rows) != 1 || !auth(rows[0]).Allowed {
		t.Fatalf("diagnostic inventory did not use independent head: %v, %+v", err, src)
	}
}

func TestDiagnosticJournalRejectsMissingHead(t *testing.T) {
	for _, src := range []*diagnosticJournalSource{
		{head: recovery.ObsJournalPosition{Empty: true}},
		{head: recovery.ObsJournalPosition{ID: "row"}},
		{headErr: errors.New("unavailable")},
	} {
		if _, _, _, err := diagnosticJournal(context.Background(), src, "tenant"); err == nil || src.called {
			t.Fatal("missing independent head accepted")
		}
	}
}

func TestDiagnosticCrashSuccessorHandoff(t *testing.T) {
	user := SyntheticUser{UserID: "principal", TenantID: "tenant"}
	first := recovery.ConnectionBundle{
		ClientReportedID: "server-a", ClientConnectionID: "attempt-a",
		ClientCommittedCursor: "123_j.rt.row", Generation: 2,
	}
	next := recovery.ConnectionBundle{
		ClientReportedID: "server-b", ClientConnectionID: "attempt-b",
		ClientRequestedCursor: first.ClientCommittedCursor, Generation: 2,
	}
	st := &formalSubscriberState{}
	if pair := st.diagnosticHandoff(user, first, true); pair != nil {
		t.Fatal("missing predecessor produced a pair")
	}
	pair := st.diagnosticHandoff(user, next, false)
	if len(pair) != 2 || pair[0].ClientConnectionID != "attempt-a" || pair[1].ClientConnectionID != "attempt-b" {
		t.Fatalf("missing direct successor: %+v", pair)
	}
	if pair[0].Observation.Closed || pair[0].PlannedClose || st.prev != nil || st.diagnosticPredecessor != nil {
		t.Fatal("diagnostic handoff synthesized close or polluted signed replay chain")
	}
}

func TestDiagnosticCrashSuccessorRejectsNonmatchingHandoff(t *testing.T) {
	user := SyntheticUser{UserID: "principal", TenantID: "tenant"}
	first := recovery.ConnectionBundle{
		ClientReportedID: "server-a", ClientConnectionID: "attempt-a",
		ClientCommittedCursor: "123_j.rt.row", Generation: 2,
	}
	for _, name := range []string{"tenant", "principal", "generation", "cursor", "server", "attempt", "missing", "intervening"} {
		t.Run(name, func(t *testing.T) {
			st := &formalSubscriberState{}
			st.diagnosticHandoff(user, first, true)
			next := recovery.ConnectionBundle{
				ClientReportedID: "server-b", ClientConnectionID: "attempt-b",
				ClientRequestedCursor: first.ClientCommittedCursor, Generation: 2,
			}
			other := user
			switch name {
			case "tenant":
				other.TenantID = "different"
			case "principal":
				other.UserID = "different"
			case "generation":
				next.Generation++
			case "cursor":
				next.ClientRequestedCursor = "123_j.rt.other"
			case "server":
				next.ClientReportedID = first.ClientReportedID
			case "attempt":
				next.ClientConnectionID = first.ClientConnectionID
			case "missing":
				next.ClientRequestedCursor = ""
			case "intervening":
				st.diagnosticPredecessor = nil
			}
			if pair := st.diagnosticHandoff(other, next, false); pair != nil || st.diagnosticPredecessor != nil {
				t.Fatal("nonmatching successor retained or accepted")
			}
		})
	}
}

func TestFormalScopeChangeFencesPreviousRecovery(t *testing.T) {
	p := &SSEPool{}
	st := &formalSubscriberState{
		prev: &recovery.ConnectionBundle{}, deferred: true, recoveryGen: 7,
		diagnosticPredecessor: &diagnosticPredecessor{principal: "old"},
	}
	p.resetFormalScope(0, st)
	if st.prev != nil || st.deferred || st.recoveryGen != 0 || st.diagnosticPredecessor != nil {
		t.Fatal("previous scope remained eligible for recovery credit")
	}
}

func TestSSECaptureFailureMarkerCannotBeOverwritten(t *testing.T) {
	const missing = "123_j.missing.gap"
	if pinSSECaptureFailure("", "123_j.rt.row") != "" ||
		pinSSECaptureFailure("", missing) != missing ||
		pinSSECaptureFailure(missing, "124_j.rt.next") != missing ||
		pinSSECaptureFailure(missing, "125_j.missing.other") != missing {
		t.Fatal("non-resumable marker was lost or ordinary cursor was pinned")
	}
}
