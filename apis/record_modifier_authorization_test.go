package apis_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the update rule, manage rule and tenant relation check apply to the
// values that a modifier update actually writes

var ruleVariants = []concVariant{
	{name: "rest"},
	{name: "batch", batch: true},
	{name: "tenant", tenant: true},
	{name: "strict", strict: true},
}

// expectRejected checks the response of an update that the rule doesn't allow.
func (env *concEnv) expectRejected(res *httptest.ResponseRecorder) {
	env.t.Helper()
	if env.variant.batch {
		env.expectStatus(res, http.StatusBadRequest)
		return
	}
	env.expectStatus(res, http.StatusNotFound)
}

func newRuleEnv(t *testing.T, variant concVariant, rule string) *concEnv {
	t.Helper()
	env := newConcEnv(t, variant)
	env.col.Fields.Add(&core.SelectField{Name: "role", MaxSelect: 1, Values: []string{"guest", "user", "admin"}})
	if variant.tenant || variant.strict {
		rule = "@request.auth.id != '' && " + rule
	}
	env.col.UpdateRule = types.Pointer(rule)
	env.save(env.col)
	return env
}

func TestRecordModifierUpdateRuleChecksWrittenValue(t *testing.T) {
	cases := []struct{ name, start, gated, during string }{
		{"prepend", "user", `{"+role":"admin"}`, `{"role":""}`},
		{"append", "guest", `{"role+":["admin","user"]}`, `{"role":"user"}`},
	}

	for _, variant := range ruleVariants {
		for _, c := range cases {
			t.Run(variant.name+"/"+c.name, func(t *testing.T) {
				env := newRuleEnv(t, variant, "@request.body.role != 'admin'")
				r := env.seed(map[string]any{"role": c.start})

				res := env.interleave(
					func() *httptest.ResponseRecorder { return env.patch(r, c.gated, true) },
					func() { env.expectStatus(env.patch(r, c.during, false), http.StatusOK) },
				)

				if role := env.find(r).GetString("role"); role == "admin" {
					t.Fatalf("stored a value that the rule doesn't allow (status %d)", res.Code)
				}
				env.expectRejected(res)
			})
		}
	}
}

func TestRecordModifierUpdateRuleLimitsNumber(t *testing.T) {
	for _, variant := range ruleVariants {
		t.Run(variant.name, func(t *testing.T) {
			env := newRuleEnv(t, variant, "@request.body.n <= 10")
			r := env.seed(map[string]any{"n": 5})

			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":5}`, true) },
				func() { env.expectStatus(env.patch(r, `{"n+":5}`, false), http.StatusOK) },
			)

			env.expectRejected(res)
			if n := env.find(r).GetInt("n"); n != 10 {
				t.Fatalf("expected 10, got %d", n)
			}
		})
	}
}

// the rule reads the existing record, which is the locked one
func TestRecordModifierUpdateRuleReadsStoredRecord(t *testing.T) {
	env := newRuleEnv(t, concVariant{name: "rest"}, "role != 'admin'")
	r := env.seed(map[string]any{"role": "user", "n": 1})

	res := env.interleave(
		func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1}`, true) },
		func() {
			stored := env.find(r)
			stored.Set("role", "admin")
			env.save(stored)
		},
	)

	env.expectRejected(res)
	if n := env.find(r).GetInt("n"); n != 1 {
		t.Fatalf("expected 1, got %d", n)
	}
}

func TestRecordModifierAllowedConcurrentUpdatesAllSucceed(t *testing.T) {
	for _, variant := range ruleVariants {
		t.Run(variant.name, func(t *testing.T) {
			env := newRuleEnv(t, variant, "@request.body.n <= 10")
			r := env.seed(nil)

			requests := make([]func() *httptest.ResponseRecorder, 10)
			for i := range requests {
				requests[i] = func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1}`, true) }
			}
			for _, res := range env.parallel(requests...) {
				env.expectStatus(res, http.StatusOK)
			}

			if n := env.find(r).GetInt("n"); n != 10 {
				t.Fatalf("expected 10, got %d", n)
			}
		})
	}
}

