package apis_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

const concGateHeader = "X-Test-Gate"

type concVariant struct {
	name                  string
	batch, tenant, strict bool
}

var concVariants = []concVariant{
	{name: "rest"},
	{name: "batch", batch: true},
	{name: "tenant", tenant: true},
	{name: "strict", strict: true},
}

type concEnv struct {
	t       *testing.T
	variant concVariant
	app     *tests.TestApp
	mux     http.Handler
	col     *core.Collection
	targets []string
	headers map[string]string

	// gate holds the requests with the X-Test-Gate header until released
	arrived chan struct{}
	release chan struct{}
}

func newConcEnv(t *testing.T, variant concVariant) *concEnv {
	t.Helper()

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv:    "pb_test_env",
		DataMaxOpenConns: 30,
		RLSStrict:        variant.strict,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	app.Settings().Batch.Enabled = true
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 20
	app.Settings().RateLimits.Enabled = false

	env := &concEnv{
		t:       t,
		variant: variant,
		app:     app,
		headers: map[string]string{},
		arrived: make(chan struct{}, 100),
		release: make(chan struct{}),
	}

	target := core.NewBaseCollection("conc_targets")
	target.ViewRule = types.Pointer("")
	target.ListRule = types.Pointer("")
	env.save(target)
	for i := range 6 {
		r := core.NewRecord(target)
		r.Id = fmt.Sprintf("conctarget%05d", i)
		env.save(r)
		env.targets = append(env.targets, r.Id)
	}

	rule := ""
	col := core.NewBaseCollection("conc")
	col.Fields.Add(
		&core.TextField{Name: "title"},
		&core.NumberField{Name: "n", Min: types.Pointer(0.0)},
		&core.SelectField{Name: "tags", MaxSelect: 6, Values: []string{"a", "b", "c", "d", "e", "f"}},
		&core.RelationField{Name: "rel", MaxSelect: 10, CollectionId: target.Id},
		&core.FileField{Name: "files", MaxSelect: 20, MaxSize: 1 << 20, Protected: variant.tenant},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20, Protected: variant.tenant},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)

	var tenantId string
	if variant.tenant || variant.strict {
		rule = "@request.auth.id != ''"
		user, err := app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		env.headers["Authorization"] = token

		if variant.tenant {
			tenant, err := app.CreateTenant("Concurrency", "concurrency")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
				t.Fatal(err)
			}
			tenantId = tenant.Id
			env.headers["X-Tenant-Id"] = tenantId
			col.TenantScoped = true
			col.Fields.Add(&core.TextField{Name: core.TenantIdField})
		}
	}
	col.ViewRule = types.Pointer(rule)
	col.ListRule = types.Pointer(rule)
	col.UpdateRule = types.Pointer(rule)
	col.DeleteRule = types.Pointer(rule)
	env.save(col)
	env.col = col

	app.OnRecordUpdateRequest().BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Request.Header.Get(concGateHeader) != "" {
			env.arrived <- struct{}{}
			<-env.release
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	env.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	return env
}

func (env *concEnv) save(model core.Model) {
	env.t.Helper()
	if err := env.app.Save(model); err != nil {
		env.t.Fatal(err)
	}
}

func (env *concEnv) seed(data map[string]any) *core.Record {
	env.t.Helper()
	r := core.NewRecord(env.col)
	r.Load(data)
	if env.variant.tenant {
		r.Set(core.TenantIdField, env.headers["X-Tenant-Id"])
	}
	env.save(r)
	return r
}

func (env *concEnv) url(r *core.Record) string {
	return "/api/collections/" + r.Collection().Name + "/records/" + r.Id
}

