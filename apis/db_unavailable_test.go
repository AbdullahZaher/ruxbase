package apis_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/dbproxy"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/types"
	"github.com/golang-jwt/jwt/v5"
)

type proxiedApp struct {
	app   *tests.TestApp
	proxy *dbproxy.Proxy
	mux   http.Handler
}

// newProxiedApp starts a test app that reaches its database through a proxy
// and has a "outage" collection with public write rules.
func newProxiedApp(t *testing.T) *proxiedApp {
	t.Helper()

	db, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })

	proxy, proxiedURL := dbproxy.New(t, db.URL)
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: proxiedURL, EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	collection := core.NewBaseCollection("outage")
	collection.Fields.Add(&core.TextField{Name: "title", Max: 10})
	collection.ListRule = types.Pointer("")
	collection.CreateRule = types.Pointer("")
	collection.UpdateRule = types.Pointer("")
	collection.DeleteRule = types.Pointer("")
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Id = "outage000000001"
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	return &proxiedApp{app: app, proxy: proxy, mux: mux}
}

func (p *proxiedApp) expect(t *testing.T, name, method, path, token, body string, status int) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	if rec.Code != status {
		t.Errorf("%s: expected status %d, got %d (%s)", name, status, rec.Code, rec.Body.String())
	}
}

func authToken(t *testing.T, app core.App, collection, email string) (string, *core.Record) {
	t.Helper()
	record, err := app.FindAuthRecordByEmail(collection, email)
	if err != nil {
		t.Fatal(err)
	}
	token, err := record.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token, record
}

func TestAuthLookupFailureIsNotUnauthorized(t *testing.T) {
	p := newProxiedApp(t)

	superuser, _ := authToken(t, p.app, core.CollectionNameSuperusers, "test@example.com")
	user, userRecord := authToken(t, p.app, "users", "test@example.com")
	_, deletedRecord := authToken(t, p.app, "users", "test2@example.com")
	deleted, err := deletedRecord.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.app.Delete(deletedRecord); err != nil {
		t.Fatal(err)
	}
	expired, err := security.NewJWT(jwt.MapClaims{
		core.TokenClaimId:           userRecord.Id,
		core.TokenClaimCollectionId: userRecord.Collection().Id,
		core.TokenClaimType:         core.TokenTypeAuth,
	}, userRecord.TokenKey()+userRecord.Collection().AuthToken.Secret, -time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const serviceToken = "rx_svc_" + "abcdefgh" + "_0123456789"
	const records = "/api/collections/outage/records"

	// healthy database: unknown tokens stay unauthorized
	p.expect(t, "deleted record", "GET", records, deleted, "", http.StatusUnauthorized)
	p.expect(t, "unknown service key", "GET", records, serviceToken, "", http.StatusUnauthorized)

	p.proxy.Cut()

	p.expect(t, "superuser", "GET", "/api/collections", superuser, "", http.StatusServiceUnavailable)
	p.expect(t, "user", "GET", records, user, "", http.StatusServiceUnavailable)
	p.expect(t, "service account", "GET", records, serviceToken, "", http.StatusServiceUnavailable)
	p.expect(t, "malformed", "GET", records, "invalid", "", http.StatusUnauthorized)
	p.expect(t, "expired", "GET", records, expired, "", http.StatusUnauthorized)
	p.expect(t, "anonymous superuser route", "GET", "/api/collections", "", "", http.StatusUnauthorized)
}

func TestRecordWriteOutageIsServiceUnavailable(t *testing.T) {
	const records = "/api/collections/outage/records"
	const existing = records + "/outage000000001"

	t.Run("database unreachable", func(t *testing.T) {
		p := newProxiedApp(t)

		p.expect(t, "invalid create", "POST", records, "", `{"title":"this is too long"}`, http.StatusBadRequest)
		p.expect(t, "invalid update", "PATCH", existing, "", `{"title":"this is too long"}`, http.StatusBadRequest)
		p.expect(t, "missing delete", "DELETE", records+"/missing00000001", "", "", http.StatusNotFound)

		p.proxy.Cut()

		p.expect(t, "create", "POST", records, "", `{"title":"a"}`, http.StatusServiceUnavailable)
		p.expect(t, "update", "PATCH", existing, "", `{"title":"a"}`, http.StatusServiceUnavailable)
		p.expect(t, "delete", "DELETE", existing, "", "", http.StatusServiceUnavailable)
		p.expect(t, "batch", "POST", "/api/batch", "", `{"requests":[{"method":"POST","url":"`+records+`","body":{"title":"a"}}]}`, http.StatusServiceUnavailable)
	})

	// the connection is lost by the write itself, after the successful checks
	for _, s := range []struct{ name, method, path, body, reply string }{
		{"create write", "POST", records, `{"title":"a"}`, "INSERT 0 1\x00"},
		{"update write", "PATCH", existing, `{"title":"a"}`, "UPDATE 1\x00"},
		{"delete write", "DELETE", existing, "", "DELETE 1\x00"},
	} {
		t.Run(s.name, func(t *testing.T) {
			p := newProxiedApp(t)
			p.app.Settings().Logs.MaxDays = 0
			p.proxy.DropOnReply(s.reply)
			p.expect(t, s.name, s.method, s.path, "", s.body, http.StatusServiceUnavailable)
			if !p.proxy.Dropped() {
				t.Error("the connection was not dropped")
			}
		})
	}
}
