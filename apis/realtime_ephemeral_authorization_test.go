package apis

import (
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Only identity lookup is substituted: dispatch and its final delivery
// authorization are the production path. An infrastructure error is distinct
// from a policy denial and must stop the affected stream.
type ephemeralLookupApp struct {
	core.App
	current *core.Record
	failure error
}

func (a *ephemeralLookupApp) FindRecordById(any, string, ...func(*dbx.SelectQuery) error) (*core.Record, error) {
	return a.current, a.failure
}

func TestRealtimeEphemeralRequiresCurrentAuthorization(t *testing.T) {
	for _, mode := range []string{"guest", "valid", "rotated", "database_error"} {
		t.Run(mode, func(t *testing.T) {
			col := core.NewAuthCollection("users")
			stored := core.NewRecord(col)
			stored.Id = "ephemeral_user1"
			stored.SetTokenKey("original_generation")
			current := stored.Clone()
			app := &ephemeralLookupApp{App: core.NewBaseApp(core.BaseAppConfig{}), current: current}
			client := subscriptions.NewDefaultClient()
			client.Subscribe("broadcast:private")
			if mode != "guest" {
				client.Set(RealtimeClientAuthKey, stored)
			}
			if mode == "rotated" {
				current.SetTokenKey("new_generation")
			}
			if mode == "database_error" {
				app.failure = errors.New("backend connection terminated")
			}
			app.SubscriptionsBroker().Register(client)
			defer app.SubscriptionsBroker().Unregister(client.Id())
			dispatchEphemeral(app, ephemeralEnvelope{Kind: "broadcast", Channel: "private", Data: []byte(`{"event":"secret"}`)})
			select {
			case msg, open := <-client.Channel():
				if open && mode != "valid" {
					t.Fatalf("%s received protected event: %s", mode, msg.Data)
				}
				if !open && mode == "valid" {
					t.Fatal("valid stream discarded")
				}
			default:
				if mode == "valid" {
					t.Fatal("valid subscriber received no event")
				}
			}
			if mode == "database_error" && !client.IsDiscarded() {
				t.Fatal("database error left an uncertain stream open")
			}
		})
	}
}