func (env *concEnv) serve(method, url, contentType string, body []byte, gated bool, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	for k, v := range env.headers {
		req.Header.Set(k, v)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if gated {
		req.Header.Set(concGateHeader, "1")
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	return res
}

// patch sends a JSON update, wrapped in a batch request for the batch variant.
func (env *concEnv) patch(r *core.Record, body string, gated bool) *httptest.ResponseRecorder {
	if !env.variant.batch {
		return env.serve("PATCH", env.url(r), "application/json", []byte(body), gated, nil)
	}
	batch := `{"requests":[{"method":"PATCH","url":"` + env.url(r) + `","body":` + body + `}]}`
	// the sub requests of a batch don't inherit the gate header
	batch = strings.Replace(batch, `"body":`, fmt.Sprintf(`"headers":{%q:%q},"body":`, concGateHeader, map[bool]string{true: "1"}[gated]), 1)
	return env.serve("POST", "/api/batch", "application/json", []byte(batch), false, nil)
}

func (env *concEnv) upload(r *core.Record, values map[string]string, files map[string]string, gated bool) *httptest.ResponseRecorder {
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	for k, v := range values {
		_ = w.WriteField(k, v)
	}
	for key, name := range files {
		part, err := w.CreateFormFile(key, name)
		if err != nil {
			env.t.Error(err)
			break
		}
		_, _ = part.Write([]byte(name))
	}
	_ = w.Close()
	return env.serve("PATCH", env.url(r), w.FormDataContentType(), body.Bytes(), gated, nil)
}

func (env *concEnv) waitArrived(n int) {
	env.t.Helper()
	for range n {
		select {
		case <-env.arrived:
		case <-time.After(20 * time.Second):
			close(env.release)
			env.t.Fatal("the gated requests didn't arrive")
		}
	}
}

// parallel runs all requests so that they read the record before any of them writes.
func (env *concEnv) parallel(requests ...func() *httptest.ResponseRecorder) []*httptest.ResponseRecorder {
	env.t.Helper()
	env.release = make(chan struct{})
	results := make([]*httptest.ResponseRecorder, len(requests))
	var wg sync.WaitGroup
	for i, request := range requests {
		wg.Go(func() { results[i] = request() })
	}
	env.waitArrived(len(requests))
	close(env.release)
	wg.Wait()
	return results
}

// interleave runs "during" after "gated" has read the record and before it writes.
func (env *concEnv) interleave(gated func() *httptest.ResponseRecorder, during func()) *httptest.ResponseRecorder {
	env.t.Helper()
	env.release = make(chan struct{})
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- gated() }()
	env.waitArrived(1)
	func() {
		defer close(env.release)
		during()
	}()
	return <-result
}

func (env *concEnv) find(r *core.Record) *core.Record {
	env.t.Helper()
	found, err := env.app.FindRecordById(r.Collection().Name, r.Id)
	if err != nil {
		env.t.Fatal(err)
	}
	return found
}

func (env *concEnv) fileExists(r *core.Record, name string) bool {
	_, err := os.Stat(filepath.Join(env.app.DataDir(), "storage", r.BaseFilesPath(), name))
	return err == nil
}

func (env *concEnv) expectStatus(res *httptest.ResponseRecorder, status int) {
	env.t.Helper()
	if res.Code != status {
		env.t.Fatalf("expected status %d, got %d: %s", status, res.Code, res.Body.String())
	}
}

func decodeRecord(t *testing.T, res *httptest.ResponseRecorder, batch bool) map[string]any {
	t.Helper()
	if batch {
		var items []struct{ Body map[string]any }
		if err := json.Unmarshal(res.Body.Bytes(), &items); err != nil || len(items) != 1 {
			t.Fatalf("invalid batch response: %v %s", err, res.Body.String())
		}
		return items[0].Body
	}
	result := map[string]any{}
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func sorted(values []string) []string {
	result := slices.Clone(values)
	slices.Sort(result)
	return result
}

func TestRecordConcurrentNumberModifiersAreAllCounted(t *testing.T) {
	for _, variant := range concVariants {
		t.Run(variant.name, func(t *testing.T) {
			env := newConcEnv(t, variant)
			record := env.seed(nil)

			requests := make([]func() *httptest.ResponseRecorder, 20)
			for i := range requests {
				requests[i] = func() *httptest.ResponseRecorder { return env.patch(record, `{"n+":1}`, true) }
			}
			for _, res := range env.parallel(requests...) {
				env.expectStatus(res, http.StatusOK)
			}

			if n := env.find(record).GetInt("n"); n != 20 {
				t.Fatalf("expected 20 increments, got %d", n)
			}
		})
	}
}

func TestRecordConcurrentDifferentFieldsAreBothStored(t *testing.T) {
	for _, variant := range concVariants {
		t.Run(variant.name, func(t *testing.T) {
			env := newConcEnv(t, variant)
			record := env.seed(map[string]any{"title": "old", "n": 1})

			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(record, `{"title":"new"}`, true) },
				func() { env.expectStatus(env.patch(record, `{"n":7}`, false), http.StatusOK) },
			)
			env.expectStatus(res, http.StatusOK)

			stored := env.find(record)
			if stored.GetString("title") != "new" || stored.GetInt("n") != 7 {
				t.Fatalf("lost update: title %q, n %d", stored.GetString("title"), stored.GetInt("n"))
			}
			body := decodeRecord(t, res, variant.batch)
			if body["title"] != "new" || body["n"] != 7.0 {
				t.Fatalf("the later response doesn't show both changes: %v", body)
			}
		})
	}
}

