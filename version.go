package ruxbase

import (
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/cmd"
	internalversion "github.com/AbdullahZaher/ruxbase/internal/version"
	"github.com/AbdullahZaher/ruxbase/upstream"
)

func init() {
	if m, err := ManifestVersion(); err == nil {
		if Version == "" || Version == "(untracked)" {
			Version = m.DefaultCandidateVersion()
		}
	}
}

// ManifestVersion returns the centralized upstream-aligned version manifest
// embedded from upstream/pocketbase.json.
func ManifestVersion() (internalversion.Manifest, error) {
	return upstream.Manifest()
}

// CurrentVersionInfo returns the combined runtime build version and upstream
// alignment metadata for diagnostics and the CLI version command.
func CurrentVersionInfo() cmd.VersionInfo {
	m, _ := ManifestVersion()
	return cmd.VersionInfo{
		Version:                         Version,
		MCPVersion:                      apis.MCPVersion,
		VersionPolicy:                   m.VersionPolicy,
		RuxbaseBaseVersion:              m.RuxbaseBaseVersion,
		RuxbaseMaintenanceRevision:      m.RuxbaseMaintenanceRevision,
		RuxbaseDisplayVersion:           m.RuxbaseDisplayVersion,
		PublishedRuxbaseVersion:         m.PublishedRuxbaseVersion,
		PublishedUpstreamBaseline:       m.PublishedUpstreamBaseline,
		UpstreamIntegratedVersion:       m.IntegratedVersion,
		UpstreamIntegratedCommit:        m.IntegratedCommit,
		UpstreamIntegratedTree:          m.IntegratedTree,
		LastReviewedUpstreamVersion:     m.LastReviewedUpstreamVersion,
		LastCertifiedUpstreamVersion:    m.LastCertifiedUpstreamVersion,
		LastMergedUpstreamVersion:       m.LastMergedUpstreamVersion,
		LatestDiscoveredUpstreamVersion: m.LatestDiscoveredUpstreamVersion,
		ReleaseQualificationStatus:      m.ReleaseQualificationStatus,
	}
}
