package e2e_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

type runtimeCounters struct {
	Memory, LifetimePeak, CPU, OOM, OOMKill int64
}

func runtimeCounter(raw string, key string) (int64, error) {
	var value string
	if key == "" {
		value = strings.TrimSpace(raw)
	} else {
		for _, line := range strings.Split(raw, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == key {
				if value != "" {
					return 0, fmt.Errorf("duplicate counter %s", key)
				}
				value = fields[1]
			}
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid counter %q", key)
	}
	return n, nil
}

func TestAudit10RuntimeCounter(t *testing.T) {
	for _, c := range []struct {
		raw, key string
		want     int64
		valid    bool
	}{
		{"123\n", "", 123, true}, {"usage_usec 21\nuser_usec 3\n", "usage_usec", 21, true},
		{"oom 0\n", "oom", 0, true}, {"oom 0\noom 1\n", "oom", 0, false},
		{"oom -1\n", "oom", 0, false}, {"max\n", "", 0, false},
		{"oom_kill 1\n", "oom", 0, false},
	} {
		n, err := runtimeCounter(c.raw, c.key)
		if (err == nil) != c.valid || (c.valid && n != c.want) {
			t.Fatalf("counter parser mismatch: %+v %d %v", c, n, err)
		}
	}
}

type runtimeActivity struct {
	Connections int64 `db:"connections"`
	Active      int64 `db:"active"`
	LockWaiters int64 `db:"lock_waiters"`
	WaitLocks   int64 `db:"wait_locks"`
	OldestUS    int64 `db:"oldest_us"`
	Slots       int64 `db:"slots"`
	ActiveSlots int64 `db:"active_slots"`
	SlotWAL     int64 `db:"slot_wal"`
}

type runtimeSample struct {
	at       time.Time
	counters runtimeCounters
	activity runtimeActivity
}

type capacityMonitor struct {
	path string
	info os.FileInfo
	db   *dbx.DB
}

func newCapacityMonitor(t *testing.T, databaseURL string) *capacityMonitor {
	t.Helper()
	path := os.Getenv("RUXBASE_AUDIT10_PG_CGROUP")
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.HasPrefix(real, "/sys/fs/cgroup/") || filepath.Clean(path) != real {
		t.Fatal("explicit verified PostgreSQL container cgroup v2 path required")
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		t.Fatal("missing PostgreSQL container cgroup")
	}
	monitorDB, err := dbx.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = monitorDB.Close() })
	return &capacityMonitor{path: real, info: info, db: monitorDB}
}

func (m *capacityMonitor) sample(ctx context.Context) (runtimeSample, error) {
	var s runtimeSample
	info, err := os.Stat(m.path)
	if err != nil || !os.SameFile(info, m.info) {
		return s, fmt.Errorf("cgroup identity changed")
	}
	for _, field := range []struct {
		file, key string
		out       *int64
	}{
		{"memory.current", "", &s.counters.Memory},
		{"memory.peak", "", &s.counters.LifetimePeak},
		{"cpu.stat", "usage_usec", &s.counters.CPU},
		{"memory.events", "oom", &s.counters.OOM},
		{"memory.events", "oom_kill", &s.counters.OOMKill},
	} {
		raw, err := os.ReadFile(filepath.Join(m.path, field.file))
		if err != nil {
			return s, err
		}
		*field.out, err = runtimeCounter(string(raw), field.key)
		if err != nil {
			return s, err
		}
	}
	if s.counters.Memory <= 0 || s.counters.LifetimePeak < s.counters.Memory || s.counters.OOM != 0 || s.counters.OOMKill != 0 {
		return s, fmt.Errorf("invalid cgroup memory observation or OOM")
	}
	s.at = time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// A separate read-only connection; exclude the sampler itself. Waiting
	// lock entries and waiting backends are different metrics.
	err = m.db.NewQuery(`
		WITH a AS (
			SELECT pid, state, wait_event_type FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid()
		), l AS (
			SELECT waitstart FROM pg_locks WHERE NOT granted AND pid IN (SELECT pid FROM a)
		)
		SELECT (SELECT count(*) FROM a) AS connections,
			(SELECT count(*) FROM a WHERE state='active') AS active,
			(SELECT count(*) FROM a WHERE wait_event_type='Lock') AS lock_waiters,
			(SELECT count(*) FROM l) AS wait_locks,
			COALESCE((SELECT max(GREATEST(0,extract(epoch FROM clock_timestamp()-waitstart)*1000000))::bigint FROM l),0) AS oldest_us,
			(SELECT count(*) FROM pg_replication_slots) AS slots,
			(SELECT count(*) FROM pg_replication_slots WHERE active) AS active_slots,
			COALESCE((SELECT max(GREATEST(0,pg_wal_lsn_diff(pg_current_wal_insert_lsn(),restart_lsn)))::bigint FROM pg_replication_slots WHERE restart_lsn IS NOT NULL),0) AS slot_wal
	`).WithContext(queryCtx).One(&s.activity)
	return s, err
}

