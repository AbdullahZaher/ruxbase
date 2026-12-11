package syncjournal

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSyncVisibilityReconciliation(t *testing.T) {
	_, scope, _, _ := cursorFixture(t)
	ids := []string{"moved", "kept", "deleted"}
	prior, err := NewVisibility(scope, "100:103:100,102", ids)
	if err != nil {
		t.Fatal(err)
	}
	ids[0] = "foreign"
	prior.IDs()[0] = "foreign"
	current, err := NewVisibility(scope, "103:108:104", []string{"new", "kept"})
	if err != nil {
		t.Fatal(err)
	}
	delta, err := ReconcileVisibility(prior, current)
	if err != nil || !slices.Equal(delta.Visible, []string{"kept", "new"}) ||
		!slices.Equal(delta.Removed, []string{"deleted", "moved"}) {
		t.Fatalf("incorrect visibility delta: %+v %v", delta, err)
	}
	for _, altered := range []CursorScope{
		{Generation: "other-generation", Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: "other-user", Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: "other-tenant", Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: "other-collection", PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: "other-policy"},
	} {
		other, err := NewVisibility(altered, current.Snapshot(), []string{"foreign"})
		if err != nil {
			t.Fatal(err)
		}
		delta, err := ReconcileVisibility(prior, other)
		if !errors.Is(err, ErrVisibilityReset) || len(delta.Visible) != 0 || len(delta.Removed) != 0 {
			t.Fatal("scope mismatch disclosed identifiers")
		}
	}
	if _, err := ReconcileVisibility(current, prior); !errors.Is(err, ErrVisibilityReset) {
		t.Fatal("backward snapshot accepted")
	}
	for _, invalid := range [][]string{{""}, {"duplicate", "duplicate"}, {strings.Repeat("a", 257)}, make([]string, MaxBaselineIDs+1)} {
		if _, err := NewVisibility(scope, prior.Snapshot(), invalid); !errors.Is(err, ErrBaselineLimit) {
			t.Fatal("invalid manifest accepted")
		}
	}
}
