package apis_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// A public create (empty CreateRule, no ManageRule) with a record that cannot be
// exported must fail before the request hooks, with the generic error body, as at 57ebb31d.
func TestRecordCrudCreateExportErrorBeforeRequestHooks(t *testing.T) {
	t.Parallel()

	allowPublicCreate := func(t testing.TB, app *tests.TestApp) {
		users, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			t.Fatal(err)
		}
		publicRule := ""
		users.CreateRule = &publicRule
		users.ManageRule = nil
		if err := app.Save(users); err != nil {
			t.Fatal(err)
		}
		app.Settings().Batch.Enabled = true
		app.Settings().Batch.MaxRequests = 10
	}

	// bcrypt rejects passwords over 72 bytes
	longPassword := strings.Repeat("a", 100)
	record := `{"email":"export-error@example.com","password":"` + longPassword + `","passwordConfirm":"` + longPassword + `"}`

	scenarios := []tests.ApiScenario{
		{
			Name:            "single create",
			Method:          http.MethodPost,
			URL:             "/api/collections/users/records",
			Body:            strings.NewReader(record),
			BeforeTestFunc:  func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) { allowPublicCreate(t, app) },
			ExpectedStatus:  400,
			ExpectedContent: []string{`{"data":{},"message":"Failed to create record.","status":400}`},
			ExpectedEvents:  map[string]int{"*": 0},
		},
		{
			Name:           "batch create",
			Method:         http.MethodPost,
			URL:            "/api/batch",
			Body:           strings.NewReader(`{"requests":[{"method":"POST","url":"/api/collections/users/records","body":` + record + `}]}`),
			BeforeTestFunc: func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) { allowPublicCreate(t, app) },
			ExpectedStatus: 400,
			ExpectedContent: []string{
				`"response":{"data":{},"message":"Failed to create record.","status":400}`,
			},
			NotExpectedContent: []string{`validation_invalid_value`},
			ExpectedEvents:     map[string]int{"*": 0, "OnBatchRequest": 1},
		},
	}

	for _, scenario := range scenarios {
		scenario.Test(t)
	}
}
