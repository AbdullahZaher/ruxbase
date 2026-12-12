package apis

import (
	"crypto/sha256"
	"fmt"
	"strconv"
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
	var recent *cluster.EventsDeduplicator
	var reservation []string
	if _, exact := realtimeCursorJournalID(msg.Id); exact {
		if recent, _ = client.Get(realtimeClientRecentJournalKey).(*cluster.EventsDeduplicator); recent != nil {
			key := sha256.Sum256([]byte(msg.Id + "\x00" + msg.Name))
			reservation = []string{string(key[:])}
			if len(recent.Filter(reservation)) == 0 {
				return false
			}
		}
	}
	observe, seq := realtimeObserveQueueAttempt(app, client, msg)
	var accepted bool
	if sender, ok := client.(*subscriptions.DefaultClient); ok {
		accepted = sender.TrySend(*msg)
		if accepted && observe != nil {
			observe.admitted(client.Id(), seq)
		}
	} else {
		// A wrapper can override Send while inheriting TrySend. Keep its Send contract.
		client.Send(*msg)
		accepted = !client.IsDiscarded()
	}
	if !accepted && recent != nil {
		recent.Forget(reservation)
	}
	return accepted
}

type realtimeJournalAnchor struct {
	Id      string    `db:"id"`
	Created time.Time `db:"created"`
	// Xid is the decimal PostgreSQL xid8 of the inserting transaction ("" when unknown).
	Xid string `db:"xid_text"`
}

// Use a distinct alias for the projection so ORDER BY commit_xid sorts xid8, not text.
var realtimeJournalColumns = []string{"id", "created", "commit_xid::text AS [[xid_text]]"}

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

// realtimeJournalKey is the total order of the journal: commit visibility
// (xid8), then statement time, then id in byte order. The id collation is
// pinned to "C" so SQL and Go agree on the order.
type realtimeJournalKey struct {
	Xid     uint64
	Created time.Time
	Id      string
}

func realtimeParseXid(v string) uint64 {
	x, _ := strconv.ParseUint(v, 10, 64)
	return x
}

func (a realtimeJournalAnchor) key() realtimeJournalKey {
	xid, _ := strconv.ParseUint(a.Xid, 10, 64)
	return realtimeJournalKey{Xid: xid, Created: a.Created, Id: a.Id}
}

// after reports whether k sorts strictly after o.
func (k realtimeJournalKey) after(o realtimeJournalKey) bool {
	if k.Xid != o.Xid {
		return k.Xid > o.Xid
	}
	if !k.Created.Equal(o.Created) {
		return k.Created.After(o.Created)
	}
	return k.Id > o.Id
}

const realtimeJournalKeySQL = `([[commit_xid]], [[created]], [[id]] COLLATE "C")`

var realtimeJournalOrder = []string{"commit_xid ASC", "created ASC", `id COLLATE "C" ASC`}

func (k realtimeJournalKey) params() dbx.Params {
	return dbx.Params{"kx": strconv.FormatUint(k.Xid, 10), "kc": k.Created.UTC(), "ki": k.Id}
}

// gt and lte compare a row with the key in SQL.
func (k realtimeJournalKey) gt() dbx.Expression {
	return dbx.NewExp(realtimeJournalKeySQL+" > ({:kx}::text::xid8, {:kc}, {:ki})", k.params())
}

// lte uses its own parameter names so it can be combined with gt in one query.
func (k realtimeJournalKey) lte() dbx.Expression {
	return dbx.NewExp(realtimeJournalKeySQL+" <= ({:ux}::text::xid8, {:uc}, {:ui})",
		dbx.Params{"ux": strconv.FormatUint(k.Xid, 10), "uc": k.Created.UTC(), "ui": k.Id})
}

func (a realtimeJournalAnchor) after() dbx.Expression { return a.key().gt() }
