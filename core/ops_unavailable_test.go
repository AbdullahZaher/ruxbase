package core_test

import (
	"context"
	"slices"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestOpsMetricsReportFailedQueries(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	healthy, err := core.CollectOpsMetrics(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if len(healthy.Unavailable) != 0 {
		t.Fatalf("expected every metric, missing %v", healthy.Unavailable)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	failed, err := core.CollectOpsMetrics(cancelled, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"databaseSize", "activeBackends", "jobs", "outbox"} {
		if !slices.Contains(failed.Unavailable, group) {
			t.Fatalf("%q must be reported as unavailable, got %v", group, failed.Unavailable)
		}
	}
}
