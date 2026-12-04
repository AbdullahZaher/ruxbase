package migrations

import (
	"context"
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/realtimedurability"
)

// The legacy replay table is not a transactional capture journal. Preserve
// stored rows across PostgreSQL crashes and persist observed replay gaps and
// delete receipts. SET LOGGED requires an exclusive lock and a table rewrite.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		return realtimedurability.Install(context.Background(), txApp.DB())
	}, func(txApp core.App) error {
		// Do not silently discard committed receipts or downgrade durability.
		// A rollback requires a reviewed migration and data preservation plan.
		return errors.New("realtime durability migration requires an explicit reviewed rollback")
	})
}
