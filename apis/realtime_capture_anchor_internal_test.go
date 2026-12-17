package apis

import "github.com/AbdullahZaher/ruxbase/core"

// RealtimeCaptureAnchorForTest exposes the post-commit capture lookup to the
// external regression checks and returns the journal id of the captured row.
func RealtimeCaptureAnchorForTest(app core.App, collectionID, op, recordID string) (string, error) {
	stored, err := realtimeCaptureAnchor(app, collectionID, op, recordID)
	return stored.Id, err
}
