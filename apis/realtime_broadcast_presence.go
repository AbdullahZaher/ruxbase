package apis

import (
	"net/http"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/router"
)

// The experimental ephemeral routes are not mounted by the default router.
// Keep any explicit binding fail-closed until an authenticated tenant-scoped
// channel protocol (including ownership and cross-node revocation) is approved.
func bindRealtimeBroadcastPresence(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	sub := rg.Group("/realtime")
	sub.POST("/broadcast", realtimeEphemeralUnavailable)
	sub.POST("/presence", realtimeEphemeralUnavailable)
}

func realtimeEphemeralUnavailable(e *core.RequestEvent) error {
	return e.JSON(http.StatusServiceUnavailable, map[string]any{"message": "Experimental ephemeral realtime is unavailable."})
}

// Remove local state on disconnect, without publishing unscoped snapshots.
func realtimeCleanupClientPresence(app core.App, clientId string) {
	if app.Presence() != nil {
		app.Presence().UntrackSession(clientId)
	}
}
