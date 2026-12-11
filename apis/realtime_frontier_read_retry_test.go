package apis

import (
	"errors"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRealtimeReadRetryBudgetSurvivesSuccessfulReadPhase(t *testing.T) {
	started := time.Now().Add(-realtimeFrontierReadRetry - time.Second)
	f := &realtimeFrontier{app: core.NewBaseApp(core.BaseAppConfig{}), readFailSince: started}
	// Collection metadata may be readable even while all record queries fail.
	// A successful intermediate phase cannot erase the expired batch budget.
	if f.holdUnreadable(nil) || !f.readFailSince.Equal(started) {
		t.Fatal("successful intermediate read reset the batch retry budget")
	}
	if f.holdUnreadable(errors.New("record read unavailable")) {
		t.Fatal("expired batch must take the existing replay-gap path")
	}
	if !f.readFailSince.Equal(started) {
		t.Fatal("expired retry budget moved")
	}
}