func TestRecordConcurrentListModifiersMerge(t *testing.T) {
	for _, variant := range concVariants {
		t.Run(variant.name, func(t *testing.T) {
			env := newConcEnv(t, variant)
			record := env.seed(nil)
			tags := []string{"a", "b", "c", "d", "e", "f"}

			var requests []func() *httptest.ResponseRecorder
			for i := range 6 {
				body := fmt.Sprintf(`{"rel+":%q,"tags+":%q}`, env.targets[i], tags[i])
				requests = append(requests, func() *httptest.ResponseRecorder { return env.patch(record, body, true) })
			}
			for _, res := range env.parallel(requests...) {
				env.expectStatus(res, http.StatusOK)
			}

			stored := env.find(record)
			if got := sorted(stored.GetStringSlice("rel")); !slices.Equal(got, env.targets) {
				t.Fatalf("lost relations: %v", got)
			}
			if got := sorted(stored.GetStringSlice("tags")); !slices.Equal(got, tags) {
				t.Fatalf("lost select values: %v", got)
			}
		})
	}
}

func TestRecordConcurrentFileModifiers(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	record := env.seed(nil)

	var requests []func() *httptest.ResponseRecorder
	for i := range 5 {
		requests = append(requests, func() *httptest.ResponseRecorder {
			return env.upload(record, nil, map[string]string{"files+": fmt.Sprintf("f%d.txt", i)}, true)
		})
	}
	for _, res := range env.parallel(requests...) {
		env.expectStatus(res, http.StatusOK)
	}

	names := env.find(record).GetStringSlice("files")
	if len(names) != 5 {
		t.Fatalf("expected 5 files, got %v", names)
	}
	for _, name := range names {
		if !env.fileExists(record, name) {
			t.Fatalf("missing file %q", name)
		}
	}

	removed := names[:3]
	requests = requests[:0]
	for _, name := range removed {
		requests = append(requests, func() *httptest.ResponseRecorder {
			return env.patch(record, fmt.Sprintf(`{"files-":%q}`, name), true)
		})
	}
	for _, res := range env.parallel(requests...) {
		env.expectStatus(res, http.StatusOK)
	}

	if got := sorted(env.find(record).GetStringSlice("files")); !slices.Equal(got, sorted(names[3:])) {
		t.Fatalf("expected %v, got %v", sorted(names[3:]), got)
	}
	for i, name := range names {
		if env.fileExists(record, name) != (i >= 3) {
			t.Fatalf("unexpected storage state of %q", name)
		}
	}
}

func TestRecordConcurrentSubtractRespectsMin(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	record := env.seed(map[string]any{"n": 5})

	requests := make([]func() *httptest.ResponseRecorder, 10)
	for i := range requests {
		requests[i] = func() *httptest.ResponseRecorder { return env.patch(record, `{"n-":1}`, true) }
	}
	var succeeded int
	for _, res := range env.parallel(requests...) {
		switch res.Code {
		case http.StatusOK:
			succeeded++
		case http.StatusBadRequest:
			if !strings.Contains(res.Body.String(), "validation_min_greater_equal_than_required") &&
				!strings.Contains(res.Body.String(), `"n":`) {
				t.Fatalf("expected a field error, got %s", res.Body.String())
			}
		default:
			t.Fatalf("unexpected status %d: %s", res.Code, res.Body.String())
		}
	}

	if n := env.find(record).GetInt("n"); n != 0 || succeeded != 5 {
		t.Fatalf("expected 5 successes and n=0, got %d successes and n=%d", succeeded, n)
	}
}

