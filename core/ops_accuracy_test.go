package core_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestOpsPoolWaitAlertClearsAfterRecovery(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	db := app.ConcurrentDB().(*dbx.DB).DB()
	hasPoolAlert := func() bool {
		snap, err := core.CollectOpsMetrics(context.Background(), app)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(core.EvaluateOpsAlerts(snap), func(a core.OpsAlert) bool { return a.Code == "db_pool_wait" })
	}

	hasPoolAlert() // first sample

	// hold the only connection so that a query has to wait for more than 1s
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- db.PingContext(context.Background()) }()
	time.Sleep(1200 * time.Millisecond)
	conn.Close()
	if err := <-waited; err != nil {
		t.Fatal(err)
	}

	if !hasPoolAlert() {
		t.Fatal("expected a pool wait alert after the waits")
	}
	if hasPoolAlert() {
		t.Fatal("the alert must clear when there are no new waits")
	}
}

func TestOpsCapacityBudgetUsesTheRunningNodes(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	var serverMax int
	if err := app.DB().NewQuery("SELECT current_setting('max_connections')::int").Row(&serverMax); err != nil {
		t.Fatal(err)
	}

	budget := func(mainPool int) *core.CapacityBudgetReport {
		app.ConcurrentDB().(*dbx.DB).DB().SetMaxOpenConns(mainPool)
		report, err := core.EvaluateCapacityBudget(context.Background(), app)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	// half of the server limit fits on one node but not on three
	half := budget(serverMax / 2)
	if !half.WithinServerBudget {
		t.Fatalf("a single node within the server limit must be within budget: %+v", half)
	}

	// main + aux + listen + the 4 reserved delete check connections
	if expected := serverMax/2 + half.AuxPoolMax + 1 + 4; half.TotalPerNodeMax != expected {
		t.Fatalf("expected %d connections per node, got %d", expected, half.TotalPerNodeMax)
	}

	// no room left for the reserved superuser connections
	full := budget(serverMax - half.AuxPoolMax - 5)
	if full.WithinServerBudget {
		t.Fatalf("the reserved superuser connections must be counted: %+v", full)
	}
}
