package apis

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

const (
	realtimeJournalCursorMarker = "j."
	realtimeHookJournalIDPrefix = "rt."
)

const realtimeClientRecentJournalKey = "pbRealtimeRecentJournal"

// Replay and live producers share one bounded reservation per connection.
// Reservations only suppress overlap; they do not prove queue admission or receipt.
func realtimeQueueRecord(app core.App, client subscriptions.Client, msg *subscriptions.Message) bool {
	if _, exact := realtimeCursorJournalID(msg.Id); exact {
		if recent, _ := client.Get(realtimeClientRecentJournalKey).(*cluster.EventsDeduplicator); recent != nil {
			key := sha256.Sum256([]byte(msg.Id + "\x00" + msg.Name))
			if len(recent.Filter([]string{string(key[:])})) == 0 {
				return false
			}
		}
	}
	realtimeObserveEnqueue(app, client, msg)
	client.Send(*msg)
	return true
}

type realtimeJournalAnchor struct {
	Id      string    `db:"id"`
	Created time.Time `db:"created"`
}

// Keep the SSE timestamp_suffix format, but let replay resolve the full
// position from PostgreSQL rather than interpreting the prefix as a cutoff.
func (a realtimeJournalAnchor) cursor() string {
	return fmt.Sprintf("%d_%s%s", a.Created.UnixMilli(), realtimeJournalCursorMarker, a.Id)
}

// Preserve the old IDs when a legacy reconnect replays old journal rows.
func (a realtimeJournalAnchor) replayCursor(exact bool) string {
	if exact || strings.HasPrefix(a.Id, realtimeHookJournalIDPrefix) {
		return a.cursor()
	}
	return a.Id
}

// Best-effort delivery with no journal backing cannot advance a replay position.
func realtimeUnbackedCursor() string {
	return fmt.Sprintf("%d_%smissing.%s", time.Now().UnixMilli(), realtimeJournalCursorMarker, security.RandomString(10))
}

func realtimeCursorJournalID(cursor string) (string, bool) {
	_, suffix, _ := strings.Cut(cursor, "_")
	return strings.CutPrefix(suffix, realtimeJournalCursorMarker)
}

func (a realtimeJournalAnchor) after() dbx.Expression {
	return dbx.NewExp("([[created]], [[id]]) > ({:created}, {:journalID})", dbx.Params{"created": a.Created, "journalID": a.Id})
}
