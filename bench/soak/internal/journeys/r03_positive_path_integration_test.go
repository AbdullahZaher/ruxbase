package journeys_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/verifier"
)

// R03 positive path, controlled (synthetic) evidence. The real producer
// (formalConnectionEnded → recordCrashReconstruction), the real signed ledger
// and the real verifier run together on the one shape the approved contract
// covers: Q complete, P crashed (no server observation), S an observed direct
// cursor successor with a complete normal replay. Lifecycle events that the
// pool emits elsewhere are injected in production order. When
// R03_INTEGRATION_OUT is set, the dumps and the verifier report are kept for
// the hosted comparator run documented in the R03 evidence.

type r03Source struct {
	rows []recovery.JournalRow
	obs  map[string]recovery.Observation
}

func (s *r03Source) Observation(_ context.Context, id string) (recovery.Observation, error) {
	o, ok := s.obs[id]
	if !ok {
		return recovery.Observation{}, errors.New("observation destroyed with the node")
	}
	return o, nil
}

func (s *r03Source) Journal(context.Context, string, recovery.ObsJournalPosition, recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	return s.rows, func(recovery.JournalRow) recovery.Authz { return recovery.Authz{Known: true, Allowed: true} }, nil
}

func (s *r03Source) Head(context.Context) (recovery.ObsJournalPosition, error) {
	r := s.rows[len(s.rows)-1]
	return recovery.ObsJournalPosition{Created: r.Created, ID: r.ID, Xid: r.Xid}, nil
}

func (s *r03Source) AuthorizedState(context.Context, string) (map[string]recovery.RecordVersion, error) {
	return nil, errors.New("not used")
}

func (s *r03Source) AuthorizedAtEnd(context.Context, string, string) (bool, error) { return true, nil }

type r03World struct {
	rows map[string]recovery.JournalRow
}

func newR03World() *r03World {
	base := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	w := &r03World{rows: map[string]recovery.JournalRow{}}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("rt.r%d", i)
		w.rows[id] = recovery.JournalRow{Created: base.Add(time.Duration(i) * time.Second).Format("2006-01-02 15:04:05.000000+00"),
			Xid: fmt.Sprint(5000 + i), ID: id, CollectionID: "col", RecordID: "rec-" + id, Op: "create"}
	}
	return w
}

func (w *r03World) pos(id string) recovery.ObsJournalPosition {
	r := w.rows[id]
	return recovery.ObsJournalPosition{Created: r.Created, ID: r.ID, Xid: r.Xid}
}

func (w *r03World) sse(id string) string {
	ts, _ := time.Parse("2006-01-02 15:04:05.000000+00", w.rows[id].Created)
	return fmt.Sprintf("%d_j.%s", ts.UnixMilli(), id)
}

func (w *r03World) client(id string) recovery.ClientFrame {
	return recovery.ClientFrame{SSEID: w.sse(id), Name: "col/*", RecordID: w.rows[id].RecordID, Action: "create"}
}

func (w *r03World) frame(seq int64, id, origin, window string) recovery.ObsFrame {
	f := recovery.ObsFrame{Seq: seq, SSEID: w.sse(id), Name: "col/*", Origin: origin, Window: window, CollectionID: "col",
		RecordID: w.rows[id].RecordID, Op: "create", Enqueued: true, Written: true, WriteSeq: seq}
	if origin == "replay" {
		f.JournalID = id
	}
	return f
}

func control(seq int64, id string) recovery.ObsFrame {
	return recovery.ObsFrame{Seq: seq, SSEID: id, Name: "PB_CONNECT", Origin: "control", Enqueued: true, Written: true, WriteSeq: seq}
}

type r03Run struct {
	report *verifier.SSERecoveryEvidenceReport
	events []state.SSERecoveryEvidenceEvent
	dumps  string
}

