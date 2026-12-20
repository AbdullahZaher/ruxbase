package hook

import (
	"slices"
	"strconv"
	"sync"
	"testing"
)

func TestHookTriggerReentrancy(t *testing.T) {
	h := Hook[*Event]{}
	var calls []string
	depth := 0
	h.BindFunc(func(e *Event) error {
		level := strconv.Itoa(depth)
		calls = append(calls, "a"+level)
		if depth < 2 {
			depth++
			if err := h.Trigger(&Event{}); err != nil {
				return err
			}
		}
		return e.Next()
	})
	h.BindFunc(func(e *Event) error {
		calls = append(calls, "b")
		return e.Next()
	})

	if err := h.Trigger(&Event{}, func(e *Event) error {
		calls = append(calls, "oneOff")
		return e.Next()
	}); err != nil {
		t.Fatal(err)
	}

	// the nested triggers run fully (without the outer one-off handler)
	// before the outer chain continues
	expected := []string{"a0", "a1", "a2", "b", "b", "b", "oneOff"}
	if !slices.Equal(calls, expected) {
		t.Fatalf("Expected calls %v, got %v", expected, calls)
	}
}

// Run with -race: every Trigger must see a consistent handlers snapshot.
func TestHookConcurrentBindUnbindTrigger(t *testing.T) {
	const workers, iterations = 8, 200

	h := Hook[*Event]{}
	for _, id := range []string{"first", "last"} {
		h.Bind(&Handler[*Event]{Id: id, Func: func(e *Event) error { return e.Next() }})
	}

	var wg sync.WaitGroup
	for worker := range workers {
		id := "worker" + strconv.Itoa(worker)

		wg.Go(func() {
			for range iterations {
				h.Bind(&Handler[*Event]{Id: id, Priority: -1, Func: func(e *Event) error { return e.Next() }})
				h.Unbind(id)
			}
		})

		wg.Go(func() {
			for range iterations {
				reached := false
				err := h.Trigger(&Event{}, func(e *Event) error {
					reached = true
					return e.Next()
				})
				if err != nil || !reached {
					t.Errorf("Expected the chain to complete, got reached=%v err=%v", reached, err)
					return
				}
			}
		})
	}
	wg.Wait()

	if total := h.Length(); total != 2 {
		t.Fatalf("Expected 2 remaining handlers, got %d", total)
	}
}
