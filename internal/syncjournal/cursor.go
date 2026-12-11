package syncjournal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	cursorPrefix      = "v1."
	MaxCursorBytes    = 16 * 1024
	MaxSnapshotBytes  = 4096
	MaxCursorLifetime = 15 * time.Minute
)

var (
	ErrInvalidCursor = errors.New("invalid sync cursor")
	ErrExpiredCursor = errors.New("sync cursor expired; resynchronization required")
)

// CursorScope must be derived by the server from authenticated and authorized
// state, never from client-supplied scope claims. Generation must change on
// restore, retention invalidation or capture replacement. PolicyRevision must
// cover authorization changes; managing these values is a separate concern.
type CursorScope struct {
	Generation     string
	Principal      string
	Tenant         string
	Collection     string
	PolicyRevision string
}

// CursorState is either a completed checkpoint (Upper empty) or an in-flight
// fixed window. Position is only meaningful within that window.
type CursorState struct {
	Lower     string   `json:"lower"`
	Upper     string   `json:"upper,omitempty"`
	After     Position `json:"after"`
	ExpiresAt int64    `json:"exp"`
}

// CursorCodec is an internal authenticated-encryption primitive. It does not
// authenticate users, authorize rows, manage keys or expose an HTTP route.
type CursorCodec struct {
	aead cipher.AEAD
}

