package syncjournal

import (
	"errors"
	"slices"
	"unicode/utf8"
)

var ErrVisibilityReset = errors.New("sync visibility changed; resynchronization required")

// Visibility is a server-held, bounded manifest of a complete authorized
// identifier set. Never construct it from client-supplied IDs or raw journal
// rows. Persist/acknowledge it only after the corresponding response succeeds.
// The prototype deliberately has no serialization or public endpoint.
type Visibility struct {
	scope    CursorScope
	snapshot string
	ids      []string
}

// NewVisibility accepts the output of a trusted authorization reader, not
// an authorization decision from a client. Ownership of the slice is copied.
func NewVisibility(scope CursorScope, snapshot string, ids []string) (Visibility, error) {
	if _, err := cursorAAD(scope); err != nil {
		return Visibility{}, err
	}
	if _, _, ok := snapshotBounds(snapshot); !ok || len(ids) > MaxBaselineIDs {
		return Visibility{}, ErrBaselineLimit
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > 256 || !utf8.ValidString(id) || seen[id] {
			return Visibility{}, ErrBaselineLimit
		}
		seen[id] = true
	}
	copied := slices.Clone(ids)
	slices.Sort(copied)
	return Visibility{scope: scope, snapshot: snapshot, ids: copied}, nil
}

func (v Visibility) Scope() CursorScope {
	return v.scope
}

func (v Visibility) Snapshot() string {
	return v.snapshot
}

// IDs is an internal authorized identifier set, not an enriched record body.
func (v Visibility) IDs() []string {
	return slices.Clone(v.ids)
}

// VisibilityDelta contains the entire current visible identifier set and
// only removal IDs previously known to this same scope. Removed does not
// distinguish deletion, tenant transfer or a loss of row-level permission.
type VisibilityDelta struct {
	Visible []string
	Removed []string
}

// ReconcileVisibility is intentionally conservative: reevaluate the full
// bounded visible set instead of trusting historic deletion snapshots or
// assuming that a row's own journal entry captures all policy dependencies.
// A changed scope fails closed without disclosing either manifest.
func ReconcileVisibility(previous, current Visibility) (VisibilityDelta, error) {
	if previous.snapshot == "" || current.snapshot == "" || previous.scope != current.scope {
		return VisibilityDelta{}, ErrVisibilityReset
	}
	oldMin, oldMax, oldOK := snapshotBounds(previous.snapshot)
	newMin, newMax, newOK := snapshotBounds(current.snapshot)
	if !oldOK || !newOK || newMin < oldMin || newMax < oldMax {
		return VisibilityDelta{}, ErrVisibilityReset
	}
	present := make(map[string]bool, len(current.ids))
	for _, id := range current.ids {
		present[id] = true
	}
	delta := VisibilityDelta{Visible: slices.Clone(current.ids), Removed: make([]string, 0)}
	for _, id := range previous.ids {
		if !present[id] {
			delta.Removed = append(delta.Removed, id)
		}
	}
	return delta, nil
}
