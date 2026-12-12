package apis

// Qualification-only append journal. A valid prefix is not a proof of a
// normal connection close, a successful write, or a complete campaign.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
)

const (
	realtimeArchiveMaxBytes  = 64 << 20
	realtimeArchiveMaxRecord = 2 << 20
)

type realtimeArchiveRecord struct {
	Version  int             `json:"version"`
	Sequence uint64          `json:"sequence"`
	Previous string          `json:"previous"`
	Kind     string          `json:"kind"`
	ClientID string          `json:"clientId,omitempty"`
	Data     json.RawMessage `json:"data"`
}

type realtimeArchiveEnvelope struct {
	Record realtimeArchiveRecord `json:"record"`
	SHA256 string                `json:"sha256"`
}

// Owned exclusively by RealtimeObserver.mu. The caller supplies a private,
// pre-existing external directory; this never reopens or overwrites a prior
// process archive. Sync makes successful appends survive process termination
// on that mounted filesystem; no host/power-loss guarantee is claimed.
type realtimeObserverArchive struct {
	file     *os.File
	limit    int64
	bytes    int64
	sequence uint64
	previous string
	failed   error
}

func openRealtimeObserverArchive(dir string, limit int64) (*realtimeObserverArchive, error) {
	if dir == "" || limit <= 0 || limit > realtimeArchiveMaxBytes {
		return nil, errors.New("invalid qualification archive configuration")
	}
	f, err := os.CreateTemp(dir, "realtime-observation-*.jsonl")
	if err != nil {
		return nil, err
	}
	a := &realtimeObserverArchive{file: f, limit: limit}
	if err := a.append("archive_start", "", nil); err != nil {
		_ = f.Close()
		return nil, err
	}
	return a, nil
}

func (a *realtimeObserverArchive) append(kind, clientID string, data any) error {
	if a.failed != nil {
		return a.failed
	}
	fail := func(err error) error {
		a.failed = err
		return err
	}
	if a.file == nil || kind == "" {
		return fail(errors.New("qualification archive unavailable"))
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fail(err)
	}
	record := realtimeArchiveRecord{
		Version: 1, Sequence: a.sequence + 1, Previous: a.previous,
		Kind: kind, ClientID: clientID, Data: raw,
	}
	canonical, err := json.Marshal(record)
	if err != nil {
		return fail(err)
	}
	sum := sha256.Sum256(canonical)
	hash := hex.EncodeToString(sum[:])
	line, err := json.Marshal(realtimeArchiveEnvelope{Record: record, SHA256: hash})
	if err != nil {
		return fail(err)
	}
	line = append(line, '\n')
	if len(line) > realtimeArchiveMaxRecord || int64(len(line)) > a.limit-a.bytes {
		return fail(errors.New("qualification archive capacity exhausted"))
	}
	n, err := a.file.Write(line)
	if err != nil {
		return fail(err)
	}
	if n != len(line) {
		return fail(io.ErrShortWrite)
	}
	if err := a.file.Sync(); err != nil {
		return fail(err)
	}
	a.bytes += int64(n)
	a.sequence, a.previous = record.Sequence, hash
	return nil
}

func (a *realtimeObserverArchive) close() error {
	if a.file == nil {
		return a.failed
	}
	err := a.append("archive_end", "", nil)
	closeErr := a.file.Close()
	a.file = nil
	a.failed = errors.Join(err, closeErr)
	return a.failed
}
