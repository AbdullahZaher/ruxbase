package apis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tools/router"
)

// ExperimentalSyncVisibilityConfig is supplied by a trusted qualification
// harness. The external epoch must not be restored along with the database.
// PolicyRevision must cover custom policy changes. Never take these values
// from HTTP requests. The adapter supports exactly one approved collection.
type ExperimentalSyncVisibilityConfig struct {
	CollectionID    string
	DeploymentEpoch string
	PolicyRevision  string
}

type syncVisibilityRequest struct {
	Stream string `json:"stream"`
	AckID  string `json:"ackId"`
}

// BindExperimentalSyncVisibilityV1 registers a qualification-only identifier
// protocol on an explicitly selected router. NewRouter and the normal server
// never call this function. It is not a full record sync or cursor API.
// Custom list/enrichment hooks and arbitrary policies are unsupported; the
// harness must select a collection without such authorization dependencies.
func BindExperimentalSyncVisibilityV1(r *router.Router[*core.RequestEvent], config ExperimentalSyncVisibilityConfig) error {
	if r == nil {
		return errors.New("missing experimental sync router")
	}
	for _, value := range []string{config.CollectionID, config.DeploymentEpoch, config.PolicyRevision} {
		if value == "" || len(value) > 128 || strings.TrimSpace(value) != value {
			return errors.New("invalid experimental sync configuration")
		}
	}
	group := r.Group("/api/realtime/sync/v1/visibility")
	group.Bind(RequireAuth("users"))
	slots := make(chan struct{}, 8)
	for _, action := range []string{"open", "pull", "ack"} {
		group.POST("/"+action, func(e *core.RequestEvent) error {
			e.Response.Header().Set("Cache-Control", "no-store")
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				return e.Error(http.StatusTooManyRequests, "Sync capacity reached.", nil)
			}
			ctx, cancel := context.WithTimeout(e.Request.Context(), 15*time.Second)
			defer cancel()
			e.Request = e.Request.WithContext(ctx)
			return experimentalSyncVisibilityRequest(ctx, e, config, action)
		})
	}
	return nil
}

func experimentalSyncVisibilityRequest(ctx context.Context, e *core.RequestEvent, config ExperimentalSyncVisibilityConfig, action string) error {
	// Reauthenticate the actual request token, not a custom middleware's
	// cached or injected e.Auth. Only canonical user tokens are supported.
	auth, err := e.App.FindAuthRecordByToken(getAuthTokenFromRequest(e), core.TokenTypeAuth)
	if err != nil || auth == nil {
		return e.UnauthorizedError("Valid user authentication required.", nil)
	}
	tenant := e.Request.Header.Get("X-Tenant-Id")
	if tenant == "" || len(tenant) > 128 || strings.TrimSpace(tenant) != tenant {
		return e.BadRequestError("Explicit tenant required.", nil)
	}
	// Keep request bodies small and reject arbitrary scope or visibility fields.
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 4096)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	var input *syncVisibilityRequest
	if err := decoder.Decode(&input); err != nil || input == nil {
		return e.BadRequestError("Invalid sync request.", nil)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return e.BadRequestError("Invalid sync request.", nil)
	}
	switch action {
	case "open":
		if input.Stream != "" || input.AckID != "" {
			return e.BadRequestError("Invalid sync request.", nil)
		}
	case "pull", "ack":
		if len(input.Stream) != 36 || (input.AckID != "" && len(input.AckID) != 36) ||
			(action == "ack" && input.AckID == "") {
			return e.BadRequestError("Invalid sync request.", nil)
		}
	default:
		return e.BadRequestError("Invalid sync request.", nil)
	}

	visible, err := core.ReadExperimentalSyncVisibility(ctx, e.App, auth, tenant, config.CollectionID, config.DeploymentEpoch, config.PolicyRevision)
	if err != nil {
		if errors.Is(err, core.ErrTenantAccessDenied) {
			return e.ForbiddenError("Sync access denied.", nil)
		}
		return syncVisibilityError(e, err)
	}
	db, ok := e.App.ConcurrentDB().(*dbx.DB)
	if !ok {
		return e.InternalServerError("Sync unavailable.", nil)
	}
	switch action {
	case "open":
		stream, err := syncjournal.OpenManifestStream(ctx, db, visible.Scope())
		if err != nil {
			return syncVisibilityError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]string{"stream": stream})
	case "pull":
		delivery, err := syncjournal.StageManifest(ctx, db, input.Stream, input.AckID, visible)
		if err != nil {
			return syncVisibilityError(e, err)
		}
		// Staging may wait on a manifest lock. Recheck the authorization
		// snapshot before returning identifiers from the earlier read.
		fresh, err := core.ReadExperimentalSyncVisibility(ctx, e.App, auth, tenant, config.CollectionID, config.DeploymentEpoch, config.PolicyRevision)
		if err != nil {
			if errors.Is(err, core.ErrTenantAccessDenied) {
				return e.ForbiddenError("Sync access denied.", nil)
			}
			return syncVisibilityError(e, err)
		}
		if _, err := syncjournal.ReconcileVisibility(visible, fresh); err != nil || !slices.Equal(delivery.Delta.Visible, fresh.IDs()) {
			return syncVisibilityError(e, syncjournal.ErrVisibilityReset)
		}
		ids := delivery.Delta.Visible
		if ids == nil {
			ids = []string{}
		}
		return e.JSON(http.StatusOK, map[string]any{
			"ackId": delivery.AckID, "visible": ids, "removed": delivery.Delta.Removed,
		})
	case "ack":
		if err := syncjournal.AcknowledgeManifest(ctx, db, visible.Scope(), input.Stream, input.AckID); err != nil {
			return syncVisibilityError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	}
	return e.BadRequestError("Invalid sync request.", nil)
}

func syncVisibilityError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, syncjournal.ErrManifestCapacity):
		return e.Error(http.StatusTooManyRequests, "Sync capacity reached.", nil)
	case errors.Is(err, syncjournal.ErrManifestConflict),
		errors.Is(err, syncjournal.ErrManifestReset),
		errors.Is(err, syncjournal.ErrVisibilityReset),
		errors.Is(err, syncjournal.ErrBaselineLimit),
		errors.Is(err, syncjournal.ErrGenerationReset):
		return e.Error(http.StatusConflict, "Sync reset required.", nil)
	default:
		return e.InternalServerError("Sync unavailable.", nil)
	}
}
