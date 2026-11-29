package version

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Manifest represents the centralized upstream-aligned version authority in upstream/pocketbase.json.
type Manifest struct {
	SchemaVersion                   int     `json:"schema_version"`
	Project                         string  `json:"project"`
	VersionPolicy                   string  `json:"version_policy"`
	RuxbaseBaseVersion              string  `json:"ruxbase_base_version"`
	RuxbaseMaintenanceRevision      int     `json:"ruxbase_maintenance_revision"`
	RuxbaseDisplayVersion           string  `json:"ruxbase_display_version"`
	PublishedRuxbaseVersion         string  `json:"published_ruxbase_version"`
	PublishedUpstreamBaseline       string  `json:"published_upstream_baseline"`
	IntegratedVersion               string  `json:"integrated_version"`
	IntegratedCommit                string  `json:"integrated_commit"`
	IntegratedTree                  string  `json:"integrated_tree"`
	AncestryBaselineVersion         string  `json:"ancestry_baseline_version"`
	AncestryBaselineCommit          string  `json:"ancestry_baseline_commit"`
	LatestDiscoveredUpstreamVersion string  `json:"latest_discovered_upstream_version"`
	UpstreamUnderEvaluation         *string `json:"upstream_under_evaluation"`
	IntegrationStatus               string  `json:"integration_status"`
	InProgressTarget                *string `json:"in_progress_target"`
	CurrentSynchronizationTarget    *string `json:"current_synchronization_target"`
	LastReviewedUpstreamVersion     string  `json:"last_reviewed_upstream_version"`
	LastCertifiedUpstreamVersion    string  `json:"last_certified_upstream_version"`
	LastMergedUpstreamVersion       string  `json:"last_merged_upstream_version"`
	ReleaseQualificationStatus      string  `json:"release_qualification_status"`
}

// ParseManifest decodes and validates required version alignment fields from upstream/pocketbase.json.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse version manifest: %w", err)
	}
	if strings.TrimSpace(m.VersionPolicy) == "" {
		return Manifest{}, fmt.Errorf("version manifest missing version_policy")
	}
	if strings.TrimSpace(m.RuxbaseBaseVersion) == "" || strings.TrimSpace(m.RuxbaseDisplayVersion) == "" {
		return Manifest{}, fmt.Errorf("version manifest missing ruxbase_base_version or ruxbase_display_version")
	}
	if strings.TrimSpace(m.IntegratedVersion) == "" {
		return Manifest{}, fmt.Errorf("version manifest missing integrated_version")
	}
	if m.RuxbaseMaintenanceRevision < 0 {
		return Manifest{}, fmt.Errorf("version manifest invalid negative maintenance revision %d", m.RuxbaseMaintenanceRevision)
	}
	return m, nil
}

// DefaultCandidateVersion returns the build version used when not overridden via -ldflags.
// A release-prepared tree builds the exact artifact identity for verification.
// Publication is a separate decision; other development builds use "-dev".
func (m Manifest) DefaultCandidateVersion() string {
	display := strings.TrimSpace(m.RuxbaseDisplayVersion)
	if display == "" {
		return "(untracked)"
	}
	if m.ReleaseQualificationStatus == "qualified_for_release" ||
		(m.ReleaseQualificationStatus == "published" && m.PublishedRuxbaseVersion == display) {
		return display
	}
	if strings.HasSuffix(display, "-dev") {
		return display
	}
	return display + "-dev"
}

type parsedVersion struct {
	nums     []int
	maintRev int
	hasPre   bool
	preParts []string
}

// Compare compares two version strings (with or without leading "v") using upstream-aligned tuple precedence:
// prereleases < base release < -r1 < -r2 < ... < next patch/minor/major.
// Returns 1 when b is newer, -1 when a is newer, and 0 when equal.
func Compare(a, b string) int {
	pa := parse(a)
	pb := parse(b)

	limit := max(len(pa.nums), len(pb.nums))
	for i := 0; i < limit; i++ {
		var x, y int
		if i < len(pa.nums) {
			x = pa.nums[i]
		}
		if i < len(pb.nums) {
			y = pb.nums[i]
		}
		if x < y {
			return 1
		}
		if x > y {
			return -1
		}
	}

	if pa.maintRev < pb.maintRev {
		return 1
	}
	if pa.maintRev > pb.maintRev {
		return -1
	}

	// Within the same maintenance tier (0 for base/upstream prerelease, N for -rN),
	// a prerelease (hasPre == true) ranks before its corresponding non-prerelease release.
	if pa.hasPre != pb.hasPre {
		if pa.hasPre {
			return 1
		}
		return -1
	}

	if !pa.hasPre {
		return 0
	}

	return comparePreParts(pa.preParts, pb.preParts)
}

func parse(raw string) parsedVersion {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	corePart := s
	suffix := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		corePart = s[:idx]
		suffix = s[idx+1:]
	}

	rawNums := strings.Split(corePart, ".")
	nums := make([]int, len(rawNums))
	for i, part := range rawNums {
		n, _ := strconv.Atoi(part)
		nums[i] = n
	}

	maintRev, pre := parseSuffix(suffix)
	var preParts []string
	if pre != "" {
		preParts = strings.Split(pre, ".")
	}

	return parsedVersion{
		nums:     nums,
		maintRev: maintRev,
		hasPre:   pre != "",
		preParts: preParts,
	}
}

func parseSuffix(suffix string) (int, string) {
	if suffix == "" {
		return 0, ""
	}

	first, rest, hasDash := strings.Cut(suffix, "-")
	if len(first) > 1 && (first[0] == 'r' || first[0] == 'R') {
		if rev, err := strconv.Atoi(first[1:]); err == nil && rev >= 1 && isAllDigits(first[1:]) {
			if !hasDash {
				return rev, ""
			}
			return rev, rest
		}
	}

	return 0, suffix
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func comparePreParts(a, b []string) int {
	limit := max(len(a), len(b))
	for i := 0; i < limit; i++ {
		if i >= len(a) {
			return 1
		}
		if i >= len(b) {
			return -1
		}
		pa, pb := a[i], b[i]
		if pa == pb {
			continue
		}
		na, erra := strconv.Atoi(pa)
		nb, errb := strconv.Atoi(pb)
		aNum := erra == nil && isAllDigits(pa)
		bNum := errb == nil && isAllDigits(pb)

		switch {
		case aNum && bNum:
			if na < nb {
				return 1
			}
			return -1
		case aNum != bNum:
			// Per SemVer 2.0.0 section 11.4.3, numeric identifiers have lower precedence than non-numeric.
			if aNum {
				return 1
			}
			return -1
		default:
			if pa < pb {
				return 1
			}
			return -1
		}
	}
	return 0
}
