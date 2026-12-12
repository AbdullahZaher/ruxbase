package verifier

import (
	"crypto/ed25519"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/formalfixture"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// seedTrust holds the external trust inputs of seeded formal campaigns (never stored in the evidence dir).
var seedTrust sync.Map // evidence dir -> seededTrust

type seededTrust struct {
	identity state.SSERecoveryEvidenceIdentity
	pub      ed25519.PublicKey
}

// formalizeSeedDir turns a seeded qualifying campaign into a genuinely formal one (see formalfixture).
func formalizeSeedDir(t *testing.T, dir string) {
	t.Helper()
	tr := formalfixture.Formalize(t, dir)
	seedTrust.Store(dir, seededTrust{identity: tr.Identity, pub: tr.Pub})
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
