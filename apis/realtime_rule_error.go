package apis

import (
	"log/slog"
	"strings"

	"github.com/AbdullahZaher/ruxbase/core"
)

// realtimeClientValueRuleError reports a value or type error of a collection
// rule that reads values the subscriber sends. Such an error is specific to that
// subscriber, so it denies the event without recording a collection-wide replay
// gap that any client could use to make all others resynchronize.
func realtimeClientValueRuleError(app core.App, accessRule *string, err error) bool {
	if accessRule == nil || !realtimeFilterEvaluationError(err) {
		return false
	}
	if !strings.Contains(*accessRule, "@request.query") && !strings.Contains(*accessRule, "@request.headers") {
		return false
	}

	app.Cluster().WarnLimited(
		"realtimeRuleValueError",
		"A collection rule could not be evaluated with the subscriber's request values, so the event is not sent to it",
		slog.String("error", err.Error()),
	)

	return true
}
