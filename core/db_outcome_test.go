package core

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// the driver can report a closed connection after the statement was sent
func TestClosedConnectionIsAnUnknownOutcome(t *testing.T) {
	if !isOutcomeUnknownError(fmt.Errorf("insert: %w", pgconn.ErrConnClosed)) {
		t.Fatal("a closed connection doesn't prove that nothing was stored")
	}
}
