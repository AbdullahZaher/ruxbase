package apis_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// Pins the status precedence of a plain JSON update for a missing record, as
// measured on the verified baseline: a malformed body is rejected while the
// request is parsed (400), while an empty or other-tenant body is only
// rejected after the record lookup (404).
func TestRecordCrudUpdateMissingRecordPrecedesMalformedBody(t *testing.T) {
	t.Parallel()

	openUpdate := func(t testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		collection, err := app.FindCollectionByNameOrId("demo3")
		if err != nil {
			t.Fatalf("failed to find demo3 collection: %v", err)
		}
		collection.UpdateRule = types.Pointer("")
		if err := app.Save(collection); err != nil {
			t.Fatalf("failed to open demo3 update rule: %v", err)
		}
	}

	scenarios := []tests.ApiScenario{
		{
			Name:            "missing record with a malformed JSON body is 400",
			Method:          http.MethodPatch,
			URL:             "/api/collections/demo3/records/missing_record_id",
			Body:            strings.NewReader(`{"title":`),
			Headers:         map[string]string{"Content-Type": "application/json"},
			BeforeTestFunc:  openUpdate,
			ExpectedStatus:  400,
			ExpectedContent: []string{`"data":{}`},
			ExpectedEvents:  map[string]int{"*": 0},
		},
		{
			Name:            "missing record with an other-tenant body is 404",
			Method:          http.MethodPatch,
			URL:             "/api/collections/demo3/records/missing_record_id",
			Body:            strings.NewReader(`{"tenant_id":"other"}`),
			Headers:         map[string]string{"Content-Type": "application/json"},
			BeforeTestFunc:  openUpdate,
			ExpectedStatus:  404,
			ExpectedContent: []string{`"data":{}`},
			ExpectedEvents:  map[string]int{"*": 0},
		},
		{
			Name:            "existing record with a malformed JSON body is 400",
			Method:          http.MethodPatch,
			URL:             "/api/collections/demo3/records/mk5fmymtx4wsprk",
			Body:            strings.NewReader(`{"title":`),
			Headers:         map[string]string{"Content-Type": "application/json"},
			BeforeTestFunc:  openUpdate,
			ExpectedStatus:  400,
			ExpectedContent: []string{`"data":{}`},
			ExpectedEvents:  map[string]int{"*": 0},
		},
	}

	for _, scenario := range scenarios {
		scenario.Test(t)
	}
}
