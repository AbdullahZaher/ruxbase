package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A record that the deleting transaction changes so that it passes the rule was
// never readable: it must not be delivered.
func TestRealtimeDeleteChangedToPassIsNotDelivered(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ name, rule string }{
		{"changed-to-pass", "visible = true"},
		{"unset-own-column", "post = ''"},
		{"unset-relation", "post.hidden != true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			if _, err := apis.NewRouter(app); err != nil {
				t.Fatal(err)
			}
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			parents := core.NewBaseCollection("zp")
			parents.Fields.Add(&core.BoolField{Name: "hidden"})
			must(app.Save(parents))
			col := core.NewBaseCollection("zc")
			col.ListRule, col.ViewRule = &c.rule, &c.rule
			col.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: "note"},
				&core.RelationField{Name: "post", CollectionId: parents.Id, MaxSelect: 1},
				&core.RelationField{Name: "owner", CollectionId: parents.Id, MaxSelect: 1, CascadeDelete: true})
			must(app.Save(col))
			p := core.NewRecord(parents)
			p.Set("hidden", true)
			must(app.Save(p))
			r := core.NewRecord(col)
			r.Set("visible", false)
			r.Set("note", "secret")
			r.Set("post", p.Id)
			r.Set("owner", p.Id)
			must(app.Save(r))
			client := subscriptions.NewDefaultClient()
			client.Subscribe("zc/*")
			app.SubscriptionsBroker().Register(client)
			if c.name == "changed-to-pass" {
				must(app.RunInTransaction(func(tx core.App) error {
					x, err := tx.FindRecordById(col, r.Id)
					if err != nil {
						return err
					}
					x.Set("visible", true)
					if err := tx.Save(x); err != nil {
						return err
					}
					return tx.Delete(x)
				}))
			} else {
				x, err := app.FindRecordById(parents, p.Id)
				must(err)
				must(app.Delete(x))
			}
			timeout := time.After(2 * time.Second)
			for {
				select {
				case m := <-client.Channel():
					if m.Name != "PB_RESYNC_REQUIRED" || strings.Contains(string(m.Data), r.Id) {
						t.Fatalf("hidden record delivered: %s %s", m.Name, m.Data)
					}
				case <-timeout:
					return
				}
			}
		})
	}
}
