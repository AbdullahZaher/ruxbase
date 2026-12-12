package syncjournal

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func cursorFixture(t *testing.T) (*CursorCodec, CursorScope, CursorState, time.Time) {
	t.Helper()
	codec, err := NewCursorCodec(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1800000000, 0).UTC()
	scope := CursorScope{
		Generation: "database-generation-1", Principal: "user-1",
		Tenant: "tenant-1", Collection: "collection-1", PolicyRevision: "revision-1",
	}
	state := CursorState{Lower: "100:103:100,102", ExpiresAt: now.Add(MaxCursorLifetime).Unix()}
	return codec, scope, state, now
}

func TestSyncCursorScopeAndTamper(t *testing.T) {
	codec, scope, state, now := cursorFixture(t)
	token, err := codec.Seal(scope, state, now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := codec.Open(scope, token, now)
	if err != nil || got != state {
		t.Fatalf("cursor round trip failed: %+v %v", got, err)
	}
	other, err := codec.Seal(scope, state, now)
	if err != nil || other == token {
		t.Fatal("cursor encryption did not use a fresh nonce")
	}
	for _, altered := range []CursorScope{
		{Generation: "database-generation-2", Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: "user-2", Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: "tenant-2", Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: "collection-2", PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: "revision-2"},
	} {
		if _, err := codec.Open(altered, token, now); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal("cursor accepted under a different scope")
		}
	}
	changed := []byte(token)
	i := len(changed) / 2
	if changed[i] == 'A' {
		changed[i] = 'B'
	} else {
		changed[i] = 'A'
	}
	for _, malformed := range []string{
		string(changed), "v2." + strings.TrimPrefix(token, cursorPrefix),
		token + "\n", strings.Repeat("a", MaxCursorBytes+1), cursorPrefix,
	} {
		if _, err := codec.Open(scope, malformed, now); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal("altered or malformed cursor accepted")
		}
	}
	wrongKey, err := NewCursorCodec(bytes.Repeat([]byte{0x22}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrongKey.Open(scope, token, now); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal("cursor authenticated using wrong key")
	}
	if _, err := codec.Open(scope, token, now.Add(MaxCursorLifetime)); !errors.Is(err, ErrExpiredCursor) {
		t.Fatal("expired cursor accepted")
	}
	if _, err := NewCursorCodec([]byte("weak")); err == nil {
		t.Fatal("invalid key length accepted")
	}
}

func TestSyncCursorWindowLifecycle(t *testing.T) {
	codec, scope, state, now := cursorFixture(t)
	window, err := state.BeginWindow("100:106:100")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := window.BeginWindow("106:107:"); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal("active window boundary was replaced")
	}
	first := Page{
		More: true,
		Changes: []Change{
			{TransactionID: "103", Sequence: 10, RecordID: "first", Operation: "update"},
		},
		Next: Position{TransactionID: "103", Sequence: 10},
	}
	next, err := window.Advance(first)
	if err != nil || next.Lower != window.Lower || next.Upper != window.Upper ||
		next.After != first.Next || next.ExpiresAt != state.ExpiresAt {
		t.Fatalf("page advancement changed fixed window: %+v %v", next, err)
	}
	if _, err := next.Advance(first); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal("non-advancing continuation accepted")
	}
	if _, err := window.Advance(Page{More: true}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal("empty nonfinal page accepted")
	}
	token, err := codec.Seal(scope, next, now)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := codec.Open(scope, token, now.Add(time.Minute))
	if err != nil || resumed != next {
		t.Fatalf("window resume failed: %+v %v", resumed, err)
	}
	final, err := resumed.Advance(Page{})
	if err != nil || final.Lower != window.Upper || final.Upper != "" ||
		final.After != (Position{}) || final.ExpiresAt != state.ExpiresAt {
		t.Fatalf("final checkpoint incorrect: %+v %v", final, err)
	}
	if _, err := final.Advance(Page{}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal("checkpoint incorrectly advanced as a page")
	}
}

func TestSyncCursorBounds(t *testing.T) {
	codec, scope, state, now := cursorFixture(t)
	for _, lower := range []string{"", "0:3:", "105:103:", "100:103:103", "100:103:100,100", "100:103:abc", strings.Repeat("1", MaxSnapshotBytes+1)} {
		bad := state
		bad.Lower = lower
		if _, err := codec.Seal(scope, bad, now); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal("invalid snapshot accepted")
		}
	}
	for _, bad := range []CursorState{
		{Lower: state.Lower, Upper: "99:102:", ExpiresAt: state.ExpiresAt},
		{Lower: state.Lower, After: Position{TransactionID: "101", Sequence: 1}, ExpiresAt: state.ExpiresAt},
		{Lower: state.Lower, Upper: "100:106:100", After: Position{TransactionID: "106", Sequence: 1}, ExpiresAt: state.ExpiresAt},
		{Lower: state.Lower, ExpiresAt: now.Add(MaxCursorLifetime + time.Second).Unix()},
	} {
		if _, err := codec.Seal(scope, bad, now); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal("invalid state accepted")
		}
	}
}
