package ruxbase

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/cmd"
	internalversion "github.com/AbdullahZaher/ruxbase/internal/version"
)

func TestManifestVersionMatchesCentralAuthority(t *testing.T) {
	diskBytes, err := os.ReadFile("upstream/pocketbase.json")
	if err != nil {
		t.Fatalf("read upstream/pocketbase.json: %v", err)
	}
	disk, err := internalversion.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("parse upstream/pocketbase.json: %v", err)
	}

	m, err := ManifestVersion()
	if err != nil {
		t.Fatalf("ManifestVersion() error: %v", err)
	}
	if m.RuxbaseDisplayVersion != disk.RuxbaseDisplayVersion || m.IntegratedTree != disk.IntegratedTree {
		t.Fatal("embedded upstream/pocketbase.json diverges from workspace file")
	}
	if m.VersionPolicy != "upstream-aligned-pocketbase" {
		t.Fatalf("VersionPolicy = %q, want upstream-aligned-pocketbase", m.VersionPolicy)
	}
	if m.RuxbaseBaseVersion != m.IntegratedVersion {
		t.Fatalf("RuxbaseBaseVersion (%q) != IntegratedVersion (%q)", m.RuxbaseBaseVersion, m.IntegratedVersion)
	}

	if Version == "(untracked)" || Version == "" {
		t.Fatalf("expected Version to be derived from manifest, got %q", Version)
	}
	expectedDefault := m.DefaultCandidateVersion()
	if Version != expectedDefault {
		t.Fatalf("Version = %q, want %q", Version, expectedDefault)
	}

	_ = NewWithConfig(Config{DefaultDataDir: t.TempDir(), HideStartBanner: true})
	if apis.MCPVersion != Version {
		t.Fatalf("apis.MCPVersion = %q, want %q", apis.MCPVersion, Version)
	}

	var raw bytes.Buffer
	verCmd := cmd.NewVersionCommand(CurrentVersionInfo)
	verCmd.SetOut(&raw)
	verCmd.SetErr(&raw)
	verCmd.SetArgs([]string{"--json"})
	if err := verCmd.Execute(); err != nil {
		t.Fatalf("version --json execute error: %v", err)
	}

	var decoded cmd.VersionInfo
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal version --json: %v", err)
	}
	if decoded.Version != Version || decoded.RuxbaseBaseVersion != m.RuxbaseBaseVersion || decoded.UpstreamIntegratedVersion != m.IntegratedVersion {
		t.Fatalf("unexpected decoded VersionInfo: %+v", decoded)
	}
}
