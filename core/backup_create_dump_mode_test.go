package core_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The plaintext dump (with the RLS signing key) sits in the temp directory for
// the whole backup, so neither the directory nor the dump file may be readable
// by other users.
//
// note: don't run in parallel because it sets the pg_dump env variable
func TestCreateBackupTempDumpIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file permissions are not available")
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	// an existing permissive temp directory (eg. created by an older build)
	tempDir := filepath.Join(app.DataDir(), core.LocalTempDirName)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tempDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// a fake pg_dump that appends to the --file target (aka. keeps the mode of
	// an existing file) and records the modes while the dump is on disk
	record := filepath.Join(t.TempDir(), "modes")
	script := filepath.Join(t.TempDir(), "pg_dump")
	err = os.WriteFile(script, []byte(`#!/bin/sh
umask 022
out=
while [ $# -gt 0 ]; do
  [ "$1" = "--file" ] && out=$2
  shift
done
printf dump >> "$out"
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
echo "$(mode "$(dirname "$out")") $(mode "$out")" >> "$RECORD_MODES"
`), 0o700)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(core.PgDumpEnv, script)
	t.Setenv("RECORD_MODES", record)

	if err := app.CreateBackup("dump_mode.zip"); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("Expected at least one recorded dump")
	}
	for _, line := range lines {
		if line != "700 600" {
			t.Fatalf("Expected temp dir and dump file modes %q, got %q", "700 600", line)
		}
	}
}
