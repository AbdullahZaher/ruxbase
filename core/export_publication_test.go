package core

import (
	"testing"
)

// PublishRealtimeTablesForTest runs the publication preparation of the
// replication leader.
func PublishRealtimeTablesForTest(t *testing.T, app *BaseApp) {
	t.Helper()
	if err := app.prepareRealtimePublication(); err != nil {
		t.Fatal(err)
	}
}
