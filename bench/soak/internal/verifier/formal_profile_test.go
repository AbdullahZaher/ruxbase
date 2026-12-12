package verifier

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func rewriteSeed(t *testing.T, dir string, mutCP func(*state.Checkpoint), mutMan func(*state.CandidateManifest)) {
	t.Helper()
	if mutCP != nil {
		var cp state.Checkpoint
		raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
		if err := json.Unmarshal(raw, &cp); err != nil {
			t.Fatal(err)
		}
		mutCP(&cp)
		if err := state.WriteJSON(filepath.Join(dir, "state.json"), cp); err != nil {
			t.Fatal(err)
		}
	}
	if mutMan != nil {
		var m state.CandidateManifest
		raw, _ := os.ReadFile(filepath.Join(dir, "candidate-manifest.json"))
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		mutMan(&m)
		if err := state.WriteJSON(filepath.Join(dir, "candidate-manifest.json"), m); err != nil {
			t.Fatal(err)
		}
	}
}

// Every attack below is a way to obtain a qualifying verdict without the full evidence contract. The
// profile compiled into the verifier must hold against each one; a control run first proves the
// campaign passes when nothing is tampered, so any non-PASS is caused by the attack.
func TestFormalProfileCannotBeDowngraded(t *testing.T) {
	forged := state.BoundProfile{ID: "W11-05-DIAGNOSTIC", SHA256: strings.Repeat("0", 64)}
	attacks := []struct {
		name    string
		mutCP   func(*state.Checkpoint)
		mutMan  func(*state.CandidateManifest)
		trust   func(string, ReconcileOptions) ReconcileOptions
		wantNot string // verdict that must not be returned (always PASS)
	}{
		{name: "profile removed from the manifest", mutMan: func(m *state.CandidateManifest) { m.QualificationProfileID, m.QualificationProfileSHA256 = "", "" }},
		{name: "profile removed from the checkpoint", mutCP: func(c *state.Checkpoint) { c.QualificationProfileID, c.QualificationProfileSHA256 = "", "" }},
		{name: "profile replaced by another identity in both", mutCP: func(c *state.Checkpoint) {
			c.QualificationProfileID, c.QualificationProfileSHA256 = forged.ID, forged.SHA256
		},
			mutMan: func(m *state.CandidateManifest) {
				m.QualificationProfileID, m.QualificationProfileSHA256 = forged.ID, forged.SHA256
			}},
		{name: "profile digest altered", mutMan: func(m *state.CandidateManifest) { m.QualificationProfileSHA256 = strings.Repeat("f", 64) }},
		{name: "campaign relabelled as non-qualifying development", mutCP: func(c *state.Checkpoint) { c.NonQualifyingDevMode = true }},
		{name: "target duration shortened", mutCP: func(c *state.Checkpoint) { c.TargetDurationSec = 600 }},
		{name: "SSE coverage never requested in the checkpoint", mutCP: func(c *state.Checkpoint) { c.ExpectedSSEClients = 0 }},
		{name: "recovery counters rewritten to claim completion", mutCP: func(c *state.Checkpoint) { c.SSEResyncRequests, c.SSEResyncCompleted = 1, 1 }},
		{name: "legacy replay counter inflated", mutCP: func(c *state.Checkpoint) { c.SSEReplayEventsRecv = 500 }},
		{name: "candidate revision replaced", mutMan: func(m *state.CandidateManifest) { m.GitCommitSHA = strings.Repeat("9", 40) }},
		{name: "candidate binary replaced", mutMan: func(m *state.CandidateManifest) {
			m.LinuxBinarySHA256, m.DeployedBinarySHA256 = strings.Repeat("c", 64), strings.Repeat("c", 64)
		}},
		{name: "trust inputs removed", trust: func(string, ReconcileOptions) ReconcileOptions { return ReconcileOptions{RequiredHours: 168} }},
		{name: "unrelated campaign's evidence and key substituted", trust: func(d string, o ReconcileOptions) ReconcileOptions {
			other := seedCampaignDir(t, 168.05, 1.5, 0, true)
			return withSeedTrust(other, o) // valid key/identity, but for a different campaign
		}},
		{name: "diagnostic (schema V1) identity supplied", trust: func(d string, o ReconcileOptions) ReconcileOptions {
			o = withSeedTrust(d, o)
			id := *o.SSERecoveryEvidenceIdentity
			id.SchemaVersion = 0
			o.SSERecoveryEvidenceIdentity = &id
			return o
		}},
	}
	for _, at := range attacks {
		t.Run(at.name, func(t *testing.T) {
			control := seedCampaignDir(t, 168.05, 1.5, 0, true)
			if rep, err := reconcileT(control, 168); err != nil || rep.Verdict != "PASS" {
				t.Fatalf("control must PASS: %v %+v", err, rep)
			}
			dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
			rewriteSeed(t, dir, at.mutCP, at.mutMan)
			opts := withSeedTrust(dir, ReconcileOptions{RequiredHours: 168})
			if at.trust != nil {
				opts = at.trust(dir, ReconcileOptions{RequiredHours: 168})
			}
			rep, err := ReconcileWithOptions(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Verdict == "PASS" {
				t.Fatalf("a formal campaign was qualified despite the attack %q: %+v", at.name, rep)
			}
			if _, _, err := state.WriteSHA256Manifest(dir); err != nil {
				t.Fatal(err)
			}
			av, err := AuditCampaignWithOptions(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if av.Verdict == "W11-05_VERIFIED" {
				t.Fatalf("audit verified the campaign despite the attack %q: %+v", at.name, av.Dimensions)
			}
		})
	}
}

func TestFormalProfileVerdictRequiresEveryDimensionEvaluated(t *testing.T) {
	dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
	rep, err := reconcileT(dir, 168)
	if err != nil || rep.Verdict != "PASS" || rep.FormalProfile == nil {
		t.Fatalf("control: %v %+v", err, rep)
	}
	fp := rep.FormalProfile
	if !fp.Bound || fp.Tampered || len(fp.Required) != 4 || len(fp.Evaluated) != 4 {
		t.Fatalf("profile report must show all four mandatory dimensions evaluated: %+v", fp)
	}
	want := state.FormalRealtimeProfile()
	if fp.ID != want.ID || fp.SHA256 != want.Digest() {
		t.Fatalf("report does not carry the compiled-in profile: %+v", fp)
	}
	if _, _, err := state.WriteSHA256Manifest(dir); err != nil {
		t.Fatal(err)
	}
	av, err := auditT(dir, 168)
	if err != nil || av.Dimensions["qualification_profile"] != "VERIFIED" || av.Dimensions["sse_recovery_evidence"] != "VERIFIED" {
		t.Fatalf("audit must verify the profile and the mandatory evidence dimension: %v %+v", err, av.Dimensions)
	}
}

func TestFormalProfileDigestIsStableAndSensitive(t *testing.T) {
	a := state.FormalRealtimeProfile()
	if a.Digest() != state.FormalRealtimeProfile().Digest() {
		t.Fatal("profile digest is not deterministic")
	}
	b := a
	b.Dimensions = a.Dimensions[:len(a.Dimensions)-1] // dropping a mandatory dimension must change the digest
	if a.Digest() == b.Digest() {
		t.Fatal("weakening the profile did not change its digest")
	}
}

// The CLI flag is irrelevant for a formal campaign: the profile forces the mandatory path, so switching
// the flag off can neither weaken the verdict (see TestMandatorySSERecoveryEvidence...) nor change it.
func TestMandatoryFlagHasNoEffectOnAFormalCampaign(t *testing.T) {
	dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
	var verdicts []string
	for _, flag := range []bool{false, true} {
		rep, err := ReconcileWithOptions(dir, withSeedTrust(dir, ReconcileOptions{RequiredHours: 168, RequireSSERecoveryEvidence: flag}))
		if err != nil || rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleMandatory {
			t.Fatalf("flag=%v: %v role=%q", flag, err, rep.SSERecoveryEvidenceRole)
		}
		verdicts = append(verdicts, rep.Verdict)
	}
	if verdicts[0] != verdicts[1] || verdicts[0] != "PASS" {
		t.Fatalf("the flag changed a formal verdict: %v", verdicts)
	}
}
