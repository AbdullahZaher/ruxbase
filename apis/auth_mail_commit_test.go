package apis_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestAuthMailCommitBoundary(t *testing.T) {
	for _, endpoint := range []string{"request-otp", "request-password-reset", "request-verification"} {
		t.Run(endpoint, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			run := func(event *core.RequestEvent, next func() error) error {
				original := event.App
				return original.RunInTransaction(func(txApp core.App) error {
					event.App = txApp
					defer func() { event.App = original }()
					if err := next(); err != nil {
						return err
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					if err := app.AwaitBackgroundTasks(ctx); err != nil {
						return fmt.Errorf("background mail started before commit: %w", err)
					}
					if app.TestMailer.TotalSend() != 0 {
						return errors.New("mail was sent before commit")
					}
					return nil
				})
			}
			switch endpoint {
			case "request-otp":
				app.OnRecordRequestOTPRequest().BindFunc(func(e *core.RecordCreateOTPRequestEvent) error {
					return run(e.RequestEvent, e.Next)
				})
			case "request-password-reset":
				app.OnRecordRequestPasswordResetRequest().BindFunc(func(e *core.RecordRequestPasswordResetRequestEvent) error {
					return run(e.RequestEvent, e.Next)
				})
			case "request-verification":
				app.OnRecordRequestVerificationRequest().BindFunc(func(e *core.RecordRequestVerificationRequestEvent) error {
					return run(e.RequestEvent, e.Next)
				})
			}

			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			mux, err := router.BuildMux()
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/collections/users/"+endpoint, strings.NewReader(`{"email":"test@example.com"}`))
			req.Header.Set("Content-Type", "application/json")
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			want := http.StatusNoContent
			if endpoint == "request-otp" {
				want = http.StatusOK
			}
			if rr.Code != want {
				t.Fatalf("expected %d, got %d: %s", want, rr.Code, rr.Body.String())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := app.AwaitBackgroundTasks(ctx); err != nil {
				t.Fatal(err)
			}
			if app.TestMailer.TotalSend() != 1 {
				t.Fatalf("expected one post-commit email, got %d", app.TestMailer.TotalSend())
			}
		})
	}
}

func TestAuthMailAdmissionRejectedAndRetry(t *testing.T) {
	for _, endpoint := range []string{"request-password-reset", "request-verification"} {
		t.Run(endpoint, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			for range 32 {
				if !app.RunBackgroundTask(func(ctx context.Context) {
					select {
					case <-release:
					case <-ctx.Done():
					}
				}) {
					t.Fatal("could not saturate background admission")
				}
			}
			if app.RunBackgroundTask(func(context.Context) {}) {
				t.Fatal("background admission not saturated")
			}
			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			mux, err := router.BuildMux()
			if err != nil {
				t.Fatal(err)
			}
			post := func(email string) {
				t.Helper()
				req := httptest.NewRequest(http.MethodPost, "/api/collections/users/"+endpoint, strings.NewReader(fmt.Sprintf("{\"email\":%q}", email)))
				req.Header.Set("Content-Type", "application/json")
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)
				if rr.Code != http.StatusNoContent || rr.Body.Len() != 0 {
					t.Fatalf("enumeration-resistant response changed: %d %s", rr.Code, rr.Body.String())
				}
			}
			post("test@example.com")
			post("absent-audit10@example.test")
			if app.TestMailer.TotalSend() != 0 {
				t.Fatal("unexpected delivery while admission saturated")
			}
			close(release)
			released = true
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := app.AwaitBackgroundTasks(ctx); err != nil {
				t.Fatal(err)
			}
			post("test@example.com")
			if err := app.AwaitBackgroundTasks(ctx); err != nil {
				t.Fatal(err)
			}
			if app.TestMailer.TotalSend() != 1 {
				t.Fatalf("retry was suppressed after rejected admission: sends=%d", app.TestMailer.TotalSend())
			}
		})
	}
}
