package core_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

const relConcTimeout = 30 * time.Second

var errRelAbort = errors.New("abort")

type relFixture struct {
	t             *testing.T
	app           *tests.TestApp
	parent, child *core.Collection
}

type relKind struct {
	name                        string
	cascade, required, multiple bool
}

var relKinds = []relKind{
	{name: "cascade", cascade: true},
	{name: "required", required: true},
	{name: "optional"},
	{name: "cascade multiple", cascade: true, multiple: true},
	{name: "required multiple", required: true, multiple: true},
	{name: "optional multiple", multiple: true},
}

func newRelFixture(t *testing.T, kind relKind) *relFixture {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	f := &relFixture{t: t, app: app}

	f.parent = core.NewBaseCollection("rel_parents")
	f.parent.Fields.Add(&core.TextField{Name: "title"})
	f.save(f.parent)

	maxSelect := 1
	if kind.multiple {
		maxSelect = 5
	}
	f.child = core.NewBaseCollection("rel_children")
	f.child.Fields.Add(
		&core.TextField{Name: "title"},
		&core.RelationField{Name: "rel", CollectionId: f.parent.Id, CascadeDelete: kind.cascade, Required: kind.required, MaxSelect: maxSelect},
	)
	f.save(f.child)

	return f
}

func (f *relFixture) save(model core.Model) {
	f.t.Helper()
	if err := f.app.Save(model); err != nil {
		f.t.Fatal(err)
	}
}

func (f *relFixture) newParent() *core.Record {
	f.t.Helper()
	p := core.NewRecord(f.parent)
	f.save(p)
	return p
}

func (f *relFixture) newChild(parents ...string) *core.Record {
	f.t.Helper()
	c := core.NewRecord(f.child)
	c.Set("rel", parents)
	f.save(c)
	return c
}

func (f *relFixture) find(record *core.Record) *core.Record {
	f.t.Helper()
	found, err := f.app.FindRecordById(record.Collection().Name, record.Id)
	if err != nil {
		return nil
	}
	return found
}

func (f *relFixture) checkNoOrphans() {
	f.t.Helper()
	children, err := f.app.FindAllRecords(f.child)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, c := range children {
		for _, id := range c.GetStringSlice("rel") {
			if _, err := f.app.FindRecordById(f.parent, id); err != nil {
				f.t.Errorf("child %s references the missing parent %s", c.Id, id)
			}
		}
	}
}

func (f *relFixture) lockWaiters() int {
	var total int
	err := f.app.DB().NewQuery("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Row(&total)
	if err != nil {
		f.t.Error(err)
	}
	return total
}

// startBlocked starts op and returns once it completed or waits for a lock.
func (f *relFixture) startBlocked(op func() error) <-chan error {
	f.t.Helper()
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { done <- op() }()

	deadline := time.After(relConcTimeout)
	for {
		select {
		case err := <-done:
			result <- err
			return result
		case <-deadline:
			f.t.Fatal("the operation neither completed nor blocked")
		case <-time.After(10 * time.Millisecond):
			if f.lockWaiters() > 0 {
				go func() { result <- <-done }()
				return result
			}
		}
	}
}

func (f *relFixture) await(result <-chan error) error {
	f.t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(relConcTimeout):
		f.t.Fatal("timeout")
		return nil
	}
}

// hold runs first in a transaction, starts second while it is still open and
// then commits (or rollbacks) the transaction.
func (f *relFixture) hold(first func(txApp core.App) error, second func() error, rollback bool) (error, error) {
	f.t.Helper()
	var secondResult <-chan error
	firstErr := f.app.RunInTransaction(func(txApp core.App) error {
		if err := first(txApp); err != nil {
			return err
		}
		secondResult = f.startBlocked(second)
		if rollback {
			return errRelAbort
		}
		return nil
	})
	if errors.Is(firstErr, errRelAbort) {
		firstErr = nil
	}
	if secondResult == nil {
		return firstErr, nil
	}
	return firstErr, f.await(secondResult)
}