func TestRecordTitleUpdateDuringFileReplacement(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	record := env.seed(nil)
	env.expectStatus(env.upload(record, nil, map[string]string{"doc": "first.txt"}, false), http.StatusOK)
	first := env.find(record).GetString("doc")

	var second string
	res := env.interleave(
		func() *httptest.ResponseRecorder { return env.patch(record, `{"title":"new"}`, true) },
		func() {
			env.expectStatus(env.upload(record, nil, map[string]string{"doc": "second.txt"}, false), http.StatusOK)
			second = env.find(record).GetString("doc")
		},
	)
	env.expectStatus(res, http.StatusOK)

	stored := env.find(record)
	if stored.GetString("doc") != second || stored.GetString("title") != "new" {
		t.Fatalf("expected doc %q and the new title, got %q %q", second, stored.GetString("doc"), stored.GetString("title"))
	}
	if !env.fileExists(record, second) || env.fileExists(record, first) {
		t.Fatal("expected only the new file in the storage")
	}
}

// an absolute list that names a concurrently removed file must not bring it back
func TestRecordFileListDoesNotRestoreRemovedFile(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	record := env.seed(nil)
	for _, name := range []string{"a.txt", "b.txt"} {
		env.expectStatus(env.upload(record, nil, map[string]string{"files+": name}, false), http.StatusOK)
	}
	names := env.find(record).GetStringSlice("files")

	res := env.interleave(
		func() *httptest.ResponseRecorder {
			return env.patch(record, fmt.Sprintf(`{"files":[%q,%q],"title":"x"}`, names[1], names[0]), true)
		},
		func() {
			env.expectStatus(env.patch(record, fmt.Sprintf(`{"files-":%q}`, names[0]), false), http.StatusOK)
		},
	)
	env.expectStatus(res, http.StatusOK)

	if got := env.find(record).GetStringSlice("files"); !slices.Equal(got, names[1:]) {
		t.Fatalf("expected %v, got %v", names[1:], got)
	}
}

func (env *concEnv) authUser() *core.Record {
	env.t.Helper()
	user, err := env.app.FindAuthRecordByEmail("users", "test2@example.com")
	if err != nil {
		env.t.Fatal(err)
	}
	return user
}

func (env *concEnv) superuserToken() string {
	env.t.Helper()
	superuser, err := env.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		env.t.Fatal(err)
	}
	token, err := superuser.NewAuthToken()
	if err != nil {
		env.t.Fatal(err)
	}
	return token
}

func TestRecordNameUpdateDuringPasswordChange(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	user := env.authUser()
	env.headers["Authorization"] = env.superuserToken()

	var changed *core.Record
	res := env.interleave(
		func() *httptest.ResponseRecorder { return env.patch(user, `{"name":"renamed"}`, true) },
		func() {
			env.expectStatus(env.patch(user, `{"password":"NewPass!2026x","passwordConfirm":"NewPass!2026x"}`, false), http.StatusOK)
			changed = env.find(user)
		},
	)
	env.expectStatus(res, http.StatusOK)

	stored := env.find(user)
	if stored.GetString("name") != "renamed" {
		t.Fatalf("the name wasn't stored: %q", stored.GetString("name"))
	}
	if !stored.ValidatePassword("NewPass!2026x") {
		t.Fatal("the new password was overwritten")
	}
	if stored.TokenKey() != changed.TokenKey() || changed.TokenKey() == user.TokenKey() {
		t.Fatal("expected the token key of the password change")
	}
}