func TestRecordModifierSuperuserSkipsUpdateRule(t *testing.T) {
	env := newRuleEnv(t, concVariant{name: "rest"}, "@request.body.n <= 10")
	admin, err := env.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	token, err := admin.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env.headers["Authorization"] = token
	r := env.seed(map[string]any{"n": 5})

	res := env.interleave(
		func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":5}`, true) },
		func() { env.expectStatus(env.patch(r, `{"n+":5}`, false), http.StatusOK) },
	)

	env.expectStatus(res, http.StatusOK)
	if n := env.find(r).GetInt("n"); n != 15 {
		t.Fatalf("expected 15, got %d", n)
	}
}

func TestRecordModifierRelationStaysInTenant(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "tenant", tenant: true})
	other, err := env.app.CreateTenant("Other", "other-tenant")
	if err != nil {
		t.Fatal(err)
	}
	env.col.Fields.Add(&core.RelationField{Name: "peer", MaxSelect: 1, CollectionId: env.col.Id})
	env.save(env.col)
	own := env.seed(map[string]any{"title": "own"})
	foreign := core.NewRecord(env.col)
	foreign.Set("title", "foreign")
	foreign.Set(core.TenantIdField, other.Id)
	env.save(foreign)
	r := env.seed(map[string]any{"peer": own.Id})

	res := env.interleave(
		func() *httptest.ResponseRecorder { return env.patch(r, `{"+peer":"`+foreign.Id+`"}`, true) },
		func() { env.expectStatus(env.patch(r, `{"peer":""}`, false), http.StatusOK) },
	)

	if env.find(r).GetString("peer") == foreign.Id {
		t.Fatalf("stored a relation to another tenant (status %d)", res.Code)
	}
	env.expectStatus(res, http.StatusBadRequest)
}

// the manage access that allows a password change must hold for the written values
func TestRecordModifierManageRuleChecksWrittenValue(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
	}{
		{"relies on manage access", `{"n+":5,"password":"Changed!2026-x","passwordConfirm":"Changed!2026-x"}`, http.StatusNotFound},
		{"doesn't rely on manage access", `{"n+":5}`, http.StatusOK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newConcEnv(t, concVariant{name: "rest"})
			users, err := env.app.FindCollectionByNameOrId("users")
			if err != nil {
				t.Fatal(err)
			}
			users.Fields.Add(&core.NumberField{Name: "n"})
			users.UpdateRule = types.Pointer("@request.auth.id != ''")
			users.ManageRule = types.Pointer("@request.auth.id != '' && @request.body.n <= 10")
			env.save(users)

			actor, err := env.app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			token, err := actor.NewAuthToken()
			if err != nil {
				t.Fatal(err)
			}
			env.headers["Authorization"] = token

			r, err := env.app.FindAuthRecordByEmail("users", "test2@example.com")
			if err != nil {
				t.Fatal(err)
			}
			r.Set("n", 5)
			env.save(r)
			hash := env.find(r).GetString("password:hash")

			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(r, c.body, true) },
				func() { env.expectStatus(env.patch(r, `{"n+":5}`, false), http.StatusOK) },
			)

			env.expectStatus(res, c.status)
			if env.find(r).GetString("password:hash") != hash {
				t.Fatal("the password was changed without manage access")
			}
		})
	}
}

// a written file list that loses a file is checked again
func TestRecordRemovedFileUpdateRuleChecksWrittenValue(t *testing.T) {
	env := newRuleEnv(t, concVariant{name: "rest"}, "@request.body.files:length != 1")
	r := env.seed(nil)
	env.expectStatus(env.upload(r, nil, map[string]string{"files": "a.txt"}, false), http.StatusNotFound)
	stored := env.find(r)
	stored.Set("files", []any{newTestFile(t, "a.txt"), newTestFile(t, "b.txt")})
	env.save(stored)
	names := env.find(r).GetStringSlice("files")

	res := env.interleave(
		func() *httptest.ResponseRecorder {
			return env.patch(r, `{"files":["`+names[1]+`","`+names[0]+`"],"title":"x"}`, true)
		},
		func() {
			current := env.find(r)
			current.Set("files-", names[1])
			env.save(current)
		},
	)

	env.expectStatus(res, http.StatusNotFound)
	if got := env.find(r).GetString("title"); got != "" {
		t.Fatalf("expected nothing to be stored, got title %q", got)
	}
}

func newTestFile(t *testing.T, name string) *filesystem.File {
	t.Helper()
	file, err := filesystem.NewFileFromBytes([]byte(name), name)
	if err != nil {
		t.Fatal(err)
	}
	return file
}
