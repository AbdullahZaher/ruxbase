package apis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"ganigeorgiev.com/pocketbase/ozzo-validation/v4/is"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/mails"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

func recordRequestOTP(e *core.RequestEvent) error {
	collection, err := findAuthCollection(e)
	if err != nil {
		return err
	}

	if !collection.OTP.Enabled {
		return e.ForbiddenError("The collection is not configured to allow OTP authentication.", nil)
	}

	form := &createOTPForm{}
	if err = e.BindBody(form); err != nil {
		return firstApiError(err, e.BadRequestError("An error occurred while loading the submitted data.", err))
	}
	if err = form.validate(); err != nil {
		return firstApiError(err, e.BadRequestError("An error occurred while validating the submitted data.", err))
	}

	record, err := e.App.FindAuthRecordByEmail(collection, form.Email)

	// ignore not found errors to allow custom record find implementations
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return e.InternalServerError("", err)
	}

	event := new(core.RecordCreateOTPRequestEvent)
	event.RequestEvent = e
	event.Password = security.RandomStringWithAlphabet(collection.OTP.Length, "1234567890")
	event.Collection = collection
	event.Record = record

	originalApp := e.App

	return e.App.OnRecordRequestOTPRequest().Trigger(event, func(e *core.RecordCreateOTPRequestEvent) error {
		if e.Record == nil {
			// write a dummy 200 response as a very rudimentary emails enumeration "protection"
			e.JSON(http.StatusOK, map[string]string{
				"otpId": core.GenerateDefaultRandomId(),
			})

			return fmt.Errorf("missing or invalid %s OTP auth record with email %s", collection.Name, form.Email)
		}

		var otp *core.OTP

		// limit the new OTP creations for a single user
		if !e.App.IsDev() {
			otps, err := e.App.FindAllOTPsByRecord(e.Record)
			if err != nil {
				return firstApiError(err, e.InternalServerError("Failed to fetch previous record OTPs.", err))
			}

			totalRecent := 0
			for _, existingOTP := range otps {
				if !existingOTP.HasExpired(collection.OTP.DurationTime()) {
					totalRecent++
				}
				// use the last issued one
				if totalRecent > 9 {
					otp = otps[0] // otps are DESC sorted
					e.App.Logger().Warn(
						"Too many OTP requests - reusing the last issued",
						"email", form.Email,
						"recordId", e.Record.Id,
						"otpId", existingOTP.Id,
					)
					break
				}
			}
		}

		if otp == nil {
			// create new OTP
			// ---
			otp = core.NewOTP(e.App)
			otp.SetCollectionRef(e.Record.Collection().Id)
			otp.SetRecordRef(e.Record.Id)
			otp.SetPassword(e.Password)
			err = e.App.Save(otp)
			if err != nil {
				return err
			}

			// send OTP email
			// (in the background as a very basic timing attacks and emails enumeration protection)
			// ---
			authRecord, password, otpID := e.Record.Clone(), e.Password, otp.Id
			// ruxbase: external mail must not start before the enclosing
			// transaction commits. The task uses the original application.
			return execAfterSuccessTx(true, e.App, func() error {
				responseID := otpID
				if !runAppBackgroundTask(originalApp, func(ctx context.Context) {
					if sendErr := mails.SendRecordOTPContext(ctx, originalApp, authRecord, otpID, password); sendErr != nil {
						originalApp.Logger().Error("Failed to send OTP email", "error", errors.Join(sendErr, originalApp.Delete(otp)))
					}
				}) {
					// Rejected admission must not expose account existence.
					responseID = core.GenerateDefaultRandomId()
					if cleanupErr := originalApp.Delete(otp); cleanupErr != nil {
						originalApp.Logger().Error("Failed to discard undeliverable OTP", "error", cleanupErr)
					}
				}
				return e.JSON(http.StatusOK, map[string]string{"otpId": responseID})
			})
		}

		return execAfterSuccessTx(true, e.App, func() error {
			return e.JSON(http.StatusOK, map[string]string{"otpId": otp.Id})
		})
	})
}

// -------------------------------------------------------------------

// Bound normal authentication deliveries independently of shutdown.
const authMailTimeout = 30 * time.Second

func runAppBackgroundTask(app core.App, fn func(context.Context)) bool {
	bounded := func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, authMailTimeout)
		defer cancel()
		fn(ctx)
	}
	if tracker, ok := app.(interface {
		RunBackgroundTask(func(context.Context)) bool
	}); ok {
		if !tracker.RunBackgroundTask(bounded) {
			app.Logger().Warn("Rejected background task admission (closing or capacity reached)")
			return false
		}
		return true
	}
	routine.FireAndForget(func() {
		bounded(context.Background())
	})
	return true
}

type createOTPForm struct {
	Email string `form:"email" json:"email"`
}

func (form createOTPForm) validate() error {
	return validation.ValidateStruct(&form,
		validation.Field(&form.Email, validation.Required, validation.Length(1, 255), is.EmailFormat),
	)
}
