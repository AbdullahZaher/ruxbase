//go:build unix

package ruxbase_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase"
	"github.com/AbdullahZaher/ruxbase/cmd"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

const restoreHelperEnv = "RUXBASE_TEST_RESTORE_HELPER"

// TestRestoreHelperProcess is the "ruxbase restore" process of [TestRestoreCommandInterrupted].
func TestRestoreHelperProcess(t *testing.T) {
	dir := os.Getenv(restoreHelperEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	os.Args = []string{"ruxbase", "restore", filepath.Join(dir, "backup.zip"), "--yes"}
	app := ruxbase.NewWithConfig(ruxbase.Config{
		DefaultDataDir:  filepath.Join(dir, "data"),
		DatabaseURL:     os.Getenv("RUXBASE_TEST_RESTORE_DB"),
		HideStartBanner: true,
	})
	app.RootCmd.AddCommand(cmd.NewRestoreCommand(app))
	app.RootCmd.SetArgs(os.Args[1:])
	if err := app.Execute(); err != nil {
		fmt.Println(err) // like the main package of an app
		os.Exit(3)
	}
	os.Exit(0)
}

// writeBlockingRestore creates a fake pg_restore that never finishes the restore.
func writeBlockingRestore(t *testing.T, dir string) (tool, pidFile string) {
	t.Helper()
	tool, pidFile = filepath.Join(dir, "pg_restore"), filepath.Join(dir, "pid")
	script := "#!/bin/sh\nif [ \"$1\" = --list ]; then : > \"$3\"; exit 0; fi\n" +
		"echo $$ > '" + pidFile + ".tmp'; mv '" + pidFile + ".tmp' '" + pidFile + "'\nexec sleep 60\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return tool, pidFile
}

func writeFakeBackup(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create("data.dump")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("dump")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreCommandInterrupted(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			db, err := tests.NewTestDatabase()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })

			dir := t.TempDir()
			writeFakeBackup(t, filepath.Join(dir, "backup.zip"))
			tool, pidFile := writeBlockingRestore(t, dir)

			var output bytes.Buffer
			process := exec.Command(os.Args[0], "-test.run=^TestRestoreHelperProcess$")
			process.Env = append(os.Environ(),
				restoreHelperEnv+"="+dir,
				"RUXBASE_TEST_RESTORE_DB="+db.URL,
				core.PgRestoreEnv+"="+tool,
			)
			process.Stdout, process.Stderr = &output, &output
			if err := process.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = process.Process.Kill() })

			childPid := waitForPid(t, pidFile, &output)
			t.Cleanup(func() { _ = syscall.Kill(childPid, syscall.SIGKILL) })

			// only the parent is signalled
			if err := process.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- process.Wait() }()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the restore didn't stop")
			}

			if code := process.ProcessState.ExitCode(); code != 3 {
				t.Errorf("expected a failure exit, got %d:\n%s", code, output.String())
			}
			if !strings.Contains(output.String(), "restore interrupted") {
				t.Errorf("missing message:\n%s", output.String())
			}
			if syscall.Kill(childPid, 0) == nil {
				t.Error("pg_restore is still running")
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "data", ".ruxbase_restore_*")); len(onlyDirs(left)) > 0 {
				t.Errorf("temporary directories left: %v", left)
			}
		})
	}
}

func onlyDirs(paths []string) []string {
	var dirs []string
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			dirs = append(dirs, p)
		}
	}
	return dirs
}

func waitForPid(t *testing.T, file string, output *bytes.Buffer) int {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(file); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pg_restore was not started:\n%s", output.String())
	return 0
}
