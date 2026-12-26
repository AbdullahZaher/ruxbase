package core_test

import (
	"context"
	"slices"
	"strings"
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

func TestOpsAlertsAndPrometheusDoNotTreatMissingAsHealthy(t *testing.T) {
	snap := &core.OpsMetricsSnapshot{Unavailable: []string{"databaseSize", "activeBackends", "jobs", "outbox", "retainedWAL"}}

	alerts := core.EvaluateOpsAlerts(snap)
	if len(alerts) != 1 || alerts[0].Code != "metrics_unavailable" || !strings.Contains(alerts[0].Message, "jobs") {
		t.Fatalf("expected one metrics_unavailable alert, got %+v", alerts)
	}

	text := core.FormatPrometheusMetrics(snap)
	for _, series := range []string{
		"ruxbase_db_size_bytes", "ruxbase_db_active_backends", "ruxbase_jobs_pending", "ruxbase_jobs_failed",
		"ruxbase_jobs_dead", "ruxbase_outbox_pending", "ruxbase_outbox_failed", "ruxbase_cluster_retained_wal_bytes",
		"ruxbase_runtime_rss_bytes", "ruxbase_runtime_open_fds",
	} {
		if strings.Contains(text, series) {
			t.Errorf("unknown value exported as %s", series)
		}
	}

	healthy := core.FormatPrometheusMetrics(&core.OpsMetricsSnapshot{})
	if !strings.Contains(healthy, "ruxbase_jobs_dead 0") {
		t.Error("a real zero must still be exported")
	}
}

func TestStudioOverviewReportsFailedCounts(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	if _, err := app.DB().NewQuery("DROP TABLE _storage_objects, _storage_buckets CASCADE").Execute(); err != nil {
		t.Fatal(err)
	}

	overview, err := core.GetStudioOverview(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(overview.Metrics.Unavailable, "buckets") {
		t.Fatalf("buckets must be unavailable, got %v", overview.Metrics.Unavailable)
	}
	if overview.ReleaseBlockers.Passed {
		t.Fatal("an unreadable storage table must not pass the blocker check")
	}
	if !slices.ContainsFunc(overview.Alerts, func(a core.OpsAlert) bool { return a.Code == "metrics_unavailable" }) {
		t.Fatalf("expected a metrics_unavailable alert, got %+v", overview.Alerts)
	}
}

func TestCapacityBudgetDoesNotAssumeTheServerLimit(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if report, err := core.EvaluateCapacityBudget(cancelled, app); err == nil {
		t.Fatalf("expected an error instead of an assumed limit, got %+v", report)
	}
}