// runR03PositivePath drives Q (fresh), P (crashed) and S (replay from P's
// committed cursor). mutateS may change S's capture or observation.
func runR03PositivePath(t *testing.T, freshQ bool, mutateS func(w *r03World, obs *recovery.Observation, frames *[]recovery.ClientFrame)) r03Run {
	t.Helper()
	w := newR03World()
	sObs := recovery.Observation{ClientID: "server-s", PrincipalID: "user-1", TenantID: "tenant-1", Bound: true, BindCount: 1, Closed: true,
		BindJournal: w.pos("rt.r3"), JournalAtClose: w.pos("rt.r4"),
		Replay: []recovery.ObsReplayWindow{{Window: "w1", Cursor: w.sse("rt.r2"), Decision: "complete",
			Candidates: []recovery.ObsReplayCandidate{{JournalID: "rt.r3", CollectionID: "col", RecordID: "rec-rt.r3", Op: "create", Disposition: "sent"}}}},
		Frames: []recovery.ObsFrame{control(1, "cid-s"), w.frame(2, "rt.r3", "replay", "w1"), w.frame(3, "rt.r4", "live", "")}}
	sFrames := []recovery.ClientFrame{{SSEID: "cid-s", Name: "PB_CONNECT"}, w.client("rt.r3"), w.client("rt.r4")}
	if mutateS != nil {
		mutateS(w, &sObs, &sFrames)
	}
	src := &r03Source{
		rows: []recovery.JournalRow{w.rows["rt.r0"], w.rows["rt.r1"], w.rows["rt.r2"], w.rows["rt.r3"], w.rows["rt.r4"]},
		obs: map[string]recovery.Observation{
			"server-s": sObs,
		},
	}
	// Q is either a fresh stream (no signed replay outcome when complete) or
	// resumed from r0 with its own complete, signed replay of r1.
	qObs := recovery.Observation{ClientID: "server-q", PrincipalID: "user-1", TenantID: "tenant-1", Bound: true, BindCount: 1, Closed: true,
		BindJournal: w.pos("rt.r0"), JournalAtClose: w.pos("rt.r1"),
		Frames: []recovery.ObsFrame{control(1, "cid-q"), w.frame(2, "rt.r1", "live", "")}}
	qRequested := ""
	if !freshQ {
		qRequested = w.sse("rt.r0")
		qObs.BindJournal = w.pos("rt.r1")
		qObs.Replay = []recovery.ObsReplayWindow{{Window: "w0", Cursor: qRequested, Decision: "complete",
			Candidates: []recovery.ObsReplayCandidate{{JournalID: "rt.r1", CollectionID: "col", RecordID: "rec-rt.r1", Op: "create", Disposition: "sent"}}}}
		qObs.Frames = []recovery.ObsFrame{control(1, "cid-q"), w.frame(2, "rt.r1", "replay", "w0")}
	}
	src.obs["server-q"] = qObs

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	campaign := "DEV-ONLY-FAULTLAB-s7-soak-evidence-1"
	identity := state.SSERecoveryEvidenceIdentity{CampaignID: campaign, AppRevision: strings.Repeat("a", 40),
		AppBinarySHA256: strings.Repeat("b", 64), ToolRevision: strings.Repeat("c", 40), ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256: state.SSERecoveryEvidencePublicKeyHash(pub), SchemaVersion: state.SSERecoveryEvidenceSchemaV2}
	dir := t.TempDir()
	store, err := state.Open(dir, campaign, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	run := r03Run{dumps: t.TempDir()}
	if out := os.Getenv("R03_INTEGRATION_OUT"); out != "" {
		run.dumps = out
	}
	old := journeys.FormalDumpDir
	journeys.FormalDumpDir = run.dumps
	t.Cleanup(func() { journeys.FormalDumpDir = old })

	const process = "process-r03"
	record := func(e state.SSERecoveryEvidenceEvent) error {
		run.events = append(run.events, e)
		return store.AppendSSERecoveryEvidence(e, priv)
	}
	pool := journeys.NewFormalPoolForTest(src, identity, process, record)
	user := journeys.SyntheticUser{UserID: "user-1", TenantID: "tenant-1"}
	lifecycle := func(conn, connected string, mut func(*state.SSERecoveryEvidenceEvent)) {
		for _, typ := range []string{state.SSERecoveryEvidenceConnectionAttempted, connected, state.SSERecoveryEvidenceSubscribed, state.SSERecoveryEvidenceDisconnected} {
			e := state.SSERecoveryEvidenceEvent{EventType: typ, Identity: identity, SubscriberID: "subscriber-0",
				PrincipalID: user.UserID, TenantID: user.TenantID, ProcessInstance: process, ConnectionID: conn}
			if typ == state.SSERecoveryEvidenceDisconnected && mut != nil {
				mut(&e)
			}
			if err := record(e); err != nil {
				t.Fatalf("lifecycle %s %s: %v", conn, typ, err)
			}
		}
	}
	st := &journeys.FormalStateForTest{}
	lifecycle("attempt-q", state.SSERecoveryEvidenceConnected, nil)
	pool.EndFormalConnectionForTest(0, user, "attempt-q", 0, journeys.NewFormalCaptureForTest("server-q", qRequested, w.sse("rt.r1"),
		[]recovery.ClientFrame{{SSEID: "cid-q", Name: "PB_CONNECT"}, w.client("rt.r1")}), st)
	lifecycle("attempt-p", state.SSERecoveryEvidenceReconnected, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.FailureClass = "failed", "transport" })
	pool.EndFormalConnectionForTest(0, user, "attempt-p", 0, journeys.NewFormalCaptureForTest("server-p", w.sse("rt.r1"), w.sse("rt.r2"),
		[]recovery.ClientFrame{{SSEID: "cid-p", Name: "PB_CONNECT"}, w.client("rt.r2")}), st)
	lifecycle("attempt-s", state.SSERecoveryEvidenceReconnected, nil)
	pool.EndFormalConnectionForTest(0, user, "attempt-s", 0, journeys.NewFormalCaptureForTest("server-s", w.sse("rt.r2"), sFrames[len(sFrames)-1].SSEID, sFrames), st)
	if err := record(state.SSERecoveryEvidenceEvent{EventType: state.SSERecoveryEvidenceFinalized, Identity: identity, SubscriberID: "subscriber-0",
		PrincipalID: user.UserID, TenantID: user.TenantID, ProcessInstance: process, ConnectionID: "attempt-s", Outcome: "ok"}); err != nil {
		t.Fatal(err)
	}

	run.report, err = verifier.ReconcileSSERecoveryEvidence(verifier.SSERecoveryEvidenceReconcileOptions{
		EvidenceDir: dir, Identity: identity, PublicKey: pub, Checkpoint: store.Snapshot(), ExpectedSubscribers: 1})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if out := os.Getenv("R03_INTEGRATION_OUT"); out != "" {
		raw, _ := json.MarshalIndent(map[string]any{"campaignId": campaign, "sseRecoveryEvidence": run.report}, "", " ")
		if err := os.WriteFile(filepath.Join(out, "verifier-reconciliation.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func (r r03Run) crashEvents() []state.SSERecoveryEvidenceEvent {
	var out []state.SSERecoveryEvidenceEvent
	for _, e := range r.events {
		if e.EventType == state.SSERecoveryEvidenceCrashReceiptReconstructed {
			out = append(out, e)
		}
	}
	return out
}

func TestR03PositivePathProducerLedgerVerifierIntegration(t *testing.T) {
	run := runR03PositivePath(t, false, nil)
	ev := run.crashEvents()
	if len(ev) != 1 || ev[0].Outcome != "candidate" || ev[0].ReconstructedRows != 2 || ev[0].HistoryPredecessor != "attempt-p" || ev[0].ConnectionID != "attempt-s" {
		t.Fatalf("producer must sign exactly one candidate for P on S: %+v", ev)
	}
	r := run.report
	if !r.EvidenceValid || r.CrashReceiptCandidates != 1 || r.CrashReceiptUnresolved != 0 || len(r.CrashReceiptReconstructions) != 1 {
		t.Fatalf("verifier must count one signed candidate: valid=%v cand=%d unres=%d failures=%v", r.EvidenceValid, r.CrashReceiptCandidates, r.CrashReceiptUnresolved, r.FailureReasons)
	}
	e := r.CrashReceiptReconstructions[0]
	if e.Crashed != "attempt-p" || e.Successor != "attempt-s" || e.CrashedPredecessor != "attempt-q" || e.RequiredRows != 2 || e.HistoryLinked || e.CursorSHA256 != ev[0].HistoryCursorSHA256 {
		t.Fatalf("verifier entry does not bind the signed adjacency: %+v", e)
	}
	// Separation: the crashed report stays ambiguous and nothing becomes replay credit.
	for _, e := range run.events {
		if e.ConnectionID == "attempt-q" && e.EventType == state.SSERecoveryEvidenceReplayReconciled && e.Outcome != "complete" {
			t.Fatalf("fixture Q must be signed complete: %+v", e)
		}
	}
	if r.UnexplainedMissing != 1 || r.ReplayCoverageEstablished || r.StateRecoveryCandidate {
		t.Fatalf("crash reconstruction changed replay or state outcomes: unexplained=%d replay=%v state=%v", r.UnexplainedMissing, r.ReplayCoverageEstablished, r.StateRecoveryCandidate)
	}
	for _, name := range []string{"chain-subscriber-0-attempt-p.json", "chain-subscriber-0-attempt-s-crash-successor.json"} {
		if _, err := os.Stat(filepath.Join(run.dumps, name)); err != nil {
			t.Fatalf("comparator input %s was not dumped: %v", name, err)
		}
	}
}

// Negative control on the same integrated path: a genuinely missing required
// row on S (r3 never delivered) must be signed and counted unresolved.
func TestR03PositivePathIntegrationMissingRowIsUnresolved(t *testing.T) {
	run := runR03PositivePath(t, false, func(w *r03World, obs *recovery.Observation, frames *[]recovery.ClientFrame) {
		obs.Replay[0].Candidates = nil
		obs.Frames = []recovery.ObsFrame{control(1, "cid-s"), w.frame(2, "rt.r4", "live", "")}
		*frames = []recovery.ClientFrame{{SSEID: "cid-s", Name: "PB_CONNECT"}, w.client("rt.r4")}
	})
	for _, e := range run.crashEvents() {
		if e.Outcome == "candidate" {
			t.Fatalf("missing row was reconstructed: %+v", e)
		}
	}
	if run.report.CrashReceiptCandidates != 0 {
		t.Fatalf("verifier counted a candidate for a missing row: %+v", run.report.CrashReceiptReconstructions)
	}
}

// Regression for the defect this integration exposed: a fresh Q signs no
// replay outcome, so the producer's candidate is ineligible (control 4). The
// verifier must classify it unresolved; before the fix it rejected the ledger.
func TestR03PositivePathIntegrationUnsignedCrashedPredecessorIsUnresolved(t *testing.T) {
	run := runR03PositivePath(t, true, nil)
	r := run.report
	if !r.EvidenceValid || r.CrashReceiptCandidates != 0 || r.CrashReceiptUnresolved != 1 {
		t.Fatalf("want a valid ledger with one unresolved classification: valid=%v cand=%d unres=%d", r.EvidenceValid, r.CrashReceiptCandidates, r.CrashReceiptUnresolved)
	}
	if e := r.CrashReceiptReconstructions[0]; e.Outcome != "unresolved" || e.Reason != "predecessor_report" || e.RequiredRows != 0 {
		t.Fatalf("unexpected classification: %+v", e)
	}
}
