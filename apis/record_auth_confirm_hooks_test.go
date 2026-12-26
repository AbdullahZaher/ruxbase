package apis_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// ruxbase: the auth confirmations don't run the model hooks in a transaction,
// so a hook can save through the global app after e.Next()
func TestRecordAuthConfirmHooksUseGlobalApp(t *testing.T) {
	flows := map[string]struct {
		status  int
		request func(t *testing.T, app *tests.TestApp, user *core.Record) (url, body string)
	}{
		"password reset": {http.StatusNoContent, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			token, err := user.NewPasswordResetToken()
			if err != nil {
				t.Fatal(err)
			}
			return "/api/collections/users/confirm-password-reset",
				`{"token":"` + token + `","password":"Reset!2026-abc","passwordConfirm":"Reset!2026-abc"}`
		}},
		"verification": {http.StatusNoContent, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			token, err := user.NewVerificationToken()
			if err != nil {
				t.Fatal(err)
			}
			return "/api/collections/users/confirm-verification", `{"token":"` + token + `"}`
		}},
		"otp": {http.StatusOK, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			otp := core.NewOTP(app)
			otp.Id = strings.Repeat("a", 15)
			otp.SetCollectionRef(user.Collection().Id)
			otp.SetRecordRef(user.Id)
			otp.SetPassword("123456")
			otp.SetSentTo(user.Email())
			if err := app.Save(otp); err != nil {
				t.Fatal(err)
			}
			return "/api/collections/users/auth-with-otp", `{"otpId":"` + otp.Id + `","password":"123456"}`
		}},
	}

	for name, flow := range flows {
		for _, kind := range []string{"related record", "same record"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				app, err := tests.NewTestApp()
				if err != nil {
					t.Fatal(err)
				}
				defer app.Cleanup()

				user, err := app.FindAuthRecordByEmail("users", "test@example.com")
				if err != nil {
					t.Fatal(err)
				}
				user.Collection().MFA.Enabled = false
				user.Collection().OTP.Enabled = true
				if err := app.Save(user.Collection()); err != nil {
					t.Fatal(err)
				}
				logs := core.NewBaseCollection("hook_logs")
				logs.Fields.Add(&core.RelationField{Name: "user", MaxSelect: 1, CollectionId: user.Collection().Id})
				if err := app.Save(logs); err != nil {
					t.Fatal(err)
				}

				url, body := flow.request(t, app, user)

				var hookErr error
				var isRunning bool
				app.OnRecordUpdate("users").BindFunc(func(e *core.RecordEvent) error {
					if isRunning {
						return e.Next()
					}
					isRunning = true
					if err := e.Next(); err != nil {
						return err
					}
					if kind == "related record" {
						log := core.NewRecord(logs)
						log.Set("user", e.Record.Id)
						hookErr = app.Save(log)
						return hookErr
					}
					other, err := app.FindRecordById("users", e.Record.Id)
					if err != nil {
						return err
					}
					other.Set("name", "hooked")
					hookErr = app.Save(other)
					return hookErr
				})

				router, err := apis.NewRouter(app)
				if err != nil {
					t.Fatal(err)
				}
				mux, err := router.BuildMux()
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				res := httptest.NewRecorder()
				start := time.Now()
				mux.ServeHTTP(res, req)

				if hookErr != nil || res.Code != flow.status || time.Since(start) > 10*time.Second {
					t.Fatalf("status %d in %v, hook error %v: %s", res.Code, time.Since(start), hookErr, res.Body.String())
				}
				stored, err := app.FindRecordById("users", user.Id)
				if err != nil {
					t.Fatal(err)
				}
				if !stored.Verified() {
					t.Fatal("expected the user to be verified")
				}
			})
		}
	}
}
