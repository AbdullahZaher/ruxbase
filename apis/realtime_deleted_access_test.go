package apis_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type deletedFixture struct {
	t   *testing.T
	app *tests.TestApp
}

func newDeletedFixture(t *testing.T) *deletedFixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	return &deletedFixture{t: t, app: app}
}

func (f *deletedFixture) collection(name string, fields ...core.Field) *core.Collection {
	f.t.Helper()
	c := core.NewBaseCollection(name)
	c.Fields.Add(fields...)
	f.save(c)
	return c
}

func (f *deletedFixture) record(c *core.Collection, data map[string]any) *core.Record {
	f.t.Helper()
	r := core.NewRecord(c)
	r.Load(data)
	f.save(r)
	return r
}

func (f *deletedFixture) save(m core.Model) {
	f.t.Helper()
	if err := f.app.Save(m); err != nil {
		f.t.Fatal(err)
	}
}

// snapshot returns the captured row of a deleted record.
func (f *deletedFixture) snapshot(r *core.Record) string {
	f.t.Helper()
	var s string
	err := f.app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE op='delete' AND record_id='" + r.Id + "'").Row(&s)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *deletedFixture) assertNotPermitted(r *core.Record, rule string) {
	f.t.Helper()
	info := &core.RequestInfo{Query: map[string]string{}, Headers: map[string]string{}}
	allowed, err := apis.RealtimeCheckDeletedAccess(f.app, r, f.snapshot(r), info, &rule)
	if allowed {
		f.t.Errorf("%q: the deleted record must not be permitted (%v)", rule, err)
	}
}

func relation(name string, target *core.Collection, cascade bool) *core.RelationField {
	return &core.RelationField{Name: name, CollectionId: target.Id, MaxSelect: 1, CascadeDelete: cascade}
}

// The same delete unsets a relation deeper in the path of the rule.
func TestRealtimeDeletedNestedRelation(t *testing.T) {
	f := newDeletedFixture(t)
	projects := f.collection("nest_projects", &core.BoolField{Name: "hidden"})
	categories := f.collection("nest_categories", relation("project", projects, false))
	posts := f.collection("nest_posts", relation("category", categories, false), relation("owner", projects, true))
	project := f.record(projects, map[string]any{"hidden": true})
	category := f.record(categories, map[string]any{"project": project.Id})
	post := f.record(posts, map[string]any{"category": category.Id, "owner": project.Id})
	if err := f.app.Delete(project); err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(post, "category.project.hidden != true")
}

// The same delete removes the row that a back relation of a survivor reads.
func TestRealtimeDeletedSecondHopBackRelation(t *testing.T) {
	f := newDeletedFixture(t)
	authors := f.collection("hop_authors")
	posts := f.collection("hop_posts", relation("author", authors, false))
	author := f.record(authors, nil)
	post := f.record(posts, map[string]any{"author": author.Id})
	bans := f.collection("hop_bans", relation("author", authors, false), relation("post", posts, true))
	f.record(bans, map[string]any{"author": author.Id, "post": post.Id})
	if err := f.app.Delete(post); err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(post, "author.hop_bans_via_author.id = ''")
}

// The same delete removes the row that a negative @collection condition reads.
func TestRealtimeDeletedNegativeCollectionRule(t *testing.T) {
	f := newDeletedFixture(t)
	posts := f.collection("neg_posts")
	blocks := f.collection("neg_blocks", relation("post", posts, true))
	post := f.record(posts, nil)
	f.record(blocks, map[string]any{"post": post.Id})
	if err := f.app.Delete(post); err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(post, "@collection.neg_blocks:b.post != id")
}

// The same delete unsets a relation of the record before it removes it.
func TestRealtimeDeletedUnsetBeforeCapture(t *testing.T) {
	f := newDeletedFixture(t)
	parents := f.collection("unset_parents", &core.BoolField{Name: "hidden"})
	children := f.collection("unset_children", relation("post", parents, false), relation("owner", parents, true))
	parent := f.record(parents, map[string]any{"hidden": true})
	child := f.record(children, map[string]any{"post": parent.Id, "owner": parent.Id})
	if err := f.app.Delete(parent); err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(child, "post.hidden != true")
	f.assertNotPermitted(child, "post = ''")
}
