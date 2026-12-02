package version

import "testing"

func TestCompare(t *testing.T) {
	scenarios := []struct {
		a        string
		b        string
		expected int
	}{
		{"", "", 0},
		{"0", "", 0},
		{"1", "1.0.0", 0},
		{"1.1", "1.1.0", 0},
		{"1.1", "1.1.1", 1},
		{"1.1", "1.0.1", -1},
		{"1.0", "1.0.1", 1},
		{"1.10", "1.9", -1},
		{"1.2", "1.12", 1},
		{"3.2", "1.6", -1},
		{"0.0.2", "0.0.1", -1},
		{"0.16.2", "0.17.0", 1},
		{"1.15.0", "0.16.1", -1},
		{"1.2.9", "1.2.10", 1},
		{"3.2", "4.0", 1},
		{"3.2.4", "3.2.3", -1},

		// Upstream-aligned -rN maintenance ordering regressions
		{"0.42.3-rc.1", "0.42.3", 1},
		{"0.42.3-dev", "0.42.3", 1},
		{"0.42.3", "0.42.3-r1", 1},
		{"0.42.3-r1", "0.42.3", -1},
		{"0.42.3-r1-dev", "0.42.3-r1", 1},
		{"0.42.3", "0.42.3-r1-dev", 1},
		{"0.42.3-r1", "0.42.3-r2", 1},
		{"0.42.3-r2", "0.42.3-r10", 1},
		{"0.42.3-r10", "0.42.4", 1},
		{"0.42.3-r10", "0.42.4-rc.1", 1},
		{"v0.42.3", "v0.42.3-r1", 1},
		{"0.42.3-rc.2", "0.42.3-rc.10", 1},
		{"0.42.3-alpha.1", "0.42.3-beta.1", 1},
	}

	for _, s := range scenarios {
		t.Run(s.a+"_VS_"+s.b, func(t *testing.T) {
			if got := Compare(s.a, s.b); got != s.expected {
				t.Fatalf("Compare(%q, %q) = %d, want %d", s.a, s.b, got, s.expected)
			}
		})
	}
}

func TestParseManifestAndDefaultCandidateVersion(t *testing.T) {
	raw := []byte(`{
		"schema_version": 2,
		"version_policy": "upstream-aligned-pocketbase",
		"ruxbase_base_version": "v0.42.3",
		"ruxbase_maintenance_revision": 0,
		"ruxbase_display_version": "v0.42.3",
		"published_ruxbase_version": "v1.1.0",
		"integrated_version": "v0.42.3",
		"release_qualification_status": "candidate_pending_human_approval"
	}`)

	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest error: %v", err)
	}
	if got := m.DefaultCandidateVersion(); got != "v0.42.3-dev" {
		t.Fatalf("DefaultCandidateVersion() = %q, want %q", got, "v0.42.3-dev")
	}

	m.ReleaseQualificationStatus = "qualified_for_release"
	m.PublishedRuxbaseVersion = ""
	if got := m.DefaultCandidateVersion(); got != "v0.42.3" {
		t.Fatalf("DefaultCandidateVersion(prepared) = %q, want v0.42.3", got)
	}

	m.ReleaseQualificationStatus = "published"
	m.PublishedRuxbaseVersion = "v0.42.3-r1"
	m.RuxbaseDisplayVersion = "v0.42.3-r1"
	if got := m.DefaultCandidateVersion(); got != "v0.42.3-r1" {
		t.Fatalf("DefaultCandidateVersion(published) = %q, want %q", got, "v0.42.3-r1")
	}
}
