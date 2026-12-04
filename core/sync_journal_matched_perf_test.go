package core_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

// TestPostgreSQL_SyncJournalMatchedPerformance owns a fresh container and its
// storage. It measures matched control and capture phases without using
// DATABASE_URL or RUXBASE_TEST_URL. Results are diagnostic only.
func TestPostgreSQL_SyncJournalMatchedPerformance(t *testing.T) {
	major := os.Getenv("RUXBASE_TEST_MATCHED_PERF_MAJOR")
	if major == "" {
		t.Skip("dedicated matched performance campaign not enabled")
	}
	if major != "17" && major != "18" {
		t.Fatal("matched performance campaign requires PostgreSQL 17 or 18")
	}
	limit := 5 * time.Minute
	if os.Getenv("RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS") != "" {
		limit = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	mustDocker := func(args ...string) string {
		t.Helper()
		out, err := docker(args...)
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return out
	}

	image := "pgvector/pgvector:0.8.7-pg" + major + "-trixie"
	if pinned := os.Getenv("RUXBASE_AUDIT10_IMAGE_ID"); pinned != "" {
		if len(pinned) != 71 || !strings.HasPrefix(pinned, "sha256:") || mustDocker("image", "inspect", "--format", "{{.Id}}", pinned) != pinned {
			t.Fatal("invalid audit10 image identity")
		}
		image = pinned
	} else if _, err := docker("image", "inspect", image); err != nil {
		mustDocker("pull", image)
	}
	label := "io.ruxbase.audit10=" + os.Getenv("RUXBASE_AUDIT10_RUN_ID")
	id := mustDocker("run", "--pull=never", "--label", label, "-d", "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=perf-ci-admin", "-e", "POSTGRES_DB=matched_perf", image, "postgres", "-c", "autovacuum=off", "-c", "fsync=on", "-c", "synchronous_commit=on", "-c", "full_page_writes=on")
	// Use the ID returned by this invocation only, never a caller-supplied ID.
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if t.Failed() {
			out, _ := exec.CommandContext(cleanupCtx, "docker", "logs", "--tail", "100", id).CombinedOutput()
			t.Logf("disposable PostgreSQL log: %s", out)
		}
		out, err := exec.CommandContext(cleanupCtx, "docker", "rm", "-f", "-v", id).CombinedOutput()
		if err != nil {
			t.Errorf("disposable container cleanup: %v: %s", err, out)
		}
	})
	t.Logf("matched_perf_image=%s image_id=%s", image, mustDocker("inspect", "--format", "{{.Image}}", id))
	waitReady := func() {
		t.Helper()
		for {
			if _, err := docker("exec", id, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "matched_perf", "-q"); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("PostgreSQL did not become ready")
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	waitReady()
	adminSQL := func(sql string) {
		t.Helper()
		mustDocker("exec", id, "psql", "-U", "postgres", "-d", "matched_perf", "-v", "ON_ERROR_STOP=1", "-c", sql)
	}
	adminSQL("CREATE ROLE perf_owner LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD 'perf-ci-owner'; CREATE ROLE ruxbase_anon NOLOGIN; CREATE ROLE ruxbase_authenticated NOLOGIN; CREATE ROLE ruxbase_api NOLOGIN; ALTER DATABASE matched_perf OWNER TO perf_owner")
	connectionURL := func() string {
		t.Helper()
		address := mustDocker("port", id, "5432/tcp")
		if !strings.HasPrefix(address, "127.0.0.1:") || strings.Contains(address, "\n") {
			t.Fatalf("unexpected isolated port mapping: %q", address)
		}
		return "postgres://perf_owner:perf-ci-owner@" + address + "/matched_perf?sslmode=disable"
	}
	db, err := dbx.Open("pgx", connectionURL())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var durable bool
	if err := db.NewQuery("SELECT current_setting('fsync') = 'on' AND current_setting('synchronous_commit') = 'on' AND current_setting('full_page_writes') = 'on' AND NOT pg_is_in_recovery() AND NOT (SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user)").WithContext(ctx).Row(&durable); err != nil || !durable {
		t.Fatalf("invalid durability or role settings: %v %v", durable, err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	// Dedicated cgroup v2 counters, not host CPU or process RSS.
	// memory.peak is cumulative for the container, not a phase peak.
	if mustDocker("info", "--format", "{{.CgroupVersion}}") != "2" {
		t.Fatal("matched performance evidence requires Docker cgroup v2")
	}
	type resources struct {
		cpu  int64
		mem  int64
		peak int64
	}
	counters := func() resources {
		t.Helper()
		out := mustDocker("exec", id, "sh", "-ec", "awk '$1 == \"usage_usec\" {print $2}' /sys/fs/cgroup/cpu.stat; cat /sys/fs/cgroup/memory.current /sys/fs/cgroup/memory.peak")
		parts := strings.Fields(out)
		if len(parts) != 3 {
			t.Fatalf("invalid cgroup counters: %q", out)
		}
		values := make([]int64, 3)
		for i, part := range parts {
			value, err := strconv.ParseInt(part, 10, 64)
			if err != nil || value <= 0 {
				t.Fatalf("invalid cgroup counter: %q", part)
			}
			values[i] = value
		}
		return resources{cpu: values[0], mem: values[1], peak: values[2]}
	}
	transactions := 256
	if raw := os.Getenv("RUXBASE_TEST_MATCHED_PERF_TRANSACTIONS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 256 || n > 16384 || n%8 != 0 {
			t.Fatal("capture transaction count must be a multiple of 8 between 256 and 16384")
		}
		transactions = n
	}
	const warmup = 16
	want := make([]string, transactions+warmup)
	for i := range want {
		want[i] = fmt.Sprintf("%06d", i)
	}
	runPhase := func(workers, round int, captured bool) {
		t.Helper()
		arm := "control"
		if captured {
			arm = "capture"
		}
		table := fmt.Sprintf("perf_%d_%d_%s", workers, round, arm)
		captureFixtureExec(t, ctx, db, "CREATE TABLE public."+table+" (id text PRIMARY KEY, payload text NOT NULL)")
		if captured {
			attachCaptureFixture(t, ctx, db, table, table)
		}
		insert := func(i int) error {
			_, err := db.NewQuery("INSERT INTO public." + table + " VALUES ({:id}, repeat('x', 128))").Bind(dbx.Params{"id": want[i]}).WithContext(ctx).Execute()
			return err
		}
		for i := range warmup {
			if err := insert(i); err != nil {
				t.Fatal(err)
			}
		}
		var lower string
		if err := db.NewQuery("SELECT pg_current_wal_insert_lsn()::text").WithContext(ctx).Row(&lower); err != nil {
			t.Fatal(err)
		}
		before := counters()
		type result struct {
			latency time.Duration
			err     error
		}
		results := make(chan result, transactions)
		startGate := make(chan struct{})
		for worker := range workers {
			go func() {
				<-startGate
				for i := warmup + worker; i < len(want); i += workers {
					start := time.Now()
					err := insert(i)
					results <- result{latency: time.Since(start), err: err}
				}
			}()
		}
		start := time.Now()
		close(startGate)
		samples := make([]time.Duration, 0, transactions)
		var firstErr error
		for range transactions {
			r := <-results
			samples = append(samples, r.latency)
			if firstErr == nil && r.err != nil {
				firstErr = r.err
			}
		}
		elapsed := time.Since(start)
		after := counters()
		var wal int64
		if err := db.NewQuery("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), CAST({:lower} AS pg_lsn))::bigint").Bind(dbx.Params{"lower": lower}).WithContext(ctx).Row(&wal); err != nil {
			t.Fatal(err)
		}
		if firstErr != nil || wal <= 0 || after.cpu <= before.cpu || elapsed <= 0 {
			t.Fatalf("invalid phase: err=%v WAL=%d CPU=%d elapsed=%v", firstErr, wal, after.cpu-before.cpu, elapsed)
		}
		var source []string
		if err := db.NewQuery("SELECT id FROM public." + table + " WHERE payload = repeat('x', 128) ORDER BY id").WithContext(ctx).Column(&source); err != nil || !slices.Equal(source, want) {
			t.Fatalf("source reconciliation %s: rows=%d err=%v", table, len(source), err)
		}
		var total int
		if err := db.NewQuery("SELECT count(*) FROM public." + table).WithContext(ctx).Row(&total); err != nil || total != len(want) {
			t.Fatalf("source count %s: %d %v", table, total, err)
		}
		var journal []string
		if err := db.NewQuery("SELECT operation || ':' || record_id FROM public._sync_journal WHERE collection_id = {:collection} ORDER BY record_id").Bind(dbx.Params{"collection": table}).WithContext(ctx).Column(&journal); err != nil {
			t.Fatal(err)
		}
		if captured {
			expected := make([]string, len(want))
			for i, key := range want {
				expected[i] = "create:" + key
			}
			if !slices.Equal(journal, expected) {
				t.Fatalf("journal reconciliation %s: rows=%d", table, len(journal))
			}
		} else if len(journal) != 0 {
			t.Fatal("control phase unexpectedly captured journal rows")
		}
		slices.Sort(samples)
		percentile := func(p int) int64 {
			return samples[(p*len(samples)+99)/100-1].Microseconds()
		}
		t.Logf("matched_perf_metric workers=%d round=%d arm=%s samples=%d errors=0 p50_us=%d p95_us=%d p99_us=%d max_us=%d elapsed_us=%d tps=%.3f wal_bytes=%d cpu_usage_us=%d memory_before_bytes=%d memory_after_bytes=%d container_lifetime_peak_bytes=%d source_rows=%d journal_rows=%d",
			workers, round, arm, len(samples), percentile(50), percentile(95), percentile(99), percentile(100), elapsed.Microseconds(), float64(transactions)/elapsed.Seconds(), wal, after.cpu-before.cpu, before.mem, after.mem, after.peak, total, len(journal))
	}
	// AB/BA counterbalancing per concurrency, fresh equal-size source
	// tables per arm. Journal growth and shared caches are not eliminated.
	for _, workers := range []int{1, 8} {
		runPhase(workers, 1, false)
		runPhase(workers, 1, true)
		runPhase(workers, 2, true)
		runPhase(workers, 2, false)
	}
}
