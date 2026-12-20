package hook

import (
	"errors"
	"testing"
)

func TestHookAddHandlerAndAdd(t *testing.T) {
	calls := ""

	h := Hook[*Event]{}

	h.BindFunc(func(e *Event) error { calls += "1"; return e.Next() })
	h.BindFunc(func(e *Event) error { calls += "2"; return e.Next() })
	h3Id := h.BindFunc(func(e *Event) error { calls += "3"; return e.Next() })
	h.Bind(&Handler[*Event]{
		Id:   h3Id, // should replace 3
		Func: func(e *Event) error { calls += "3'"; return e.Next() },
	})
	h.Bind(&Handler[*Event]{
		Func:     func(e *Event) error { calls += "4"; return e.Next() },
		Priority: -2,
	})
	h.Bind(&Handler[*Event]{
		Func:     func(e *Event) error { calls += "5"; return e.Next() },
		Priority: -1,
	})
	h.Bind(&Handler[*Event]{
		Func: func(e *Event) error { calls += "6"; return e.Next() },
	})
	h.Bind(&Handler[*Event]{
		Func: func(e *Event) error { calls += "7"; e.Next(); return errors.New("test") }, // error shouldn't stop the chain
	})

	h.Trigger(
		&Event{},
		func(e *Event) error { calls += "8"; return e.Next() },
		func(e *Event) error { calls += "9"; return nil }, // skip next
		func(e *Event) error { calls += "10"; return e.Next() },
	)

	if total := len(h.handlers); total != 7 {
		t.Fatalf("Expected %d handlers, found %d", 7, total)
	}

	expectedCalls := "45123'6789"

	if calls != expectedCalls {
		t.Fatalf("Expected calls sequence %q, got %q", expectedCalls, calls)
	}
}

func TestHookLength(t *testing.T) {
	h := Hook[*Event]{}

	if l := h.Length(); l != 0 {
		t.Fatalf("Expected 0 hook handlers, got %d", l)
	}

	h.BindFunc(func(e *Event) error { return e.Next() })
	h.BindFunc(func(e *Event) error { return e.Next() })

	if l := h.Length(); l != 2 {
		t.Fatalf("Expected 2 hook handlers, got %d", l)
	}
}

func TestHookHasApplicableHandlersExcludingPtrs(t *testing.T) {
	mainHook := &Hook[*mockTagsEvent]{}
	taggedAll := NewTaggedHook(mainHook)
	taggedPosts := NewTaggedHook(mainHook, "posts")
	taggedLogs := NewTaggedHook(mainHook, "_logs")

	if taggedAll.HasApplicableHandlersExcludingPtrs([]string{"_logs"}) {
		t.Fatal("Expected false for empty hook")
	}

	sysHandler := &Handler[*mockTagsEvent]{Id: "__pbCollectionSystemHook__", Func: func(e *mockTagsEvent) error { return e.Next() }}
	taggedAll.Bind(sysHandler)
	if taggedAll.HasApplicableHandlersExcludingPtrs([]string{"_logs"}, sysHandler) {
		t.Fatal("Expected false when only excluded system pointer is registered")
	}

	// Colliding string ID with a different Handler pointer must NOT be excluded.
	colliding := &Handler[*mockTagsEvent]{Id: "__pbCollectionSystemHook__", Func: func(e *mockTagsEvent) error { return e.Next() }}
	taggedAll.Bind(colliding)
	if !taggedAll.HasApplicableHandlersExcludingPtrs([]string{"_logs"}, sysHandler) {
		t.Fatal("Expected true when handler with colliding ID has different pointer")
	}
	taggedAll.Unbind(colliding.Id)

	// Re-bind sysHandler and test tag applicability.
	taggedAll.Bind(sysHandler)
	postsID := taggedPosts.BindFunc(func(e *mockTagsEvent) error { return e.Next() })
	if taggedAll.HasApplicableHandlersExcludingPtrs([]string{"_logs"}, sysHandler) {
		t.Fatal("Expected false when custom handler is tagged only for 'posts'")
	}

	logsID := taggedLogs.BindFunc(func(e *mockTagsEvent) error { return e.Next() })
	if !taggedAll.HasApplicableHandlersExcludingPtrs([]string{"_logs"}, sysHandler) {
		t.Fatal("Expected true when custom handler is tagged for '_logs'")
	}

	taggedLogs.Unbind(logsID)
	taggedPosts.Unbind(postsID)
}

