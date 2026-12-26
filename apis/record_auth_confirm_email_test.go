package apis_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/auth"
	"golang.org/x/oauth2"
)

// ruxbase: only the email that was proven is marked as verified, also when the
// email changes while the request is running
func TestRecordVerifiedOnlyForProvenEmail(t *testing.T) {
	const newEmail = "changed-meanwhile@example.com"

	changeEmail := func(t *testing.T, app core.App, id string) {
		t.Helper()
		record, err := app.FindRecordById("users", id)
		if err != nil {
			t.Fatal(err)
		}
		record.SetEmail(newEmail)
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}

	flows := []struct {
		name   string
		status int
		setup  func(t *testing.T, app *tests.TestApp, user *core.Record) (url, body string)
	}{
		{"verification", http.StatusBadRequest, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			token, err := user.NewVerificationToken()
			if err != nil {
				t.Fatal(err)
			}
			app.OnRecordConfirmVerificationRequest().BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error {
				changeEmail(t, app, user.Id)
				return e.Next()
			})
			return "/api/collections/users/confirm-verification", `{"token":"` + token + `"}`
		}},
		{"password reset", http.StatusNoContent, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			token, err := user.NewPasswordResetToken()
			if err != nil {
				t.Fatal(err)
			}
			app.OnRecordConfirmPasswordResetRequest().BindFunc(func(e *core.RecordConfirmPasswordResetRequestEvent) error {
				changeEmail(t, app, user.Id)
				return e.Next()
			})
			return "/api/collections/users/confirm-password-reset",
				`{"token":"` + token + `","password":"Reset!2026-abc","passwordConfirm":"Reset!2026-abc"}`
		}},
		{"otp", http.StatusOK, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			otp := core.NewOTP(app)
			otp.Id = strings.Repeat("a", 15)
			otp.SetCollectionRef(user.Collection().Id)
			otp.SetRecordRef(user.Id)
			otp.SetPassword("123456")
			otp.SetSentTo(user.Email())
			if err := app.Save(otp); err != nil {
				t.Fatal(err)
			}
			app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
				changeEmail(t, app, user.Id)
				return e.Next()
			})
			return "/api/collections/users/auth-with-otp", `{"otpId":"` + otp.Id + `","password":"123456"}`
		}},
		{"oauth2", http.StatusBadRequest, func(t *testing.T, app *tests.TestApp, user *core.Record) (string, string) {
			email := user.Email()
			clientID := registerOAuth2Mock(t, func() *oauth2MockProvider {
				return &oauth2MockProvider{
					AuthUser: &auth.AuthUser{Id: "proven_id", Email: email},
					Token:    &oauth2.Token{AccessToken: "abc"},
				}
			})
			user.Collection().OAuth2.Enabled = true
			user.Collection().OAuth2.Providers = []core.OAuth2ProviderConfig{{Name: "test", ClientId: clientID, ClientSecret: "x"}}
			if err := app.Save(user.Collection()); err != nil {
				t.Fatal(err)
			}
			app.OnRecordAuthWithOAuth2Request().BindFunc(func(e *core.RecordAuthWithOAuth2RequestEvent) error {
				changeEmail(t, app, user.Id)
				return e.Next()
			})
			return "/api/collections/users/auth-with-oauth2", `{"provider":"test","code":"1","redirectURL":"https://example.com"}`
		}},
	}

	for _, flow := range flows {
		t.Run(flow.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			user, err := app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			if user.Verified() {
				t.Fatal("expected an unverified user")
			}
			user.Collection().MFA.Enabled = false
			user.Collection().OTP.Enabled = true
			if err := app.Save(user.Collection()); err != nil {
				t.Fatal(err)
			}

			url, body := flow.setup(t, app, user)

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
			mux.ServeHTTP(res, req)

			stored, err := app.FindRecordById("users", user.Id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Email() != newEmail {
				t.Fatalf("expected the changed email, got %q (%d %s)", stored.Email(), res.Code, res.Body.String())
			}
			if stored.Verified() {
				t.Fatalf("an email that wasn't proven is verified (%d)", res.Code)
			}
			if res.Code != flow.status {
				t.Fatalf("expected status %d, got %d: %s", flow.status, res.Code, res.Body.String())
			}
		})
	}
}
