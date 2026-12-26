package apis

// ruxbase: auth flows must not mark as verified an email that they didn't prove

import (
	"errors"
	"slices"

	"github.com/AbdullahZaher/ruxbase/core"
)

var errEmailChanged = errors.New("the record email changed during the request")

// requireEmail makes the next update of record fail if the stored email is
// none of the expected ones.
func requireEmail(record *core.Record, expected ...string) {
	core.SetRecordWriteGuard(record, func(row *core.Record, _ *core.Record) error {
		if !slices.Contains(expected, row.Email()) {
			return errEmailChanged
		}
		return nil
	})
}
