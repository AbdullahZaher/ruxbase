package search

import (
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

func TestStringifyParamsCopyOnWrite(t *testing.T) {
	plain := dbx.Params{"a": "text", "b": nil, "c": []byte("raw")}
	if allocs := testing.AllocsPerRun(100, func() {
		out := stringifyParams(plain)
		if len(out) != 3 {
			t.Fatalf("unexpected len %d", len(out))
		}
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs for already-string params, got %v", allocs)
	}

	mixed := dbx.Params{"a": "text", "n": 42, "ok": true}
	out := stringifyParams(mixed)
	if out["n"] != "42" || out["ok"] != "true" || out["a"] != "text" {
		t.Fatalf("unexpected converted params: %#v", out)
	}
	if mixed["n"] != 42 || mixed["ok"] != true {
		t.Fatalf("input params map must not be mutated: %#v", mixed)
	}
}
