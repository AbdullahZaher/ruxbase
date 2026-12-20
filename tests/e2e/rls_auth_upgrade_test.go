package e2e

import (
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

var updateRLSAuthGolden = flag.Bool("update-rls-auth-golden", false, "rewrite the RLS auth function golden file")

const (
	rlsAuthGolden        = "../golden/rls-auth-functions.sql"
	rlsSnapshotMigration = "1763100000_ruxbase_rls_auth_snapshot.go"
)

// An existing database, installed without the snapshot objects, gets them from
// the system migration and keeps the policies of the join rules.
func TestRLSAuthSnapshotUpgrade(t *testing.T) {
	f := newRLSFixture(t)
	want := expectedRelatedIDs(t, f, f.user1)

	for _, query := range []string{
		"DROP FUNCTION ruxbase_rls.auth_snapshot() CASCADE",
		"DROP FUNCTION ruxbase_rls.auth_checked(jsonb)",
		"DROP TABLE ruxbase_rls.snapshot_key",
		"DELETE FROM _migrations WHERE file = '" + rlsSnapshotMigration + "'",
	} {
		if _, err := f.app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.app.RunSystemMigrations(); err != nil {
		t.Fatal(err)
	}
	// the save that removed the join policies without the migration
	if err := f.app.Save(f.posts); err != nil {
		t.Fatal(err)
	}

	if got := relatedIDsFor(t, f, f.token1); !slices.Equal(got, want) {
		t.Fatalf("Expected %v after the upgrade, got %v", want, got)
	}
}

// The behaviour of the policy functions depends on these bodies, which the
// policy text golden file doesn't include.
func TestRLSAuthFunctionsGolden(t *testing.T) {
	f := newRLSFixture(t)

	var b strings.Builder
	for _, name := range []string{"auth_checked", "auth_snapshot", "rls_" + f.related.Id + "_list"} {
		var body string
		err := f.app.DB().NewQuery(`
			SELECT p.prosrc FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'ruxbase_rls' AND p.proname = {:name}
		`).Bind(dbx.Params{"name": name}).Row(&body)
		if err != nil {
			t.Fatal(err)
		}
		label := strings.Replace(name, f.related.Id, "related", 1)
		b.WriteString("-- " + label + "\n" + strings.ReplaceAll(body, f.related.Id, "related") + "\n")
	}

	if *updateRLSAuthGolden {
		if err := os.WriteFile(rlsAuthGolden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	expected, err := os.ReadFile(rlsAuthGolden)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(expected) {
		t.Fatalf("The RLS auth function bodies changed; review them and rerun with -update-rls-auth-golden.\n%s", b.String())
	}
}
