package e2e

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// A backup taken before the snapshot objects existed must restore over a
// database that has them (the dump doesn't know them, so it can't drop them).
func TestRLSRestoreBackupTakenBeforeSnapshotObjects(t *testing.T) {
	f := newRLSFixture(t)
	want := expectedRelatedIDs(t, f, f.user1)

	exec := func(query string) {
		if _, err := f.app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	// shape the database as before the upgrade and back it up
	exec("DROP FUNCTION ruxbase_rls.auth_snapshot() CASCADE")
	exec("DROP FUNCTION ruxbase_rls.auth_checked(jsonb)")
	exec("DROP TABLE ruxbase_rls.snapshot_key")
	exec("DELETE FROM _migrations WHERE file = '" + rlsSnapshotMigration + "'")
	if err := f.app.CreateBackup("before_upgrade.zip"); err != nil {
		t.Fatal(err)
	}

	if err := f.app.RunSystemMigrations(); err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(f.app.DataDir(), core.LocalBackupsDirName, "before_upgrade.zip")
	err := core.RestoreBackupArchive(context.Background(), backup, f.app.DatabaseURL(), f.app.LogsDatabaseURL(), f.app.DataDir())
	if err != nil {
		t.Fatal(err)
	}

	// the next start upgrades the restored database again
	if err := f.app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := f.app.RunSystemMigrations(); err != nil {
		t.Fatal(err)
	}

	if got := relatedIDsFor(t, f, f.token1); !slices.Equal(got, want) {
		t.Fatalf("Expected %v after the restore, got %v", want, got)
	}
}