// NewCursorCodec requires a dedicated high-entropy 256-bit key supplied by the
// trusted deployment. Do not derive it from passwords or tenant identifiers.
func NewCursorCodec(key []byte) (*CursorCodec, error) {
	if len(key) != 32 {
		return nil, errors.New("sync cursor requires a 256-bit key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &CursorCodec{aead: aead}, nil
}

func cursorAAD(scope CursorScope) ([]byte, error) {
	if scope.Generation == "" || scope.Principal == "" || scope.Collection == "" || scope.PolicyRevision == "" {
		return nil, ErrInvalidCursor
	}
	for _, field := range []string{scope.Generation, scope.Principal, scope.Tenant, scope.Collection, scope.PolicyRevision} {
		if len(field) > 256 || !utf8.ValidString(field) {
			return nil, ErrInvalidCursor
		}
	}
	encoded, err := json.Marshal(scope)
	if err != nil {
		return nil, err
	}
	return append([]byte("ruxbase:syncjournal:cursor:v1:"), encoded...), nil
}

// Seal encrypts snapshots and authenticates the scope, version and expiration.
// Callers must preserve the original expiration throughout a paginated window.
func (c *CursorCodec) Seal(scope CursorScope, state CursorState, now time.Time) (string, error) {
	aad, err := cursorAAD(scope)
	if err != nil {
		return "", err
	}
	if err := state.validate(now); err != nil {
		return "", err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, payload, aad)
	token := cursorPrefix + base64.RawURLEncoding.EncodeToString(sealed)
	if len(token) > MaxCursorBytes {
		return "", ErrInvalidCursor
	}
	return token, nil
}

// Open rejects altered, oversized, unknown-version and wrong-scope cursors
// before using them in SQL. Expiration is reported only after authentication.
func (c *CursorCodec) Open(scope CursorScope, token string, now time.Time) (CursorState, error) {
	if len(token) > MaxCursorBytes || !strings.HasPrefix(token, cursorPrefix) {
		return CursorState{}, ErrInvalidCursor
	}
	aad, err := cursorAAD(scope)
	if err != nil {
		return CursorState{}, err
	}
	encoded := strings.TrimPrefix(token, cursorPrefix)
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(sealed) != encoded ||
		len(sealed) < c.aead.NonceSize()+c.aead.Overhead() {
		return CursorState{}, ErrInvalidCursor
	}
	nonce, ciphertext := sealed[:c.aead.NonceSize()], sealed[c.aead.NonceSize():]
	payload, err := c.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return CursorState{}, ErrInvalidCursor
	}
	var state CursorState
	if err := json.Unmarshal(payload, &state); err != nil {
		return CursorState{}, ErrInvalidCursor
	}
	if err := state.validate(now); err != nil {
		return CursorState{}, err
	}
	return state, nil
}

func (s CursorState) validate(now time.Time) error {
	if err := s.validateWindow(); err != nil {
		return err
	}
	if s.ExpiresAt <= now.Unix() {
		return ErrExpiredCursor
	}
	if s.ExpiresAt > now.Add(MaxCursorLifetime).Unix() {
		return ErrInvalidCursor
	}
	return nil
}

func (s CursorState) validateWindow() error {
	lowerMin, lowerMax, ok := snapshotBounds(s.Lower)
	if !ok {
		return ErrInvalidCursor
	}
	if s.Upper == "" {
		if s.After != (Position{}) {
			return ErrInvalidCursor
		}
		return nil
	}
	upperMin, upperMax, ok := snapshotBounds(s.Upper)
	if !ok || upperMin < lowerMin || upperMax < lowerMax {
		return ErrInvalidCursor
	}
	if s.After != (Position{}) {
		xid, ok := parseXID(s.After.TransactionID)
		if !ok || xid < lowerMin || xid >= upperMax || s.After.Sequence <= 0 {
			return ErrInvalidCursor
		}
	}
	return nil
}

func parseXID(value string) (uint64, bool) {
	n, err := strconv.ParseUint(value, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatUint(n, 10) == value
}

// Bound snapshot size and validate its textual xid structure. This is not a
// proof of snapshot provenance or chronological visibility; snapshots must
// still be issued by the same trusted primary and generation.
func snapshotBounds(snapshot string) (uint64, uint64, bool) {
	if len(snapshot) == 0 || len(snapshot) > MaxSnapshotBytes {
		return 0, 0, false
	}
	parts := strings.Split(snapshot, ":")
	if len(parts) != 3 {
		return 0, 0, false
	}
	minimum, minOK := parseXID(parts[0])
	maximum, maxOK := parseXID(parts[1])
	if !minOK || !maxOK || minimum > maximum {
		return 0, 0, false
	}
	if parts[2] != "" {
		seen := make(map[uint64]bool)
		for _, item := range strings.Split(parts[2], ",") {
			xid, ok := parseXID(item)
			if !ok || xid < minimum || xid >= maximum || seen[xid] {
				return 0, 0, false
			}
			seen[xid] = true
		}
	}
	return minimum, maximum, true
}

// BeginWindow freezes the upper boundary; a subsequent page must not replace
// it. The caller obtains upper from the database, not a client.
func (s CursorState) BeginWindow(upper string) (CursorState, error) {
	if s.Upper != "" || s.After != (Position{}) || upper == "" {
		return CursorState{}, ErrInvalidCursor
	}
	s.Upper = upper
	if err := s.validateWindow(); err != nil {
		return CursorState{}, err
	}
	return s, nil
}

// Advance consumes a page returned by the trusted journal reader. Call it only
// after the application has successfully prepared the authorized response.
// The upper snapshot becomes a checkpoint only when no pages remain.
func (s CursorState) Advance(page Page) (CursorState, error) {
	if s.Upper == "" {
		return CursorState{}, ErrInvalidCursor
	}
	if err := s.validateWindow(); err != nil {
		return CursorState{}, err
	}
	if !page.More {
		s.Lower, s.Upper, s.After = s.Upper, "", Position{}
		return s, nil
	}
	if len(page.Changes) == 0 || len(page.Changes) > MaxPageSize {
		return CursorState{}, ErrInvalidCursor
	}
	last := page.Changes[len(page.Changes)-1]
	if page.Next != (Position{TransactionID: last.TransactionID, Sequence: last.Sequence}) {
		return CursorState{}, ErrInvalidCursor
	}
	oldXID, _ := parseXID(s.After.TransactionID)
	newXID, ok := parseXID(page.Next.TransactionID)
	if !ok || newXID < oldXID || (newXID == oldXID && page.Next.Sequence <= s.After.Sequence) {
		return CursorState{}, ErrInvalidCursor
	}
	s.After = page.Next
	if err := s.validateWindow(); err != nil {
		return CursorState{}, err
	}
	return s, nil
}
