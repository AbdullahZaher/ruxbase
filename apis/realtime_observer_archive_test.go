package apis

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestRealtimeObserverArchiveProcessCrash(t *testing.T) {
	if dir := os.Getenv("RUXBASE_TEST_ARCHIVE_CHILD"); dir != "" {
		a, err := openRealtimeObserverArchive(dir, realtimeArchiveMaxBytes)
		if err != nil {
			os.Exit(2)
		}
		if a.append("queue_intent", "client", map[string]int{"seq": 1}) != nil {
			os.Exit(3)
		}
		// Abrupt process exit: no deferred close or archive_end.
		os.Exit(0)
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRealtimeObserverArchiveProcessCrash$")
	cmd.Env = append(os.Environ(), "RUXBASE_TEST_ARCHIVE_CHILD="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("archive child: %v: %s", err, out)
	}
	files, err := filepath.Glob(filepath.Join(dir, "realtime-observation-*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archive inventory: %v, %v", files, err)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var seq uint64
	var previous string
	var kinds []string
	for sc.Scan() {
		var e realtimeArchiveEnvelope
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		seq++
		raw, err := json.Marshal(e.Record)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if e.Record.Sequence != seq || e.Record.Previous != previous || e.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatal("archive sequence or hash mismatch")
		}
		previous = e.SHA256
		kinds = append(kinds, e.Record.Kind)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 2 || kinds[0] != "archive_start" || kinds[1] != "queue_intent" {
		t.Fatalf("unexpected crash evidence: %v", kinds)
	}
}

func TestRealtimeObserverArchiveCapacityFailureIsSticky(t *testing.T) {
	a, err := openRealtimeObserverArchive(t.TempDir(), 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	before := a.sequence
	if err := a.append("queue_intent", "client", make([]byte, 2048)); err == nil {
		t.Fatal("archive capacity exceeded without failure")
	}
	if err := a.append("closed", "client", nil); err == nil || a.sequence != before {
		t.Fatal("archive resumed after evidence loss")
	}
	if err := a.close(); err == nil {
		t.Fatal("failed archive reported a successful close")
	}
}

func TestRealtimeObserverArchiveFailureTruncatesObservation(t *testing.T) {
	o := newBareObserver()
	a, err := openRealtimeObserverArchive(t.TempDir(), 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	o.archive = a
	msg := &subscriptions.Message{
		Id: "123_j.row", Name: "items",
		Provenance: &subscriptions.Provenance{Origin: RealtimeOriginLive, CollectionID: "col", RecordID: "rec", Op: "create"},
	}
	seq := o.queueAttempt("client", msg)
	if seq != 1 {
		t.Fatalf("queue intent sequence: %d", seq)
	}
	o.mu.Lock()
	o.archiveLocked("test_overflow", "client", make([]byte, 2048))
	o.mu.Unlock()
	o.written("client", msg, nil)
	obs, ok := o.Observation("client", false)
	if !ok || !obs.Truncated || len(obs.Frames) != 1 || !obs.Frames[0].Written {
		t.Fatalf("archive failure hidden or observer semantics changed: %+v", obs)
	}
}
