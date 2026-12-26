package apis

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/search"
)

// R-05: a failed re-read is not a denial.
func TestRealtimeSentContentAccessReturnsTheRereadFailure(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{}) // without a database
	items := core.NewBaseCollection("items")
	record := core.NewRecord(items)
	record.Id = "rec000000000001"
	info := &core.RequestInfo{Query: map[string]string{search.FilterQueryParam: "a_via_b.id != ''"}}

	allowed, err := realtimeSentContentAccess(app, record, `{"id":"rec000000000001"}`, info, nil)
	if allowed || err == nil {
		t.Fatalf("expected a denial together with the database error, got %v %v", allowed, err)
	}
}
