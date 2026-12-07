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