func TestHookUnbind(t *testing.T) {
	h := Hook[*Event]{}

	calls := ""

	id0 := h.BindFunc(func(e *Event) error { calls += "0"; return e.Next() })
	id1 := h.BindFunc(func(e *Event) error { calls += "1"; return e.Next() })
	h.BindFunc(func(e *Event) error { calls += "2"; return e.Next() })
	h.Bind(&Handler[*Event]{
		Func: func(e *Event) error { calls += "3"; return e.Next() },
	})

	h.Unbind("missing") // should do nothing and not panic

	if total := len(h.handlers); total != 4 {
		t.Fatalf("Expected %d handlers, got %d", 4, total)
	}

	h.Unbind(id1, id0)

	if total := len(h.handlers); total != 2 {
		t.Fatalf("Expected %d handlers, got %d", 2, total)
	}

	err := h.Trigger(&Event{}, func(e *Event) error { calls += "4"; return e.Next() })
	if err != nil {
		t.Fatal(err)
	}

	expectedCalls := "234"

	if calls != expectedCalls {
		t.Fatalf("Expected calls sequence %q, got %q", expectedCalls, calls)
	}
}

func TestHookUnbindAll(t *testing.T) {
	h := Hook[*Event]{}

	h.UnbindAll() // should do nothing and not panic

	h.BindFunc(func(e *Event) error { return nil })
	h.BindFunc(func(e *Event) error { return nil })

	if total := len(h.handlers); total != 2 {
		t.Fatalf("Expected %d handlers before UnbindAll, found %d", 2, total)
	}

	h.UnbindAll()

	if total := len(h.handlers); total != 0 {
		t.Fatalf("Expected no handlers after UnbindAll, found %d", total)
	}
}

func TestHookTriggerErrorPropagation(t *testing.T) {
	err := errors.New("test")

	scenarios := []struct {
		name          string
		handlers      []func(*Event) error
		expectedError error
	}{
		{
			"without error",
			[]func(*Event) error{
				func(e *Event) error { return e.Next() },
				func(e *Event) error { return e.Next() },
			},
			nil,
		},
		{
			"with error",
			[]func(*Event) error{
				func(e *Event) error { return e.Next() },
				func(e *Event) error { e.Next(); return err },
				func(e *Event) error { return e.Next() },
			},
			err,
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			h := Hook[*Event]{}
			for _, handler := range s.handlers {
				h.BindFunc(handler)
			}
			result := h.Trigger(&Event{})
			if result != s.expectedError {
				t.Fatalf("Expected %v, got %v", s.expectedError, result)
			}
		})
	}
}

func TestHookTriggerMutationSnapshotAndAllocations(t *testing.T) {
	t.Run("snapshot on Bind and Unbind during Trigger", func(t *testing.T) {
		h := Hook[*Event]{}
		calls := ""
		var id2 string
		h.BindFunc(func(e *Event) error {
			calls += "1"
			h.Unbind(id2)
			h.BindFunc(func(e *Event) error { calls += "3"; return e.Next() })
			return e.Next()
		})
		id2 = h.BindFunc(func(e *Event) error { calls += "2"; return e.Next() })

		if err := h.Trigger(&Event{}); err != nil {
			t.Fatal(err)
		}
		if calls != "12" {
			t.Fatalf("Expected first trigger calls %q, got %q", "12", calls)
		}

		calls = ""
		if err := h.Trigger(&Event{}); err != nil {
			t.Fatal(err)
		}
		if calls != "13" {
			t.Fatalf("Expected second trigger calls %q, got %q", "13", calls)
		}
	})

	t.Run("double Next matches previous advancement", func(t *testing.T) {
		h := Hook[*Event]{}
		calls := ""
		h.BindFunc(func(e *Event) error {
			calls += "1"
			_ = e.Next()
			return e.Next()
		})
		h.BindFunc(func(e *Event) error { calls += "2"; return nil })
		h.BindFunc(func(e *Event) error { calls += "3"; return e.Next() })

		if err := h.Trigger(&Event{}); err != nil {
			t.Fatal(err)
		}
		if calls != "123" {
			t.Fatalf("Expected calls %q, got %q", "123", calls)
		}
	})

	t.Run("constant allocations independent of handler count", func(t *testing.T) {
		empty := Hook[*Event]{}
		ev := &Event{}
		noop := func(e *Event) error { return e.Next() }

		if allocs := testing.AllocsPerRun(100, func() { _ = empty.Trigger(ev) }); allocs != 0 {
			t.Fatalf("Expected 0 allocs for empty hook, got %v", allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { _ = empty.Trigger(ev, noop) }); allocs != 0 {
			t.Fatalf("Expected 0 allocs for single one-off handler, got %v", allocs)
		}

		single := Hook[*Event]{}
		single.BindFunc(noop)
		if allocs := testing.AllocsPerRun(100, func() { _ = single.Trigger(ev) }); allocs != 0 {
			t.Fatalf("Expected 0 allocs for single bound handler, got %v", allocs)
		}

		many := Hook[*Event]{}
		for range 8 {
			many.BindFunc(noop)
		}
		if allocs := testing.AllocsPerRun(100, func() { _ = many.Trigger(ev, noop) }); allocs > 2 {
			t.Fatalf("Expected <=2 allocs for 8 bound + 1 one-off handler, got %v", allocs)
		}
	})
}
