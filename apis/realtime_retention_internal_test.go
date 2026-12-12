package apis

import "github.com/AbdullahZaher/ruxbase/core"

// The external regression checks both binding and delivery on the real path.
func RealtimePruneBaselineForTest(app core.App, topics []string) error {
	_, err := realtimePruneBaseline(app, topics)
	return err
}
