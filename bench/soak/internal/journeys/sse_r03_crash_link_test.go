package journeys

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
)

// R03: a crashed connection may be linked to a state-only invalidation only by
// the cursor its own last parsed application frame established. A connection
// that only inherited its cursor (PG18 6bd3909c: PB_CONNECT, zero receipts)
// gets no link and therefore no state-recovery adjudication of its own.
func TestR03HistoryCursorDigestRequiresOwnApplicationReceipt(t *testing.T) {
	const cursor = "1796883187859_j.rt.rpqbkdsob65r4n2c59qilrlk"
	own := recovery.ConnectionBundle{
		ClientRequestedCursor: "1796883174645_j.rt.tp807zyw4sgy5qkudpagoaqe",
		ClientCommittedCursor: cursor,
		Client: []recovery.ClientFrame{
			{SSEID: "client", Name: "PB_CONNECT"},
			{SSEID: cursor, Name: "soak_items", RecordID: "rec", Action: "update"},
		},
	}
	if historyCursorDigest(own) == "" {
		t.Fatal("negative control: a receipt-backed crash cursor must be linkable")
	}
	cases := map[string]func(*recovery.ConnectionBundle){
		"inherited cursor without receipt": func(b *recovery.ConnectionBundle) {
			b.ClientRequestedCursor, b.Client = cursor, b.Client[:1]
		},
		"last receipt is not the cursor": func(b *recovery.ConnectionBundle) { b.Client[1].SSEID = "1796883187860_j.rt.other" },
		"truncated capture":              func(b *recovery.ConnectionBundle) { b.Observation.Truncated = true },
		"planned close":                  func(b *recovery.ConnectionBundle) { b.PlannedClose = true },
		"missing cursor":                 func(b *recovery.ConnectionBundle) { b.ClientCommittedCursor = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			b := own
			b.Client = append([]recovery.ClientFrame(nil), own.Client...)
			mutate(&b)
			if got := historyCursorDigest(b); got != "" {
				t.Fatalf("unlinkable crash history was linked: %s", got)
			}
		})
	}
}
