package ruxbase

import (
	_ "embed"
	"sync"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/cmd"
	internalversion "github.com/AbdullahZaher/ruxbase/internal/version"
)

//go:embed upstream/pocketbase.json
var embeddedUpstreamManifest []byte

var (
	versionManifestOnce sync.Once
	versionManifestData internalversion.Manifest
	versionManifestErr  error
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
	versionManifestOnce.Do(func() {
		versionManifestData, versionManifestErr = internalversion.ParseManifest(embeddedUpstreamManifest)
	})
	return versionManifestData, versionManifestErr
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
