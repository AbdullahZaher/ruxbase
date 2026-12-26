package apis

// ruxbase: auth flows must not mark as verified an email that they didn't prove

import (
	"errors"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

var errEmailChanged = errors.New("the record email changed during the request")

// lockProvenEmail locks the stored record until the end of the txApp
// transaction and fails if its email is none of the expected ones.
func lockProvenEmail(txApp core.App, record *core.Record, expected ...string) error {
	stored, err := txApp.FindRecordById(record.Collection(), record.Id, func(q *dbx.SelectQuery) error {
		q.PostFragment("FOR NO KEY UPDATE")
		return nil
	})
	if err != nil {
		return err
	}

	if !slices.Contains(expected, stored.Email()) {
		return errEmailChanged
	}

	return nil
}
