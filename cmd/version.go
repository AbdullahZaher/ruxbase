package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/spf13/cobra"
)

// VersionInfo reports build runtime version alongside centralized upstream-aligned manifest metadata.
type VersionInfo struct {
	Version                         string `json:"version"`
	MCPVersion                      string `json:"mcpVersion"`
	VersionPolicy                   string `json:"versionPolicy"`
	RuxbaseBaseVersion              string `json:"ruxbaseBaseVersion"`
	RuxbaseMaintenanceRevision      int    `json:"ruxbaseMaintenanceRevision"`
	RuxbaseDisplayVersion           string `json:"ruxbaseDisplayVersion"`
	PublishedRuxbaseVersion         string `json:"publishedRuxbaseVersion"`
	PublishedUpstreamBaseline       string `json:"publishedUpstreamBaseline"`
	UpstreamIntegratedVersion       string `json:"upstreamIntegratedVersion"`
	UpstreamIntegratedCommit        string `json:"upstreamIntegratedCommit"`
	UpstreamIntegratedTree          string `json:"upstreamIntegratedTree"`
	LastReviewedUpstreamVersion     string `json:"lastReviewedUpstreamVersion"`
	LastCertifiedUpstreamVersion    string `json:"lastCertifiedUpstreamVersion"`
	LastMergedUpstreamVersion       string `json:"lastMergedUpstreamVersion"`
	LatestDiscoveredUpstreamVersion string `json:"latestDiscoveredUpstreamVersion"`
	ReleaseQualificationStatus      string `json:"releaseQualificationStatus"`
}

// SyncDefaultMCPVersion initializes apis.MCPVersion from the centralized build/runtime
// version when MCPVersion was not explicitly set via -ldflags.
func SyncDefaultMCPVersion(v string) {
	if v == "" || v == "(untracked)" {
		return
	}
	if apis.MCPVersion == "" || apis.MCPVersion == "dev" {
		apis.MCPVersion = v
	}
}

// NewVersionCommand returns an offline CLI command inspecting runtime version and upstream alignment metadata.
func NewVersionCommand(getInfo func() VersionInfo) *cobra.Command {
	var jsonOutput bool

	command := &cobra.Command{
		Use:          "version",
		Short:        "Print Ruxbase build version and upstream alignment metadata",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			info := VersionInfo{}
			if getInfo != nil {
				info = getInfo()
			}
			if jsonOutput {
				raw, err := json.MarshalIndent(info, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(command.OutOrStdout(), string(raw))
				return err
			}

			_, err := fmt.Fprintf(
				command.OutOrStdout(),
				"ruxbase %s (base=%s, rev=%d, upstream=%s, published=%s, status=%s)\n",
				info.Version,
				info.RuxbaseBaseVersion,
				info.RuxbaseMaintenanceRevision,
				info.UpstreamIntegratedVersion,
				info.PublishedRuxbaseVersion,
				info.ReleaseQualificationStatus,
			)
			return err
		},
	}

	command.Flags().BoolVar(&jsonOutput, "json", false, "output structured version metadata as JSON")

	return command
}