func (m *capacityMonitor) phase(t *testing.T, ctx context.Context, name string, work func()) {
	t.Helper()
	first, err := m.sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	type result struct {
		samples []runtimeSample
		err     error
	}
	finished := make(chan result, 1)
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		r := result{samples: []runtimeSample{first}}
		for {
			select {
			case <-stop:
				s, err := m.sample(ctx)
				if err != nil {
					r.err = err
				} else {
					r.samples = append(r.samples, s)
				}
				finished <- r
				return
			case <-ticker.C:
				s, err := m.sample(ctx)
				if err != nil {
					r.err = err
					finished <- r
					return
				}
				r.samples = append(r.samples, s)
			}
		}
	}()
	defer func() {
		close(stop)
		r := <-finished
		if r.err != nil {
			t.Errorf("runtime monitoring failed: %v", r.err)
			return
		}
		var maxMemory, maxConnections, maxWaiters, maxWaitLocks, maxWaitUS, maxSlotWAL, maxGap int64
		previous := first
		for i, s := range r.samples {
			if i > 0 {
				gap := s.at.Sub(previous.at).Microseconds()
				if gap <= 0 || s.counters.CPU < previous.counters.CPU ||
					s.counters.LifetimePeak < previous.counters.LifetimePeak ||
					s.counters.OOM != first.counters.OOM || s.counters.OOMKill != first.counters.OOMKill {
					t.Error("invalid cgroup counter sequence or OOM")
				}
				maxGap = max(maxGap, gap)
			}
			maxMemory = max(maxMemory, s.counters.Memory)
			maxConnections = max(maxConnections, s.activity.Connections)
			maxWaiters = max(maxWaiters, s.activity.LockWaiters)
			maxWaitLocks = max(maxWaitLocks, s.activity.WaitLocks)
			maxWaitUS = max(maxWaitUS, s.activity.OldestUS)
			maxSlotWAL = max(maxSlotWAL, s.activity.SlotWAL)
			t.Logf("audit10_runtime_sample phase=%s seq=%d unix_ns=%d offset_ns=%d memory_bytes=%d lifetime_peak_bytes=%d cpu_us=%d oom=%d oom_kill=%d connections=%d active=%d lock_waiters=%d wait_locks=%d oldest_wait_us=%d slots=%d active_slots=%d max_slot_wal_bytes=%d",
				name, i, s.at.UnixNano(), s.at.Sub(first.at).Nanoseconds(), s.counters.Memory, s.counters.LifetimePeak, s.counters.CPU, s.counters.OOM, s.counters.OOMKill, s.activity.Connections, s.activity.Active, s.activity.LockWaiters, s.activity.WaitLocks, s.activity.OldestUS, s.activity.Slots, s.activity.ActiveSlots, s.activity.SlotWAL)
			previous = s
		}
		if len(r.samples) < 2 || maxGap > 3000000 {
			t.Error("insufficient runtime sampling coverage")
		}
		t.Logf("audit10_runtime_phase phase=%s samples=%d sampled_memory_max_bytes=%d container_lifetime_peak_bytes=%d cpu_delta_us=%d max_connections=%d max_lock_waiters=%d max_wait_locks=%d sampled_oldest_wait_us=%d max_slot_wal_bytes=%d max_gap_us=%d",
			name, len(r.samples), maxMemory, previous.counters.LifetimePeak, previous.counters.CPU-first.counters.CPU, maxConnections, maxWaiters, maxWaitLocks, maxWaitUS, maxSlotWAL, maxGap)
	}()
	work()
}