func TestRecordRelationConcurrentWriteAndDelete(t *testing.T) {
	for _, kind := range relKinds {
		for _, childOp := range []string{"create", "update"} {
			// child write first, then parent delete
			t.Run(kind.name+"/"+childOp+" then delete", func(t *testing.T) {
				f := newRelFixture(t, kind)
				parent := f.newParent()
				child := f.childWrite(childOp, parent.Id)

				writeErr, deleteErr := f.hold(
					func(txApp core.App) error { return txApp.Save(child) },
					func() error { return f.app.Delete(f.find(parent)) },
					false,
				)
				if writeErr != nil {
					t.Fatal(writeErr)
				}
				f.checkNoOrphans()

				stored := f.find(child)
				switch {
				case kind.required:
					if deleteErr == nil || stored == nil || f.find(parent) == nil {
						t.Fatalf("expected the delete to be rejected, got %v", deleteErr)
					}
				case kind.cascade:
					if deleteErr != nil || stored != nil {
						t.Fatalf("expected the child to be deleted, got %v %v", deleteErr, stored)
					}
				default:
					if deleteErr != nil || stored == nil || len(stored.GetStringSlice("rel")) != 0 {
						t.Fatalf("expected the reference to be removed, got %v %v", deleteErr, stored)
					}
				}
			})

			// parent delete first, then child write
			for _, rollback := range []bool{false, true} {
				name := kind.name + "/delete then " + childOp
				if rollback {
					name += " (rollback)"
				}
				t.Run(name, func(t *testing.T) {
					f := newRelFixture(t, kind)
					parent := f.newParent()
					child := f.childWrite(childOp, parent.Id)

					deleteErr, writeErr := f.hold(
						func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
						func() error { return f.app.Save(child) },
						rollback,
					)
					if deleteErr != nil {
						t.Fatal(deleteErr)
					}
					f.checkNoOrphans()

					if rollback {
						if writeErr != nil || f.find(parent) == nil {
							t.Fatalf("expected the write to succeed, got %v", writeErr)
						}
					} else if writeErr == nil {
						t.Fatal("expected the write to fail")
					}
				})
			}
		}
	}
}

// childWrite returns an unsaved create or update of a child referencing parentId.
func (f *relFixture) childWrite(op string, parentId string) *core.Record {
	f.t.Helper()
	child := core.NewRecord(f.child)
	if op == "update" {
		child = f.find(f.newChild(f.newParent().Id))
	}
	child.Set("rel", []string{parentId})
	return child
}

func TestRecordCascadeUnsetDuringChildUpdate(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		f := newRelFixture(t, relKind{multiple: multiple})
		parent := f.newParent()
		child := f.find(f.newChild(parent.Id))

		f.app.OnRecordUpdateExecute(f.child.Name).BindFunc(func(e *core.RecordEvent) error {
			if e.Record.GetString("title") == "new" {
				if err := f.app.Delete(f.find(parent)); err != nil {
					return err
				}
			}
			return e.Next()
		})

		child.IgnoreUnchangedFields(true)
		child.Set("title", "new")
		if err := f.app.Save(child); err != nil {
			t.Fatal(err)
		}

		stored := f.find(child)
		if stored.GetString("title") != "new" || len(stored.GetStringSlice("rel")) != 0 {
			t.Fatalf("multiple=%v: got title %q rel %v", multiple, stored.GetString("title"), stored.GetStringSlice("rel"))
		}
		if len(child.GetStringSlice("rel")) != 0 {
			t.Fatalf("multiple=%v: the saved record doesn't show the current rel %v", multiple, child.GetStringSlice("rel"))
		}
	}
}

func TestRecordCascadeOfTwoParentsKeepsBothRemovals(t *testing.T) {
	f := newRelFixture(t, relKind{multiple: true})
	p1, p2 := f.newParent(), f.newParent()
	child := f.newChild(p1.Id, p2.Id)

	err1, err2 := f.hold(
		func(txApp core.App) error { return txApp.Delete(f.find(p1)) },
		func() error { return f.app.Delete(f.find(p2)) },
		false,
	)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	f.checkNoOrphans()
	if rel := f.find(child).GetStringSlice("rel"); len(rel) != 0 {
		t.Fatalf("expected no references, got %v", rel)
	}
}