func TestRecordVerificationConfirmAndUpdate(t *testing.T) {
	for _, order := range []string{"confirm during update", "update during confirm"} {
		t.Run(order, func(t *testing.T) {
			env := newConcEnv(t, concVariant{name: "rest"})
			user := env.authUser()
			user.SetVerified(false)
			env.save(user)
			token, err := user.NewVerificationToken()
			if err != nil {
				t.Fatal(err)
			}
			env.headers["Authorization"] = env.superuserToken()
			confirm := func() *httptest.ResponseRecorder {
				return env.serve("POST", "/api/collections/users/confirm-verification", "application/json",
					[]byte(`{"token":"`+token+`"}`), false, nil)
			}
			rename := func(gated bool) *httptest.ResponseRecorder { return env.patch(user, `{"name":"renamed"}`, gated) }

			if order == "confirm during update" {
				res := env.interleave(
					func() *httptest.ResponseRecorder { return rename(true) },
					func() { env.expectStatus(confirm(), http.StatusNoContent) },
				)
				env.expectStatus(res, http.StatusOK)
			} else {
				env.release = make(chan struct{})
				env.app.OnRecordConfirmVerificationRequest().BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error {
					env.expectStatus(rename(false), http.StatusOK)
					return e.Next()
				})
				env.expectStatus(confirm(), http.StatusNoContent)
			}

			stored := env.find(user)
			if !stored.Verified() || stored.GetString("name") != "renamed" {
				t.Fatalf("lost update: verified %v, name %q", stored.Verified(), stored.GetString("name"))
			}
		})
	}
}

func TestRecordUpdateHooksWithModifiers(t *testing.T) {
	t.Run("hook modifier composes and Original is the replaced value", func(t *testing.T) {
		env := newConcEnv(t, concVariant{name: "rest"})
		record := env.seed(nil)
		env.app.OnRecordUpdateRequest("conc").BindFunc(func(e *core.RecordRequestEvent) error {
			if e.Request.Header.Get(concGateHeader) != "" {
				e.Record.Set("n+", 10)
			}
			return e.Next()
		})
		var mu sync.Mutex
		var seen []string
		env.app.OnRecordAfterUpdateSuccess("conc").BindFunc(func(e *core.RecordEvent) error {
			mu.Lock()
			seen = append(seen, fmt.Sprintf("%d>%d", e.Record.Original().GetInt("n"), e.Record.GetInt("n")))
			mu.Unlock()
			return e.Next()
		})

		res := env.interleave(
			func() *httptest.ResponseRecorder { return env.patch(record, `{"n+":1}`, true) },
			func() { env.expectStatus(env.patch(record, `{"n+":100}`, false), http.StatusOK) },
		)
		env.expectStatus(res, http.StatusOK)

		if n := env.find(record).GetInt("n"); n != 111 {
			t.Fatalf("expected 111, got %d", n)
		}
		if !slices.Equal(seen, []string{"0>100", "100>111"}) {
			t.Fatalf("unexpected old>new values %v", seen)
		}
	})

	t.Run("hook value set with SetRaw wins", func(t *testing.T) {
		env := newConcEnv(t, concVariant{name: "rest"})
		record := env.seed(nil)
		env.app.OnRecordUpdateRequest("conc").BindFunc(func(e *core.RecordRequestEvent) error {
			if e.Request.Header.Get(concGateHeader) != "" {
				e.Record.SetRaw("n", 42.0)
			}
			return e.Next()
		})

		res := env.interleave(
			func() *httptest.ResponseRecorder { return env.patch(record, `{"n+":1}`, true) },
			func() { env.expectStatus(env.patch(record, `{"n+":100}`, false), http.StatusOK) },
		)
		env.expectStatus(res, http.StatusOK)

		if n := env.find(record).GetInt("n"); n != 42 {
			t.Fatalf("expected 42, got %d", n)
		}
	})
}

func TestRecordUpdateDuringDelete(t *testing.T) {
	for _, body := range []string{`{"title":"x"}`, `{"n+":1}`} {
		t.Run(body, func(t *testing.T) {
			env := newConcEnv(t, concVariant{name: "rest"})
			record := env.seed(nil)

			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(record, body, true) },
				func() {
					if err := env.app.Delete(env.find(record)); err != nil {
						t.Error(err)
					}
				},
			)
			env.expectStatus(res, http.StatusNotFound)
		})
	}
}
