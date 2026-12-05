package verifier

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// seedTrust holds the external trust inputs of seeded formal campaigns (never stored in the evidence dir).
var seedTrust sync.Map // evidence dir -> seededTrust

type seededTrust struct {
	identity state.SSERecoveryEvidenceIdentity
	pub      ed25519.PublicKey
}

// formalizeSeedDir turns a seeded qualifying campaign into a genuinely formal one: the compiled-in
// profile is bound to the manifest and checkpoint, SSE coverage counters satisfy the approved
// thresholds, and a real signed V2 ledger (12 subscribers, reconciled replay, finalized) is written
// through the production Store. Nothing is stubbed in the verifier.
func formalizeSeedDir(t *testing.T, dir string) {
	t.Helper()
	var cp state.Checkpoint
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || json.Unmarshal(raw, &cp) != nil {
		t.Fatalf("read seed checkpoint: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := verifierTestIdentity(t, cp.CampaignID, pub)
	identity.SchemaVersion = state.SSERecoveryEvidenceSchemaV2
	// bind the evidence to the seed's frozen candidate
	var frozen state.CandidateManifest
	if raw, err := os.ReadFile(filepath.Join(dir, "candidate-manifest.json")); err == nil && json.Unmarshal(raw, &frozen) == nil {
		if len(frozen.GitCommitSHA) == 40 {
			identity.AppRevision = frozen.GitCommitSHA
		}
		identity.AppBinarySHA256 = strings.Repeat("b", 64)
	}

	// Build the ledger with the production Store in a scratch directory, then adopt it.
	scratch := t.TempDir()
	store, err := state.Open(scratch, cp.CampaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const subscribers = 12
	for i := 0; i < subscribers; i++ {
		conn := fmt.Sprintf("connection-%d", i)
		for _, typ := range []string{
			state.SSERecoveryEvidenceConnectionAttempted, state.SSERecoveryEvidenceConnected,
			state.SSERecoveryEvidenceSubscribed, state.SSERecoveryEvidenceDisconnected,
			state.SSERecoveryEvidenceReplayReconciled, state.SSERecoveryEvidenceFinalized,
		} {
			e := state.SSERecoveryEvidenceEvent{
				EventType: typ, Identity: identity, SubscriberID: fmt.Sprintf("subscriber-%d", i),
				PrincipalID: fmt.Sprintf("user-%012d", i), TenantID: fmt.Sprintf("tenant-%012d", i),
				ProcessInstance: "process-seed", ConnectionID: conn,
			}
			switch typ {
			case state.SSERecoveryEvidenceReplayReconciled:
				e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", strings.Repeat("a", 64), 1, 3
			case state.SSERecoveryEvidenceFinalized:
				e.Outcome = "ok"
			}
			if err := store.AppendSSERecoveryEvidence(e, priv); err != nil {
				t.Fatalf("seed ledger append %s: %v", typ, err)
			}
		}
	}
	anchor := store.Snapshot()
	ledger, err := os.ReadFile(filepath.Join(scratch, "sse-recovery.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sse-recovery.jsonl"), ledger, 0o640); err != nil {
		t.Fatal(err)
	}

	binding := state.CurrentProfileBinding()
	cp.QualificationProfileID, cp.QualificationProfileSHA256 = binding.ID, binding.SHA256
	cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash = anchor.SSERecoveryEvidenceSeq, anchor.SSERecoveryEvidenceHash
	cp.ExpectedSSEClients, cp.ExpectedTenants = subscribers, subscribers
	cp.SSESubSuccess, cp.SSEDistinctSubscribersBound, cp.SSEDistinctSubscribersDeliv, cp.SSEDistinctTenantsDeliv = 36, subscribers, subscribers, subscribers
	cp.SSEPlannedReconnects, cp.SSEEventsRecv, cp.SSEUnknownOriginEvents = 24, 1200, 1200
	cp.SSERecoveryEvidenceMode = state.SSERecoveryEvidenceContainmentV1
	if err := state.WriteJSON(filepath.Join(dir, "state.json"), cp); err != nil {
		t.Fatal(err)
	}

	var man state.CandidateManifest
	mraw, err := os.ReadFile(filepath.Join(dir, "candidate-manifest.json"))
	if err != nil || json.Unmarshal(mraw, &man) != nil {
		t.Fatalf("read seed manifest: %v", err)
	}
	man.QualificationProfileID, man.QualificationProfileSHA256 = binding.ID, binding.SHA256
	man.LinuxBinarySHA256, man.DeployedBinarySHA256 = identity.AppBinarySHA256, identity.AppBinarySHA256
	if err := state.WriteJSON(filepath.Join(dir, "candidate-manifest.json"), man); err != nil {
		t.Fatal(err)
	}
	seedTrust.Store(dir, seededTrust{identity: identity, pub: pub})
}

// withSeedTrust supplies the external trust inputs registered for a seeded formal campaign, unless the
// caller already provided its own. Campaigns without a registered seed get exactly what they passed.
func withSeedTrust(dir string, opts ReconcileOptions) ReconcileOptions {
	if opts.SSERecoveryEvidenceIdentity != nil {
		return opts
	}
	if v, ok := seedTrust.Load(dir); ok {
		tr := v.(seededTrust)
		opts.SSERecoveryEvidenceIdentity, opts.SSERecoveryEvidencePublicKey = &tr.identity, tr.pub
	}
	return opts
}

func reconcileT(dir string, hours float64) (*ReconciliationReport, error) {
	return ReconcileWithOptions(dir, withSeedTrust(dir, ReconcileOptions{RequiredHours: hours}))
}

func reconcileOptsT(dir string, opts ReconcileOptions) (*ReconciliationReport, error) {
	return ReconcileWithOptions(dir, withSeedTrust(dir, opts))
}

func auditT(dir string, hours float64) (*AuditVerdict, error) {
	return AuditCampaignWithOptions(dir, withSeedTrust(dir, ReconcileOptions{RequiredHours: hours}))
}

func auditOptsT(dir string, opts ReconcileOptions) (*AuditVerdict, error) {
	return AuditCampaignWithOptions(dir, withSeedTrust(dir, opts))
}