func TestRecordCrossLinkedConcurrentDeletes(t *testing.T) {
	for _, cascade := range []bool{false, true} {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Cleanup)

		col := core.NewBaseCollection("cross_links")
		col.Fields.Add(&core.TextField{Name: "title"})
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}
		col.Fields.Add(&core.RelationField{Name: "rel", CollectionId: col.Id, CascadeDelete: cascade, MaxSelect: 1})
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}

		for range 10 {
			a, b := core.NewRecord(col), core.NewRecord(col)
			for _, r := range []*core.Record{a, b} {
				if err := app.Save(r); err != nil {
					t.Fatal(err)
				}
			}
			a.Set("rel", b.Id)
			b.Set("rel", a.Id)
			for _, r := range []*core.Record{a, b} {
				if err := app.Save(r); err != nil {
					t.Fatal(err)
				}
			}

			done := make(chan struct{}, 2)
			for _, r := range []*core.Record{a, b} {
				go func() {
					// a detected deadlock or an already deleted record is acceptable
					if found, err := app.FindRecordById(col, r.Id); err == nil {
						_ = app.Delete(found)
					}
					done <- struct{}{}
				}()
			}
			for range 2 {
				select {
				case <-done:
				case <-time.After(relConcTimeout):
					t.Fatal("the deletes didn't finish")
				}
			}

			records, err := app.FindAllRecords(col)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, len(records))
			for i, r := range records {
				ids[i] = r.Id
			}
			for _, r := range records {
				if rel := r.GetString("rel"); rel != "" && !slices.Contains(ids, rel) {
					t.Fatalf("cascade=%v: orphaned reference %s", cascade, rel)
				}
			}
		}
	}
}

func TestRecordParentUpdateDoesNotBlockChildInsert(t *testing.T) {
	for _, tenantScoped := range []bool{false, true} {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Cleanup)

		parent := core.NewBaseCollection("rel_parents")
		parent.Fields.Add(&core.TextField{Name: "title"})
		var tenantId string
		if tenantScoped {
			tenant, err := app.CreateTenant("Relations", "relations")
			if err != nil {
				t.Fatal(err)
			}
			tenantId = tenant.Id
			parent.TenantScoped = true
			parent.ListRule = types.Pointer("")
			parent.Fields.Add(&core.TextField{Name: core.TenantIdField})
		}
		if err := app.Save(parent); err != nil {
			t.Fatal(err)
		}
		child := core.NewBaseCollection("rel_children")
		child.Fields.Add(&core.RelationField{Name: "rel", CollectionId: parent.Id, MaxSelect: 1})
		if err := app.Save(child); err != nil {
			t.Fatal(err)
		}

		if tenantScoped {
			var triggers int
			err := app.DB().NewQuery("SELECT count(*) FROM pg_trigger WHERE tgname='ruxbase_tenant_guard' AND tgrelid='rel_parents'::regclass").Row(&triggers)
			if err != nil || triggers != 1 {
				t.Fatalf("expected the tenant guard trigger, got %d (%v)", triggers, err)
			}
		}

		p := core.NewRecord(parent)
		if tenantId != "" {
			p.Set(core.TenantIdField, tenantId)
		}
		if err := app.Save(p); err != nil {
			t.Fatal(err)
		}
		stored, err := app.FindRecordById(parent, p.Id)
		if err != nil {
			t.Fatal(err)
		}

		err = app.RunInTransaction(func(txApp core.App) error {
			stored.Set("title", "updated")
			if err := txApp.Save(stored); err != nil {
				return err
			}
			done := make(chan error, 1)
			go func() {
				c := core.NewRecord(child)
				c.Set("rel", p.Id)
				done <- app.Save(c)
			}()
			select {
			case err := <-done:
				return err
			case <-time.After(5 * time.Second):
				defer func() { go func() { <-done }() }()
				return errors.New("the child insert is blocked by the parent update")
			}
		})
		if err != nil {
			t.Fatalf("tenantScoped=%v: %v", tenantScoped, err)
		}
	}
}
