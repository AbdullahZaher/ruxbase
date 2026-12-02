package hook

import "testing"

func TestEventNext(t *testing.T) {
	calls := 0

	e := Event{}

	if e.nextFunc() != nil {
		t.Fatalf("Expected nextFunc to be nil")
	}

	e.setNextFunc(func() error {
		calls++
		return nil
	})

	if e.nextFunc() == nil {
		t.Fatalf("Expected nextFunc to be non-nil")
	}

	e.Next()
	e.Next()

	if calls != 2 {
		t.Fatalf("Expected %d calls, got %d", 2, calls)
	}

	if e.Extra != nil {
		t.Fatalf("Expected nil Extra by default, got %v", e.Extra)
	}

	e.Extra = map[string]any{"key": "value"}
	if e.Extra["key"] != "value" {
		t.Fatalf("Expected Extra[key] to equal 'value', got %v", e.Extra["key"])
	}
}
